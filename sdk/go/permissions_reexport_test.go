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

package quicbaas

import (
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// TestDeclarePermissions_ReachesTheEngineRegistry proves a consumer that
// imports only this SDK can declare its vocabulary: the permission, its scope
// and its default role grant land in the engine's own registry.
func TestDeclarePermissions_ReachesTheEngineRegistry(t *testing.T) {
	err := DeclarePermissions(PermissionDeclaration{
		Permission: "sdkdeclare_device:read",
		Scope:      PermissionScopeSelf,
		Roles:      []string{PermissionRoleAdmin},
	})
	if err != nil {
		t.Fatalf("DeclarePermissions: %v", err)
	}
	p := qrdbsdk.Permission("sdkdeclare_device:read")
	if !qrdbsdk.IsPermissionRegistered(p) {
		t.Fatal("declared permission is not registered")
	}
	if !qrdbsdk.HasPermissionRoleGrant(qrdbsdk.PermissionRoleAdmin, p) {
		t.Fatal("declared admin grant is not recorded")
	}

	err = DeclarePermissions(PermissionDeclaration{Permission: "sdkdeclare_device:*"})
	var invalid *InvalidPermissionDeclarationError
	if !errors.As(err, &invalid) {
		t.Fatalf("wildcard declaration: got %v, want *InvalidPermissionDeclarationError", err)
	}
}

func TestPermissionScopeAndRoleConstants_MatchEngine(t *testing.T) {
	if PermissionScopeSelf != qrdbsdk.PermissionScopeSelf ||
		PermissionScopeCross != qrdbsdk.PermissionScopeCross ||
		PermissionScopeTenantOnly != qrdbsdk.PermissionScopeTenantOnly {
		t.Fatal("scope constants diverge from the engine's")
	}
	if PermissionRoleAdmin != qrdbsdk.PermissionRoleAdmin ||
		PermissionRoleOperator != qrdbsdk.PermissionRoleOperator ||
		PermissionRoleUser != qrdbsdk.PermissionRoleUser ||
		PermissionRoleAuditor != qrdbsdk.PermissionRoleAuditor {
		t.Fatal("role constants diverge from the engine's")
	}
}
