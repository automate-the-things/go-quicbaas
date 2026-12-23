//go:build rest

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

package apimodule

import (
	"testing"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

// TestPluginNamespace_CoreRESTOutsideReserved: no route the module registers,
// nor the permission it declares, falls inside a reserved plugin namespace.
func TestPluginNamespace_CoreRESTOutsideReserved(t *testing.T) {
	specs := restapi.ModuleRoutes()
	if len(specs) == 0 {
		t.Fatal("no REST routes read")
	}
	var patterns, perms []string
	for _, spec := range specs {
		patterns = append(patterns, spec.Pattern)
		if spec.Resource != "" {
			perms = append(perms, spec.Resource+":"+spec.Action)
		}
	}
	if err := coreNamespaceGuard(pluginns.SurfaceREST, patterns); err != nil {
		t.Fatal(err)
	}
	if err := coreNamespaceGuard(pluginns.SurfacePermission, perms); err != nil {
		t.Fatal(err)
	}
}
