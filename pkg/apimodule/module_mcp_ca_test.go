//go:build mcp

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
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/jeremyhahn/go-xkms/sdk/go/transport"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// The xkms.ca.* tools serve quicbaas's embedded CA through the shared xkmsca
// adapter, so the combined MCP server must declare and register them: a
// tools/call through the registered mcp-go server reaches the CA servicer.
func TestRegisterMCP_ServesTheXKMSCATools(t *testing.T) {
	servicer := xkmsca.New(testca.New(t, "module-mcp-ca"), "example.test")
	backend := newMCPBackend(t)
	backend.SetCAService(servicer)
	m := newMCPModule(t, func() *mcpapi.Server { return backend })

	perms := m.MCPToolPermissions()
	for _, tool := range []string{
		"xkms_ca_getBundle", "xkms_ca_getCert", "xkms_ca_signCSR", "xkms_ca_issueCert",
		"xkms_ca_revokeCert", "xkms_ca_generateCRL", "xkms_ca_isRevoked",
		"xkms_ca_tcg_issueEKCert", "xkms_ca_tcg_issueAKCert", "xkms_ca_tcg_signCSR",
	} {
		_, declared := perms[tool]
		assert.True(t, declared, "CA tool %q must be declared", tool)
	}
	assert.Equal(t, qrdbsdk.Permission("ca:read"), perms["xkms_ca_getBundle"])
	for _, tool := range []string{"xkms_ca_tcg_issueEKCert", "xkms_ca_tcg_issueAKCert", "xkms_ca_tcg_signCSR"} {
		assert.Equal(t, qrdbsdk.Permission("certs:generate"), perms[tool], "TCG CA tool %q", tool)
	}
	// go-xkms's module declares the permission of xkms_ca_tcg_enroll, and
	// go-qrdb's tool registry panics on a second declaration, so this module
	// registers the tool without declaring it.
	_, declared := perms["xkms_ca_tcg_enroll"]
	assert.False(t, declared, "go-xkms's module declares xkms_ca_tcg_enroll")
	_, declared = perms["xkms_generateKey"]
	assert.False(t, declared, "the rest of the xkms. family stays excluded")

	srv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	m.RegisterMCP(srv)

	listed, err := json.Marshal(srv.HandleMessage(context.Background(), json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)))
	require.NoError(t, err)
	var list struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(listed, &list))
	names := make([]string, 0, len(list.Result.Tools))
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
	}
	require.Contains(t, names, "xkms_ca_tcg_enroll")

	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	isError, bundleText := callCATool(t, srv, ctx, "xkms_ca_getBundle", map[string]any{})
	require.False(t, isError, "CA tool must succeed: %s", bundleText)

	// The TCG verbs are refused to a tenant, the enrollment like the EK.
	encoded := base64.StdEncoding.EncodeToString([]byte("tcg"))
	isError, ekText := callCATool(t, srv, ctx, "xkms_ca_tcg_issueEKCert", map[string]any{"common_name": "dev-1", "ek_public_key": encoded})
	require.True(t, isError, "a tenant may not issue an EK certificate: %s", ekText)
	isError, enrollText := callCATool(t, srv, ctx, "xkms_ca_tcg_enroll", map[string]any{"common_name": "dev-1", "packed_csr": encoded})
	require.True(t, isError, "a tenant may not enroll a device: %s", enrollText)
	assert.Equal(t, ekText, enrollText)

	want, err := servicer.GetCABundle(ctx, &transport.GetCABundleRequest{})
	require.NoError(t, err)
	wantJSON, err := json.Marshal(want)
	require.NoError(t, err)
	assert.JSONEq(t, string(wantJSON), bundleText)
}

// callCATool sends one tools/call for tool to srv as the caller in ctx and
// returns the result's error flag and its single text content.
func callCATool(t *testing.T, srv *mcpserver.MCPServer, ctx context.Context, tool string, args map[string]any) (bool, string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	require.NoError(t, err)
	resp := srv.HandleMessage(ctx, raw)
	require.NotNil(t, resp)
	out, err := json.Marshal(resp)
	require.NoError(t, err)
	var decoded struct {
		Error  *json.RawMessage `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(out, &decoded))
	require.Nil(t, decoded.Error, "tools/call must not fail: %s", out)
	require.Len(t, decoded.Result.Content, 1, "result: %s", out)
	return decoded.Result.IsError, decoded.Result.Content[0].Text
}

// TestComposedModules_EnrollToolIsServedOnceAndDeclaredOnce composes this
// module and go-xkms's as pkg/server/qrdb_node.go does. go-xkms declares the
// permission of xkms_ca_tcg_enroll but, built without an MCP server, registers
// no tool; this module registers the tool and does not declare it again,
// because go-qrdb's tool registry panics on a name declared twice.
func TestComposedModules_EnrollToolIsServedOnceAndDeclaredOnce(t *testing.T) {
	backend := newMCPBackend(t)
	m := newMCPModule(t, func() *mcpapi.Server { return backend })
	xkmsModule, err := xkmssdk.NewServiceModule(func() *xkmssdk.XKMSService { return nil })
	require.NoError(t, err)
	declarer, ok := any(xkmsModule).(qrdbsdk.ModuleMCPToolPermissioner)
	require.True(t, ok, "go-xkms's module declares MCP tool permissions")

	xkmsPerms := declarer.MCPToolPermissions()
	assert.Equal(t, qrdbsdk.Permission("certs:generate"), xkmsPerms["xkms_ca_tcg_enroll"])
	for tool := range m.MCPToolPermissions() {
		_, twice := xkmsPerms[tool]
		assert.False(t, twice, "%q is declared by both modules", tool)
	}

	registrar, ok := any(xkmsModule).(interface {
		RegisterMCP(*mcpserver.MCPServer)
	})
	require.True(t, ok, "go-xkms's module has an MCP registration hook")
	xkmsSrv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	registrar.RegisterMCP(xkmsSrv)
	assert.Empty(t, xkmsSrv.ListTools(), "go-xkms's module registers no tool without an MCP server")

	srv := mcpserver.NewMCPServer("test", "0.0.0", mcpserver.WithToolCapabilities(true))
	m.RegisterMCP(srv)
	assert.NotNil(t, srv.GetTool("xkms_ca_tcg_enroll"), "this module registers the enrollment tool")
}
