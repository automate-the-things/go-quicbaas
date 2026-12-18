//go:build !integration

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// The root administrator's PIV login request is left as it is: the bootstrap
// certificate names the system tenant, and the login lookup runs with the
// system tenant bound explicitly. It never relies on an empty tenant being
// read as the system tenant.
func TestPIVLogin_RootAdministratorRequestBindsTheSystemTenant(t *testing.T) {
	srv := newDeriveTestServer(t, "example.com", nil)
	cert := spiffeLeafCert(t, "so", "spiffe://system/user/so")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/piv", nil)

	tenantID, err := srv.deriveLoginTenant(context.Background(), req, cert, "")
	if err != nil {
		t.Fatalf("derive: %v", err)
	}
	if tenantID == "" {
		t.Fatal("the root administrator's login derived an empty tenant")
	}

	bound, ok := qrdbsdk.TenantFromContext(loginContextWithTenant(context.Background(), tenantID))
	if !ok {
		t.Fatal("the root administrator's login context binds no tenant")
	}
	if !qrdbsdk.IsSystemTenant(bound) {
		t.Fatalf("bound tenant = %q, want the system tenant", bound)
	}
}
