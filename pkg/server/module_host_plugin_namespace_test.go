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

package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

// surfaceTestModule is a host module that registers gRPC services and MCP
// tools, for the plugin namespace check at NewServer (SPEC row
// plugin-namespace).
type surfaceTestModule struct {
	hostTestModule

	services  []string
	tools     []string
	panicGRPC bool
}

func (m *surfaceTestModule) RegisterGRPC(reg grpc.ServiceRegistrar) {
	if m.panicGRPC {
		panic("boom")
	}
	for _, svc := range m.services {
		reg.RegisterService(&grpc.ServiceDesc{ServiceName: svc, HandlerType: (*any)(nil)}, struct{}{})
	}
}

func (m *surfaceTestModule) RegisterQUIC(reg grpc.ServiceRegistrar) { m.RegisterGRPC(reg) }

func (m *surfaceTestModule) RegisterMCP(s *mcpserver.MCPServer) {
	for _, name := range m.tools {
		s.AddTool(mcp.NewTool(name), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("ok"), nil
		})
	}
}

func TestNewServer_RefusesHostModuleInPluginNamespace(t *testing.T) {
	tests := []struct {
		name    string
		mod     qrdbsdkserver.ServiceModule
		surface pluginns.Surface
		bad     string
	}{
		{"module name", newHostTestModule("ext.x", "/api/v1/x"), pluginns.SurfaceModule, "ext.x"},
		{"gRPC package", &surfaceTestModule{
			hostTestModule: hostTestModule{name: "platform"},
			services:       []string{"trustedplatform.v1.Devices", "ext.billing.v1.Billing"},
		}, pluginns.SurfaceGRPC, "ext.billing.v1"},
		{"MCP tool", &surfaceTestModule{
			hostTestModule: hostTestModule{name: "platform"},
			tools:          []string{"tp_device_list", "ext_billing_list"},
		}, pluginns.SurfaceMCP, "ext_billing_list"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := NewServer(config.Default(), WithModule(tc.mod))
			require.Error(t, err)
			assert.Nil(t, srv)
			var rn *pluginns.ReservedNameError
			require.ErrorAs(t, err, &rn)
			assert.Equal(t, tc.surface, rn.Surface)
			assert.Equal(t, tc.bad, rn.Name)
			assert.Contains(t, rn.Owner, "host module")
		})
	}
}

func TestNewServer_AdmitsHostModuleOutsidePluginNamespaces(t *testing.T) {
	mod := &surfaceTestModule{
		hostTestModule: *newHostTestModule("platform", "/api/v1/platform/devices"),
		services:       []string{"trustedplatform.v1.Devices"},
		tools:          []string{"tp_device_list"},
	}
	srv, err := NewServer(config.Default(), WithModule(mod))
	require.NoError(t, err)
	require.NotNil(t, srv)
}

func TestNewServer_HostModuleProbePanicIsTyped(t *testing.T) {
	mod := &surfaceTestModule{hostTestModule: hostTestModule{name: "platform"}, panicGRPC: true}
	_, err := NewServer(config.Default(), WithModule(mod))
	var probe *HostModuleProbeError
	require.ErrorAs(t, err, &probe)
	assert.Equal(t, "platform", probe.Module)
	assert.Equal(t, "gRPC", probe.Surface)
	assert.Contains(t, err.Error(), "boom")
}

func TestAssertNoHostModuleRouteConflicts_PluginNamespaceIsRefused(t *testing.T) {
	tests := []struct {
		name    string
		route   hostTestRoute
		surface pluginns.Surface
		bad     string
	}{
		{"route under /api/v1/ext/", hostTestRoute{method: http.MethodGet, pattern: "/api/v1/ext/billing"}, pluginns.SurfaceREST, "/api/v1/ext/billing"},
		{"public route under /api/v1/ext/", hostTestRoute{method: http.MethodGet, pattern: "/api/v1/ext/x", public: true}, pluginns.SurfaceREST, "/api/v1/ext/x"},
		{"param route capturing ext", hostTestRoute{method: http.MethodGet, pattern: "/api/v1/{kind}/x"}, pluginns.SurfaceREST, "/api/v1/{kind}/x"},
		{"permission in ext.", hostTestRoute{method: http.MethodGet, pattern: "/api/v1/platform/x", perm: "ext.billing:read"}, pluginns.SurfacePermission, "ext.billing:read"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := assertNoHostModuleRouteConflicts(nil, []qrdbsdkserver.ServiceModule{&hostTestModule{
				name: "platform", routes: []hostTestRoute{tc.route},
			}})
			var rn *pluginns.ReservedNameError
			require.ErrorAs(t, err, &rn)
			assert.Equal(t, tc.surface, rn.Surface)
			assert.Equal(t, tc.bad, rn.Name)
			assert.Equal(t, "host module platform", rn.Owner)
		})
	}
}
