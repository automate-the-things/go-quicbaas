package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	qrdbmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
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
			name: "unknown kid refresh failed",
			keyFunc: func(context.Context, string) (crypto.PublicKey, error) {
				return nil, &iam.UnknownKIDRefreshError{CN: "oidc-signing", Cause: errors.New("key not found")}
			},
			mode: offline,
			want: qrdbmw.AuthFailureUnavailable,
			check: func(t *testing.T, err error) {
				var target *iam.UnknownKIDRefreshError
				require.ErrorAs(t, err, &target)
			},
		},
		{
			name: "unknown key id after a refresh",
			keyFunc: func(context.Context, string) (crypto.PublicKey, error) {
				return nil, &iam.UnknownKeyIDError{KID: "never-issued"}
			},
			mode: offline,
			want: qrdbmw.AuthFailureUnauthenticated,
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

// unreadableKV fails the reads of a storage while down is set.
type unreadableKV struct {
	xkmssdk.StorageBackend
	down atomic.Bool
}

// Get delegates the read, or fails while the storage is down.
func (s *unreadableKV) Get(ctx context.Context, key string) ([]byte, error) {
	if s.down.Load() {
		return nil, errors.New("read failed: timeout")
	}
	return s.StorageBackend.Get(ctx, key)
}

// TestPlatformBearerAuthenticator_UnreadableSigningKeyRecovers proves a node
// that cannot read the key a peer rotated to answers a token signed with it
// as unavailable, accepts the same token once the read works, without a
// restart, and refuses a token under a key ID no key has as a bad credential.
func TestPlatformBearerAuthenticator_UnreadableSigningKeyRecovers(t *testing.T) {
	t.Cleanup(dbxkms.Reset)
	initOIDCSigningDefault(t)
	store := &unreadableKV{StorageBackend: xkmssdk.NewStorageMemory()}
	software, err := xkmssdk.NewSoftwareBackend(&xkmssdk.SoftwareBackendConfig{KeyStorage: store})
	require.NoError(t, err)
	backend, err := xkmssdk.NewServiceBackend(&xkmssdk.ServiceBackendConfig{
		Backend:     software,
		CertStorage: xkmssdk.NewStorageMemory(),
	})
	require.NoError(t, err)
	require.NoError(t, dbxkms.RegisterBackend(oidcSigningBackendName, backend))
	iam.SetRotationLock(oidcSigningBackendName, nil)

	a, b := newPlatformBearerNode(t, ""), newPlatformBearerNode(t, "")
	require.NoError(t, a.global.Rotate())
	kid, signer, _ := a.global.Current()
	auth := &platformBearerAuthenticator{validator: b.validator}
	classOf := func(tok string) qrdbmw.AuthFailureClass {
		_, err := auth.authenticateAuthorization(context.Background(), "Bearer "+tok)
		require.Error(t, err)
		return qrdbmw.ClassifyAuthError(&qrdbmw.AuthChainError{Err: err})
	}
	tok := signPlatformAccessToken(t, signer, kid)

	store.down.Store(true)
	require.Equal(t, qrdbmw.AuthFailureUnavailable, classOf(tok))

	store.down.Store(false)
	require.Eventually(t, func() bool {
		_, err := b.validator.ValidatePlatformToken(context.Background(), tok)
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, qrdbmw.AuthFailureUnauthenticated, classOf(signPlatformAccessToken(t, signer, "never-issued")))
}
