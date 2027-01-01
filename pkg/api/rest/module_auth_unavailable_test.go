//go:build rest

package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	qrdbmw "github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

// stallTokenAuthorizer refuses every token with a fixed error.
type stallTokenAuthorizer struct{ err error }

func (f stallTokenAuthorizer) Authorize(_ context.Context, _, _, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	return nil, f.err
}

func (f stallTokenAuthorizer) Validate(_ context.Context, _, _, _, _ string) (*platformtoken.AuthorizedContext, error) {
	return nil, f.err
}

// TestServer_AuthenticateHTTP_StoreStallIsUnavailable checks that a bearer
// token which could not be checked because the store did not answer is still
// refused, but as unavailable (503, retryable), while a token that was
// checked and found bad stays a 401. The original cause stays in the chain.
func TestServer_AuthenticateHTTP_StoreStallIsUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{
			name: "liveness check failed",
			err:  &platformtoken.LivenessCheckError{Cause: errors.New("service: not leader for shard 1, leader unknown")},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "liveness check on a deleted tenant",
			err:  &platformtoken.LivenessCheckError{Cause: iam.NewTenantNotFoundError("t-gone")},
			want: http.StatusUnauthorized,
		},
		{
			name: "liveness check on a deleted user",
			err:  &platformtoken.LivenessCheckError{Cause: fmt.Errorf("get user: %w", &iam.UserNotFoundError{})},
			want: http.StatusUnauthorized,
		},
		{
			name: "liveness check on a missing record",
			err: &platformtoken.LivenessCheckError{Cause: &dberrors.QBError{
				Code: dberrors.ErrNotFound,
				Op:   "users",
				Err:  errors.New("record not found"),
			}},
			want: http.StatusUnauthorized,
		},
		{
			name: "liveness check on a tenant the store no longer has",
			err:  &platformtoken.LivenessCheckError{Cause: fmt.Errorf("tenant: get: %w", qrdbtenant.ErrTenantNotFound)},
			want: http.StatusUnauthorized,
		},
		{
			name: "signing key refresh timeout",
			err:  &iam.SigningKeyRefreshTimeoutError{CN: "oidc-signing", Timeout: 3 * time.Second},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "unknown kid refresh timeout",
			err:  &iam.UnknownKIDRefreshTimeoutError{CN: "oidc-signing", Timeout: 3 * time.Second},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "unknown kid refresh failed",
			err:  &iam.UnknownKIDRefreshError{CN: "oidc-signing", Cause: errors.New("key not found")},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "unknown key id after a refresh",
			err: &platformtoken.InvalidTokenError{
				Detail: "signature verification failed",
				Cause:  &iam.UnknownKeyIDError{KID: "never-issued"},
			},
			want: http.StatusUnauthorized,
		},
		{
			name: "invalid token wrapping a signing key refresh timeout",
			err: &platformtoken.InvalidTokenError{
				Detail: "signature verification failed",
				Cause:  fmt.Errorf("token is unverifiable: %w", &iam.SigningKeyRefreshTimeoutError{CN: "oidc-signing", Timeout: 3 * time.Second}),
			},
			want: http.StatusServiceUnavailable,
		},
		{
			name: "bad signature",
			err:  &platformtoken.InvalidTokenError{Detail: "signature verification failed"},
			want: http.StatusUnauthorized,
		},
		{
			name: "inactive token",
			err:  &platformtoken.TokenInactiveError{Subject: "alice", JTI: "jti-1"},
			want: http.StatusUnauthorized,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newModuleSupportServer(t)
			srv.moduleAuthorizer = stallTokenAuthorizer{err: tc.err}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", nil)
			req.Header.Set("Authorization", "Bearer some-token")

			identity, err := srv.AuthenticateHTTP(req)
			if err == nil {
				t.Fatal("AuthenticateHTTP accepted a token the authorizer refused")
			}
			if identity != nil {
				t.Fatalf("identity = %+v, want nil", identity)
			}
			if got := qrdbmw.HTTPStatus(err, http.StatusUnauthorized); got != tc.want {
				t.Errorf("HTTPStatus(%v) got %d, want %d", err, got, tc.want)
			}
			target := reflect.New(reflect.TypeOf(tc.err)).Interface()
			if !errors.As(err, target) {
				t.Errorf("errors.As(%v, %T) = false, want the original cause kept", err, tc.err)
			}
		})
	}
}
