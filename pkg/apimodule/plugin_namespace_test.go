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
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

// coreNamespaceGuard is the core half of SPEC row plugin-namespace: it returns
// the first built-in name on surface that falls inside a reserved plugin
// namespace (pkg/pluginns), or nil.
func coreNamespaceGuard(surface pluginns.Surface, names []string) error {
	for _, n := range names {
		if err := pluginns.CheckCore(surface, n, "go-quicbaas"); err != nil {
			return err
		}
	}
	return nil
}

// grpcPackages returns the proto package of every gRPC service the module
// registers (and so of every QUIC key, which RegisterQUIC projects from the
// same descriptors).
func grpcPackages(t *testing.T) []string {
	t.Helper()
	out := make([]string, 0, len(grpcRegistrations))
	for _, r := range grpcRegistrations {
		svc := r.desc.ServiceName
		i := strings.LastIndexByte(svc, '.')
		if i <= 0 {
			t.Fatalf("service %q has no proto package", svc)
		}
		out = append(out, svc[:i])
	}
	return out
}

func TestPluginNamespace_CoreGRPCPackagesOutsideReserved(t *testing.T) {
	pkgs := grpcPackages(t)
	if len(pkgs) == 0 {
		t.Fatal("no gRPC registrations read")
	}
	if err := coreNamespaceGuard(pluginns.SurfaceGRPC, pkgs); err != nil {
		t.Fatal(err)
	}
}

func TestPluginNamespace_GuardFailsOnPlantedName(t *testing.T) {
	cases := []struct {
		surface pluginns.Surface
		names   []string
	}{
		{pluginns.SurfaceGRPC, append(grpcPackages(t), "ext.billing.v1")},
		{pluginns.SurfaceREST, []string{"/api/v1/agents", "/api/v1/ext/billing"}},
		{pluginns.SurfaceMCP, []string{"quicbaas_agent_list", "ext_billing_list"}},
		{pluginns.SurfacePermission, []string{"agents:read", "ext.billing:read"}},
		{pluginns.SurfaceStorage, []string{"__sys:services/", "ext/billing/"}},
	}
	for _, c := range cases {
		err := coreNamespaceGuard(c.surface, c.names)
		var rn *pluginns.ReservedNameError
		if !errors.As(err, &rn) || rn.Surface != c.surface {
			t.Errorf("%s: guard = %v, want *ReservedNameError naming the surface", c.surface, err)
			continue
		}
		if !strings.Contains(err.Error(), string(c.surface)) || rn.Name != c.names[len(c.names)-1] {
			t.Errorf("%s: guard = %v, want the planted name named", c.surface, err)
		}
	}
}
