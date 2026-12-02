//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-trusted-platform.
//
// go-trusted-platform is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package rest

import (
	"testing"
)

// TestRoutes_OCIRegistryPublicSpecs pins the /v2 OCI distribution routes in
// the route table, so the standalone router and the node's unified HTTP
// surface (ModuleRoutes) both serve them. They are public on the
// platform-token surface: the registry authenticates them itself.
func TestRoutes_OCIRegistryPublicSpecs(t *testing.T) {
	want := []string{
		"GET /v2", "HEAD /v2",
		"GET /v2/*", "HEAD /v2/*", "POST /v2/*", "PUT /v2/*", "PATCH /v2/*", "DELETE /v2/*",
	}
	for name, specs := range map[string][]RouteSpec{"Routes": Routes(), "ModuleRoutes": ModuleRoutes()} {
		got := map[string]RouteSpec{}
		for _, spec := range specs {
			got[spec.Method+" "+spec.Pattern] = spec
		}
		for _, key := range want {
			spec, ok := got[key]
			if !ok {
				t.Errorf("%s: missing %s", name, key)
				continue
			}
			if spec.Group != GroupOCIRegistry {
				t.Errorf("%s: %s group = %v, want GroupOCIRegistry", name, key, spec.Group)
			}
			if spec.Auth != RouteAuthPublic {
				t.Errorf("%s: %s auth = %v, want RouteAuthPublic", name, key, spec.Auth)
			}
			if spec.Handler == nil {
				t.Errorf("%s: %s has no handler", name, key)
			}
		}
	}
}
