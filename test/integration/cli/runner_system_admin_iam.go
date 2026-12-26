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

package cli

import "strings"

// init adds the IAM app, policy, provider, gdpr, mfa and role command groups
// to systemAdminCommands. The app, policy, provider and role writes take
// tenants:create on the REST routes, which go-qrdb registers ScopeCross
// (system tenant only), and by owner ruling a tenant admin must not hold it.
// So these groups' commands run as the system admin even after
// ActAsTenantAdmin, like "iam tenant". Their commands in tenantDataCommands
// run as the tenant admin: the GDPR and MFA ones, which take users:read,
// users:update or users:delete, and "iam tenant barrier status", whose
// permission is tenant-only. The tenant is still provisioned and deleted by
// the tenant-admin session.
func init() {
	for _, group := range []string{
		"iam app",
		"iam policy",
		"iam provider",
		"iam gdpr",
		"iam mfa",
		"iam role",
	} {
		systemAdminCommands[group] = true
	}
}

// tenantDataCommands holds the GDPR and MFA commands and the tenant barrier
// status, keyed by their args joined with " " up to and including the verb. A
// GDPR or MFA command acts on a user of the tenant: go-qrdb confines
// users:read, users:update and users:delete to the caller's own tenant, so
// the system admin is refused another tenant's users. The tenant barrier
// status is here because its permission, tenant_barrier:status, is
// tenant-only, and go-qrdb refuses it to the system tenant. So these run as
// the tenant admin even though their groups are in systemAdminCommands. A
// runner without ActAsTenantAdmin still runs them as the system admin.
// Generating backup codes and requesting a data export stay with their
// groups: a test of them selects its caller explicitly with AsSystemAdmin or
// AsTenantAdminOnly (expectDataOutRefusedToSystemAdmin,
// runDataOutAsTenantAdminOnREST), because the two are decided differently:
// the system admin is refused another tenant's account (#2945) and the
// tenant admin holds the tenant-admin grant in its tenant (#3864).
var tenantDataCommands = map[string]bool{
	"iam gdpr consent grant":      true,
	"iam gdpr consent withdraw":   true,
	"iam gdpr consent get":        true,
	"iam gdpr consent list":       true,
	"iam gdpr export status":      true,
	"iam gdpr deletion request":   true,
	"iam gdpr deletion cancel":    true,
	"iam gdpr deletion status":    true,
	"iam mfa enroll":              true,
	"iam mfa verify":              true,
	"iam mfa disable":             true,
	"iam mfa status":              true,
	"iam mfa backup-codes status": true,
	"iam tenant barrier status":   true,
}

// isTenantDataCommand reports whether args start with a tenantDataCommands prefix.
func isTenantDataCommand(args []string) bool {
	for n := 3; n <= 4 && n <= len(args); n++ {
		if tenantDataCommands[strings.Join(args[:n], " ")] {
			return true
		}
	}
	return false
}

// systemAdminVerbs holds the commands, keyed by their first three args joined
// with " ", that run as the system admin although their group stays with the
// tenant admin. The REST route POST .../users/{user_id}/links/ and gRPC
// FederationService/LinkAccount take tenants:create, which go-qrdb registers
// cross-scope (system tenant only) and a tenant admin must not hold, so the
// link runs as the system admin. The other identity verbs stay with the
// tenant admin.
var systemAdminVerbs = map[string]bool{
	"iam identity link": true,
}

// isSystemAdminVerb reports whether args start with a systemAdminVerbs key.
func isSystemAdminVerb(args []string) bool {
	return len(args) >= 3 && systemAdminVerbs[strings.Join(args[:3], " ")]
}
