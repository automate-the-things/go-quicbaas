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
// data-plane grants go-qrdb keeps away from the admin role. adminBearer is
// the tenant's own admin's: go-qrdb refuses users:create to anyone else, the
// system admin included.
func EnrollTenantOperatorIn(ctx context.Context, baseURL, tenantID, adminBearer string) (*ProvisionedTenant, error) {
	// The tenant is fresh, so its Operator role carries the identifier go-qrdb
	// seeds it under. The user is created holding it.
	operatorRoleID := qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameOperator)
	_, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, tenantOperatorPrincipal, operatorRoleID, adminBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}

	return &ProvisionedTenant{TenantID: tenantID, AdminCertPEM: certPEM, AdminKeyPEM: keyPEM}, nil
}

// EnrollTenantUserIn enrols a new PIV user in tenantID holding roleID and
// nothing more, for a test whose caller needs exactly that role's grants. The
// user's names derive from principal and the tenant ID, so one tenant takes
// one user per principal. adminBearer is the tenant's own admin's.
func EnrollTenantUserIn(ctx context.Context, baseURL, tenantID, principal, roleID, adminBearer string) (*ProvisionedTenant, error) {
	_, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, principal, roleID, adminBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: principal, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}
	return &ProvisionedTenant{TenantID: tenantID, AdminCertPEM: certPEM, AdminKeyPEM: keyPEM}, nil
}

// secondTenantAdminPrincipal is the name prefix of the identity
// EnrollSecondTenantAdminIn enrols.
const secondTenantAdminPrincipal = "tenant-second-admin"

// EnrollSecondTenantAdminIn enrols a further PIV user in tenantID bound to the
// tenant's Admin role, for a test that must tell two admins of one tenant
// apart. adminBearer is the bearer of the admin the tenant already has. One
// tenant takes one such user, because its names derive from the tenant ID.
func EnrollSecondTenantAdminIn(ctx context.Context, baseURL, tenantID, adminBearer string) (*ProvisionedTenant, error) {
	adminRoleID := qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameAdmin)
	_, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, secondTenantAdminPrincipal, adminRoleID, adminBearer)
	if err != nil {
		return nil, &PrincipalAuthError{Principal: secondTenantAdminPrincipal, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}
	return &ProvisionedTenant{TenantID: tenantID, AdminCertPEM: certPEM, AdminKeyPEM: keyPEM}, nil
}
