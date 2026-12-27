// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

package helpers

import (
	"context"
	"net/http"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"google.golang.org/grpc/credentials"
)

// tenantOperatorName names the tenant operator in its errors.
const tenantOperatorName = "tenant operator"

// tenantOperatorAuth memoises the tenant operator of each cluster.
var tenantOperatorAuth = newPrincipalRegistry(tenantOperatorName, enrollTenantOperator, loginWithPIVCA)

// TenantOperatorGRPCCredentials returns per-RPC credentials that send the
// tenant operator's bearer of the first REST endpoint's cluster on every gRPC
// call. The tenant operator is a user of the tenant principal's tenant bound
// to go-qrdb's built-in Operator role, which holds the KV, batch, transaction,
// time-series and vector grants; the tenant's Admin role holds none of them.
// A suite that reads or writes those acts as this principal.
func TenantOperatorGRPCCredentials(t *testing.T) credentials.PerRPCCredentials {
	t.Helper()
	return tenantOperatorAuth.grpcCredentials(t)
}

// TenantOperatorGRPCCredentialsAt is TenantOperatorGRPCCredentials with every
// bearer logged in at loginURL, the REST endpoint of the node the client
// calls.
func TenantOperatorGRPCCredentialsAt(t *testing.T, loginURL string) credentials.PerRPCCredentials {
	t.Helper()
	creds, err := tenantOperatorAuth.newGRPCCredentialsAt(context.Background(), loginURL)
	if err != nil {
		t.Fatalf("%s gRPC credentials at %s: %v", tenantOperatorAuth.name, loginURL, err)
	}
	return creds
}

// NewTenantOperatorHTTPClient returns NewHTTPClient's client with every
// request carrying the tenant operator's bearer of the first REST endpoint's
// cluster.
func NewTenantOperatorHTTPClient(t *testing.T, timeout time.Duration) *http.Client {
	t.Helper()
	return tenantOperatorAuth.httpClient(t, timeout)
}

// TenantOperatorHTTPClient is NewTenantOperatorHTTPClient for code with no
// test to fail, such as a probe that returns its error.
func TenantOperatorHTTPClient(ctx context.Context, timeout time.Duration) (*http.Client, error) {
	return tenantOperatorAuth.newHTTPClient(ctx, timeout)
}

// ExportTenantOperator returns the tenant and the PIV certificate and key of
// the tenant operator enrolled for the cluster at baseURL, or an error when
// none is enrolled.
func ExportTenantOperator(baseURL string) (tenantID string, certPEM, keyPEM []byte, err error) {
	return tenantOperatorAuth.export(baseURL)
}

// AdoptTenantOperator is for a later process of a multi-process proof, which
// reuses an earlier process's tenant operator instead of enrolling a new one.
// It adopts the operator under every REST endpoint, logging in at loginURL.
func AdoptTenantOperator(loginURL, tenantID string, certPEM, keyPEM []byte) {
	tenantOperatorAuth.adopt(GetRESTEndpoints(), loginURL, tenantID, certPEM, keyPEM)
}

// enrollTenantOperator has the system admin enrol a PIV user in this suite
// process's tenant (the tenant principal's, provisioned first if it is not
// yet) and bind it to go-qrdb's built-in Operator role. The tenant's own admin
// cannot: every tenant-nested IAM write requires tenants:create, a
// cross-scope permission only a system-tenant identity holds (go-quicbaas#2342).
func enrollTenantOperator(ctx context.Context, baseURL string) (*enrolledPrincipal, error) {
	if _, err := tenantPrincipalAuth.bearer(ctx, baseURL); err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "tenant admin login", Cause: err}
	}
	tenantID := tenantPrincipalAuth.tenantID(baseURL)

	systemBearer, _, err := authPIV(ctx, baseURL, pivCertPath(), pivKeyPath(), pivCAFile())
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "system admin login", TenantID: tenantID, Cause: err}
	}

	userID, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, tenantAdminPrincipal, systemBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}

	// The tenant is fresh, so its Operator role carries the identifier go-qrdb
	// seeds it under.
	binding := map[string]interface{}{"role_id": qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameOperator)}
	if _, err := postJSON(ctx, baseURL+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/roles", systemBearer, binding); err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "bind Operator role to user " + userID, TenantID: tenantID, Cause: err}
	}

	return &enrolledPrincipal{tenantID: tenantID, certPEM: certPEM, keyPEM: keyPEM}, nil
}

// forgetTenant is the tenantDeleter of a principal that lives in another
// principal's tenant: that principal's release deletes the tenant, so this one
// only forgets its enrolment.
func forgetTenant(context.Context, string, string) error {
	return nil
}
