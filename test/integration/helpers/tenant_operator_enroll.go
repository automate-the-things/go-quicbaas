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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// EnrollTenantOperatorIn enrols a new PIV user in tenantID and binds it to
// the tenant's Operator role, and nothing more. It returns the operator's
// credential as a ProvisionedTenant, so NewTenantAdminSession logs the
// operator in by its certificate. A test uses it when one tenant needs both
// the admin, who manages the tenant, and an operator, who holds the
// data-plane grants go-qrdb keeps away from the admin role.
func EnrollTenantOperatorIn(ctx context.Context, baseURL, tenantID string) (*ProvisionedTenant, error) {
	systemBearer, err := AuthSystemAdminContext(ctx, baseURL)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "system admin login", TenantID: tenantID, Cause: err}
	}

	userID, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, tenantOperatorPrincipal, systemBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}

	// The tenant is fresh, so its Operator role carries the identifier go-qrdb
	// seeds it under.
	binding := map[string]interface{}{"role_id": qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameOperator)}
	if _, err := postJSON(ctx, baseURL+"/api/v1/tenants/"+tenantID+"/users/"+userID+"/roles", systemBearer, binding); err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "bind Operator role to user " + userID, TenantID: tenantID, Cause: err}
	}

	return &ProvisionedTenant{TenantID: tenantID, AdminCertPEM: certPEM, AdminKeyPEM: keyPEM}, nil
}
