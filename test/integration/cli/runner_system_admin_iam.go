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

// tenantDataReads holds the GDPR and MFA read commands, keyed by their args
// joined with " " up to and including the verb. A GDPR or MFA read resolves
// its tenant through urlTenantData, which refuses a system-principal read of
// another tenant's records, so these always run as the tenant admin. The IAM
// app, policy, provider, gdpr, mfa and role groups are not system-admin
// commands: after ActAsTenantAdmin every command of theirs runs as the
// tenant admin, so this set only restates that for the data reads.
var tenantDataReads = map[string]bool{
	"iam gdpr consent get":        true,
	"iam gdpr consent list":       true,
	"iam gdpr export status":      true,
	"iam gdpr deletion status":    true,
	"iam mfa status":              true,
	"iam mfa backup-codes status": true,
}

// isTenantDataRead reports whether args start with a tenantDataReads prefix.
func isTenantDataRead(args []string) bool {
	for n := 3; n <= 4 && n <= len(args); n++ {
		if tenantDataReads[strings.Join(args[:n], " ")] {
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
