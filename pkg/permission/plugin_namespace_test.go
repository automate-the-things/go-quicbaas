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

package permission

import (
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

func permissionGuard(perms []qrdbsdk.Permission) error {
	for _, p := range perms {
		if err := pluginns.CheckCore(pluginns.SurfacePermission, string(p), "go-quicbaas"); err != nil {
			return err
		}
	}
	return nil
}

// TestPluginNamespace_CorePermissionsOutsideReserved: no permission
// go-quicbaas contributes has a resource inside the plugin prefix ext.
// (SPEC row plugin-namespace).
func TestPluginNamespace_CorePermissionsOutsideReserved(t *testing.T) {
	perms := All()
	if len(perms) == 0 {
		t.Fatal("no permissions read")
	}
	if err := permissionGuard(perms); err != nil {
		t.Fatal(err)
	}
}

func TestPluginNamespace_PermissionGuardFailsOnPlanted(t *testing.T) {
	err := permissionGuard(append(All(), qrdbsdk.Permission("ext.billing.invoices:read")))
	var rn *pluginns.ReservedNameError
	if !errors.As(err, &rn) || rn.Surface != pluginns.SurfacePermission || rn.Name != "ext.billing.invoices:read" {
		t.Fatalf("guard = %v, want *ReservedNameError naming the planted permission", err)
	}
}
