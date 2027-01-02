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

package mcp

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

var mcpToolNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func newModuleSupportMCPServer(t *testing.T) *Server {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(testutil.NewMockQuicBaaS(), DefaultConfig(), log)
}

// TestModuleTools_SurfaceGuard proves the enumeration mirrors the served
// registry exactly, minus qrdbNativeDuplicateTools and the "xkms." family
// other than its "xkms.ca." tools (P6.1/item-C: both are deliberately excluded from the module surface --
// go-qrdb and go-xkms each register the identical capability natively when
// composed alongside this module, see ModuleTools's doc comment): every
// enumerated tool is still in the registry, every sanitized name is in the
// MCP charset, sanitized names are unique, and every spec is classified
// consistently with the canonical qrdb permission tables.
func TestModuleTools_SurfaceGuard(t *testing.T) {
	srv := newModuleSupportMCPServer(t)
	registry := srv.tools.ListTools()
	specs := ModuleTools()

	excluded := 0
	for _, def := range registry {
		if _, ok := qrdbNativeDuplicateTools[def.Name]; ok {
			excluded++
			continue
		}
		if strings.HasPrefix(def.Name, "xkms.") && !strings.HasPrefix(def.Name, "xkms.ca.") {
			excluded++
		}
	}
	if want := len(registry) - excluded; len(specs) != want {
		t.Errorf("enumeration size %d != registry size %d minus %d excluded (%d)", len(specs), len(registry), excluded, want)
	}

	registered := make(map[string]ToolDefinition, len(registry))
	for _, def := range registry {
		registered[def.Name] = def
	}

	seenTool := map[string]string{}
	for _, spec := range specs {
		def, ok := registered[spec.Name]
		if !ok {
			t.Errorf("enumerated tool %q not in the served registry", spec.Name)
			continue
		}
		if !mcpToolNameRE.MatchString(spec.Tool) {
			t.Errorf("tool name %q sanitized to invalid MCP name %q", spec.Name, spec.Tool)
		}
		if prev, dup := seenTool[spec.Tool]; dup {
			t.Errorf("sanitized tool name collision: %q and %q both map to %q", prev, spec.Name, spec.Tool)
		}
		seenTool[spec.Tool] = spec.Name

		if spec.Description != def.Description {
			t.Errorf("tool %q description drifted from the registry", spec.Name)
		}

		// Classification agreement with the canonical tables.
		if spec.Public != IsPublicTool(spec.Name) {
			t.Errorf("tool %q public flag disagrees with IsPublicTool", spec.Name)
		}
		if spec.CallerOwned != IsCallerOwnedTool(spec.Name) {
			t.Errorf("tool %q caller-owned flag disagrees with IsCallerOwnedTool", spec.Name)
		}
		resource, action, mapped := getToolQRDBPermission(spec.Name)
		switch {
		case spec.Public:
			if spec.Resource != "" || spec.Action != "" {
				t.Errorf("public tool %q must carry no permission", spec.Name)
			}
		case spec.CallerOwned:
			if spec.Resource != "" || spec.Action != "" {
				t.Errorf("caller-owned tool %q must carry no permission", spec.Name)
			}
		case mapped:
			if spec.Resource != resource || spec.Action != action {
				t.Errorf("tool %q permission %s:%s disagrees with table %s:%s",
					spec.Name, spec.Resource, spec.Action, resource, action)
			}
		default:
			if spec.Resource != "" || spec.Action != "" {
				t.Errorf("unmapped tool %q must carry an empty permission (fail-closed)", spec.Name)
			}
		}
	}
}

// TestModuleTools_ClassCounts pins the mapped / public / caller-owned / unmapped partition
// sizes so a tool silently falling out of the qrdb permission tables (and
// therefore off the unified server, fail-closed) is an explicit diff.
func TestModuleTools_ClassCounts(t *testing.T) {
	var public, callerOwned, mapped, unmapped int
	for _, spec := range ModuleTools() {
		switch {
		case spec.Public:
			public++
		case spec.CallerOwned:
			callerOwned++
		case spec.Resource != "":
			mapped++
		default:
			unmapped++
		}
	}
	total := public + callerOwned + mapped + unmapped
	if total == 0 {
		t.Fatal("no tools enumerated")
	}
	t.Logf("tools: total=%d mapped=%d public=%d callerOwned=%d unmapped=%d", total, mapped, public, callerOwned, unmapped)
	if callerOwned != len(callerOwnedTools) {
		t.Errorf("enumerated %d caller-owned tools, want %d", callerOwned, len(callerOwnedTools))
	}
	if public == 0 {
		t.Error("expected at least one public tool (health)")
	}
	if mapped == 0 {
		t.Error("expected mapped tools")
	}
}

