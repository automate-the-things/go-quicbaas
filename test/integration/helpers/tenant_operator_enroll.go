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
// the tenant's own admin's: the system tenant has no reach into a tenant's
// users or roles beyond its first owner invite.
func EnrollTenantOperatorIn(ctx context.Context, baseURL, tenantID, adminBearer string) (*ProvisionedTenant, error) {
	// The Operator role is named in the create request. The tenant is fresh,
	// so its Operator role carries the identifier go-qrdb seeds it under.
	_, certPEM, keyPEM, err := enrollTenantPIVUser(ctx, baseURL, tenantID, tenantOperatorPrincipal, adminBearer,
		qrdbsdk.SystemRoleID(tenantID, qrdbsdk.RoleNameOperator))
	if err != nil {
		return nil, &PrincipalAuthError{Principal: tenantOperatorName, Step: "enroll PIV user", TenantID: tenantID, Cause: err}
	}

	return &ProvisionedTenant{TenantID: tenantID, AdminCertPEM: certPEM, AdminKeyPEM: keyPEM}, nil
}
