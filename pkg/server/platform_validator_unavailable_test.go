package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	qrdbmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// stubLivenessChecker answers every liveness check with a fixed result.
type stubLivenessChecker struct {
	active bool
	err    error
}

func (s stubLivenessChecker) CheckLiveness(context.Context, string, *platformtoken.Claims) (bool, error) {
	return s.active, s.err
}

// A token that could not be checked because the store did not answer in time
// is still refused, but as unavailable (the caller retries), not as a bad
// credential. A token that is actually bad stays unauthenticated.
func TestPlatformBearerAuthenticator_StoreStallIsUnavailable(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	issuer := newPlatformBearerTestIssuer(t, "platform-kid")
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	offline := func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOffline }
	online := func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOnline }
	goodKey := func(context.Context, string) (crypto.PublicKey, error) { return issuer.private.Public(), nil }

	tok := issuer.sign(t, platformBearerTestClaims{
		issuer:   "https://issuer.example",
		audience: []string{"https://quicbaas.example"},
		subject:  "u1",
		userID:   "1",
		tenant:   "t1",
		expires:  now.Add(10 * time.Minute),
		issued:   now,
	})

	for _, tc := range []struct {
		name     string
		keyFunc  platformtoken.KeyFunc
		mode     func(string) platformtoken.AuthzMode
		liveness platformtoken.LivenessChecker
		header   string
		want     qrdbmw.AuthFailureClass
		check    func(t *testing.T, err error)
	}{
		{
			name: "signing key refresh timeout",
			keyFunc: func(context.Context, string) (crypto.PublicKey, error) {
				return nil, &iam.SigningKeyRefreshTimeoutError{CN: "oidc-signing", Timeout: 3 * time.Second}
			},
			mode: offline,
			want: qrdbmw.AuthFailureUnavailable,
			check: func(t *testing.T, err error) {
				var target *iam.SigningKeyRefreshTimeoutError
				require.ErrorAs(t, err, &target)
			},
		},
		{
			name: "unknown kid refresh timeout",
			keyFunc: func(context.Context, string) (crypto.PublicKey, error) {
				return nil, &iam.UnknownKIDRefreshTimeoutError{CN: "oidc-signing", Timeout: 3 * time.Second}
			},
			mode: offline,
			want: qrdbmw.AuthFailureUnavailable,
		},
		{
			name:     "liveness backend failure",
			keyFunc:  goodKey,
			mode:     online,
			liveness: stubLivenessChecker{err: errors.New("tenant: get: service: read failed: quicraft: timeout")},
			want:     qrdbmw.AuthFailureUnavailable,
		},
		{
			name:     "liveness check on a deleted tenant",
			keyFunc:  goodKey,
			mode:     online,
			liveness: stubLivenessChecker{err: iam.NewTenantNotFoundError("t-gone")},
			want:     qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name:     "liveness check on a deleted user",
			keyFunc:  goodKey,
			mode:     online,
			liveness: stubLivenessChecker{err: fmt.Errorf("get user: %w", &iam.UserNotFoundError{})},
			want:     qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name:    "liveness check on a missing record",
			keyFunc: goodKey,
			mode:    online,
			liveness: stubLivenessChecker{err: &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "users",
				Err:  errors.New("record not found"),
			}},
			want: qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name:     "liveness check on a tenant the store no longer has",
			keyFunc:  goodKey,
			mode:     online,
			liveness: stubLivenessChecker{err: fmt.Errorf("tenant: get: %w", qrdbtenant.ErrTenantNotFound)},
			want:     qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name: "bad signature",
			keyFunc: func(context.Context, string) (crypto.PublicKey, error) {
				return other.Public(), nil
			},
			mode: offline,
			want: qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name:     "inactive token",
			keyFunc:  goodKey,
			mode:     online,
			liveness: stubLivenessChecker{active: false},
			want:     qrdbmw.AuthFailureUnauthenticated,
		},
		{
			name:    "malformed token",
			keyFunc: goodKey,
			mode:    offline,
			header:  "Bearer not-a-jwt",
			want:    qrdbmw.AuthFailureUnauthenticated,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := platformtoken.NewValidator(platformtoken.Options{
				Issuer:          "https://issuer.example",
				Audience:        "https://quicbaas.example",
				KeyFunc:         tc.keyFunc,
				Clock:           func() time.Time { return now },
				ModeResolver:    tc.mode,
				LivenessChecker: tc.liveness,
			})
			require.NoError(t, err)
			a := &platformBearerAuthenticator{validator: v}
			header := tc.header
			if header == "" {
				header = "Bearer " + tok
			}

			identity, err := a.authenticateAuthorization(context.Background(), header)
			require.Nil(t, identity)
			require.Error(t, err)
			if tc.check != nil {
				tc.check(t, err)
			}
			require.Equal(t, tc.want, qrdbmw.ClassifyAuthError(&qrdbmw.AuthChainError{Err: err}), "error: %v", err)
		})
	}
}