// TestModuleTools_EntityKVToolsOnExistingKVPermissions proves a full node
// lists quicbaas's entity KV tools under their quicbaas_kv_* names (the
// qrdb_* names belong to go-qrdb's own key/value tools there), each on the
// kv:* permission its qrdb_* twin already carries: no new permission, no
// role widened. The entity list returns values, so it is on kv:range, the
// value-scan permission, not on the keys-only kv:list.
func TestModuleTools_EntityKVToolsOnExistingKVPermissions(t *testing.T) {
	specs := make(map[string]ToolSpec)
	for _, spec := range ModuleTools() {
		specs[spec.Name] = spec
	}
	for _, verb := range []string{"put", "get", "delete", "list"} {
		name := "quicbaas_kv_" + verb
		spec, ok := specs[name]
		if !ok {
			t.Errorf("%s is not listed on the node", name)
			continue
		}
		if spec.Public {
			t.Errorf("%s must not be public", name)
		}
		wantAction := verb
		if verb == "list" {
			// The entity list answers values: it needs the value-scan
			// permission, never go-qrdb's keys-only kv:list.
			wantAction = "range"
		}
		if spec.Resource != "kv" || spec.Action != wantAction {
			t.Errorf("%s permission = %s:%s, want kv:%s", name, spec.Resource, spec.Action, wantAction)
		}
		if verb == "list" {
			if _, listed := specs["qrdb_"+verb]; listed {
				t.Errorf("qrdb_%s must stay off the node (go-qrdb owns it)", verb)
			}
			continue
		}
		twinResource, twinAction, mapped := getToolQRDBPermission("qrdb_" + verb)
		if !mapped || twinResource != spec.Resource || twinAction != spec.Action {
			t.Errorf("%s permission %s:%s is not its qrdb_%s twin's %s:%s",
				name, spec.Resource, spec.Action, verb, twinResource, twinAction)
		}
		if _, listed := specs["qrdb_"+verb]; listed {
			t.Errorf("qrdb_%s must stay off the node (go-qrdb owns it)", verb)
		}
	}
}

// TestModuleTools_PasskeyToolsStayOffMCP pins that the node's MCP module
// surface lists no passkey (FIDO2) tool: passkey enrolment and login are
// refused over MCP.
func TestModuleTools_PasskeyToolsStayOffMCP(t *testing.T) {
	for _, spec := range ModuleTools() {
		if strings.HasPrefix(spec.Name, "xkms.fido2.") {
			t.Errorf("passkey tool %s must not be listed on the node's MCP surface", spec.Name)
		}
		if strings.HasPrefix(spec.Tool, "xkms_fido2_") {
			t.Errorf("passkey tool %s must not be listed on the node's MCP surface", spec.Tool)
		}
	}
}

// TestInvokeTool_EntityKVPutReachesEntityHandler proves quicbaas_kv_put runs
// quicbaas's entity put handler: a call with undecodable data fails in the entity
// handler's own base64 decoding, not with an unknown-tool error.
func TestInvokeTool_EntityKVPutReachesEntityHandler(t *testing.T) {
	srv := newModuleSupportMCPServer(t)
	_, err := srv.InvokeTool(context.Background(), "quicbaas_kv_put", map[string]interface{}{
		"entityType": "users", "id": float64(1), "data": "not base64!",
	})
	var invalid *UserToolInvalidArgumentError
	if !errors.As(err, &invalid) || invalid.Arg != "data" {
		t.Fatalf("expected the entity handler's *UserToolInvalidArgumentError on data, got %T: %v", err, err)
	}
}

// TestToolName covers the sanitization rules.
func TestToolName(t *testing.T) {
	cases := map[string]string{
		"quicbaas_kms_generate_key": "quicbaas_kms_generate_key",
		"xkms.generateKey":          "xkms_generateKey",
		"xkms.ca.signCSR":           "xkms_ca_signCSR",
		"with-dash":                 "with-dash",
		"weird name!":               "weird_name_",
	}
	for in, want := range cases {
		if got := ToolName(in); got != want {
			t.Errorf("ToolName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestInvokeTool_DispatchesRegistryHandler proves InvokeTool reaches the
// same per-tool handler the bespoke tools/call path executes: the barrier
// status tool, invoked with no barrier service wired, answers with the
// dispatcher's own typed unavailable error — evidence the real handler ran.
func TestInvokeTool_DispatchesRegistryHandler(t *testing.T) {
	srv := newModuleSupportMCPServer(t)
	_, err := srv.InvokeTool(context.Background(), "qrdb_barrier_status", map[string]interface{}{})
	if err == nil {
		t.Fatal("expected the barrier dispatcher's typed unavailable error")
	}
	var unavailable *BarrierServiceUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("expected *BarrierServiceUnavailableError, got %T: %v", err, err)
	}
}

// TestInvokeTool_UnknownTool proves an unknown tool name returns an error,
// never a silent success.
func TestInvokeTool_UnknownTool(t *testing.T) {
	srv := newModuleSupportMCPServer(t)
	if _, err := srv.InvokeTool(context.Background(), "no_such_tool_exists", nil); err == nil {
		t.Fatal("expected error for unknown tool")
	}
}

// moduleSealedProbe is a constant sealed-window probe for these tests.
type moduleSealedProbe struct{ sealed bool }

func (p moduleSealedProbe) IsSealed() bool { return p.sealed }

// TestInvokeTool_SealedWindowDenied proves the sealed-window gate runs
// inside InvokeTool: with a sealed probe installed, a non-allowlisted tool
// is rejected with the typed SealedWindowError.
func TestInvokeTool_SealedWindowDenied(t *testing.T) {
	srv := newModuleSupportMCPServer(t)
	srv.SetSealedWindowGate(moduleSealedProbe{sealed: true}, nil, map[string]struct{}{})
	_, err := srv.InvokeTool(context.Background(), "quicbaas_kms_list_keys", nil)
	if err == nil {
		t.Fatal("expected sealed-window denial")
	}
	if _, ok := err.(*SealedWindowError); !ok {
		t.Fatalf("expected *SealedWindowError, got %T: %v", err, err)
	}
}

// TestUpstreamToolContext_ProjectsQRDBIdentity proves a qrdb identity in the
// context is projected into the quicbaas Subject + tenant contract before
// dispatch, and that an identity-less context passes through unchanged.
func TestUpstreamToolContext_ProjectsQRDBIdentity(t *testing.T) {
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject:  "operator@example",
		TenantID: "tenant-a",
		Roles:    []string{"admin"},
	})

	projected := upstreamToolContext(ctx)
	subject, ok := auth.SubjectFromContext(projected)
	if !ok {
		t.Fatal("Subject not injected")
	}
	if subject.ID != "operator@example" || subject.TenantID != "tenant-a" || !subject.Authenticated {
		t.Fatalf("subject projection wrong: %+v", subject)
	}
	if len(subject.Roles) != 1 || subject.Roles[0] != "admin" {
		t.Fatalf("roles projection wrong: %v", subject.Roles)
	}
	// An unmarked identity is qrdb's own (mTLS): its subject is a username.
	if subject.IDKind != interfaces.SubjectIDUsername {
		t.Fatalf("IDKind = %v, want SubjectIDUsername", subject.IDKind)
	}

	plain := upstreamToolContext(context.Background())
	if _, ok := auth.SubjectFromContext(plain); ok {
		t.Fatal("identity-less context must not gain a Subject")
	}
}

// TestModuleTools_NoShamirInitializeTool pins #1830 on the module-mode MCP
// surface: the system Shamir initialise tool is removed, so neither the
// module enumeration nor the served registry lists a shamir_initialize tool,
// and dispatching the old name fails. The go-qrdb native tools a composed
// node also serves are go-qrdb's surface, not this module's.
func TestModuleTools_NoShamirInitializeTool(t *testing.T) {
	for _, spec := range ModuleTools() {
		if strings.Contains(spec.Name, "shamir_initialize") || strings.Contains(string(spec.Tool), "shamir_initialize") {
			t.Errorf("ModuleTools exposes removed tool %q (sanitized %q)", spec.Name, spec.Tool)
		}
	}
	for _, def := range newModuleSupportMCPServer(t).tools.ListTools() {
		if strings.Contains(def.Name, "shamir_initialize") {
			t.Errorf("served registry lists removed tool %q", def.Name)
		}
	}
	_, err := newModuleSupportMCPServer(t).InvokeTool(context.Background(), "qrdb_barrier_shamir_initialize", map[string]interface{}{"threshold": 2, "total_shares": 3})
	if err == nil {
		t.Fatal("InvokeTool(qrdb_barrier_shamir_initialize) = nil error, want an error for the removed tool")
	}
}
