//go:build mcp

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// newModuleToolRegistry is a tool registry no module has injected handlers
// into.
func newModuleToolRegistry(t *testing.T) *ToolRegistry {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	return NewToolRegistry(testutil.NewMockQuicBaaS(), log)
}

// TestModuleTools_DefinedAndGated: every tool a module serves is defined here
// and gated as REST and gRPC gate the same verb. The gate is default-deny, so
// a tool with no permission is one nobody can call.
func TestModuleTools_DefinedAndGated(t *testing.T) {
	want := map[string]qrdbToolResource{
		"sdlc_bind":                               {"sdlc", "bind"},
		"sdlc_unbind":                             {"sdlc", "unbind"},
		"sdlc_binding":                            {"sdlc", "read"},
		"sdlc_delivery":                           {"sdlc", "read"},
		"sdlc_forges":                             {"sdlc", "read"},
		"sdlc_onboard":                            {"sdlc", "bind"},
		"sdlc_project_onboard":                    {"sdlc", "bind"},
		"sdlc_conformance":                        {"sdlc", "read"},
		"sdlc_open_work":                          {"sdlc", "read"},
		"sdlc_reviewer":                           {"sdlc", "read"},
		"sdlc_reviewer_set":                       {"sdlc", "bind"},
		"sdlc_reviewer_clear":                     {"sdlc", "bind"},
		"sdlc_issue_create":                       {"sdlc", "issue_create"},
		"sdlc_collaborators":                      {"sdlc", "read"},
		"sdlc_adopt_issue":                        {"orchestrator", "task_create"},
		"quicbaas_sdlc_worker_image":              {"worker_images", "read"},
		"quicbaas_sdlc_worker_image_refresh":      {"worker_images", "refresh"},
		"quicbaas_orchestrator_attention_list":    {"orchestrator", "task_list"},
		"quicbaas_orchestrator_attention_resolve": {"orchestrator", "task_readmit"},
	}
	registered := map[string]bool{}
	for _, tool := range newModuleToolRegistry(t).ListTools() {
		registered[tool.Name] = true
	}
	for name := range moduleTools {
		assert.True(t, registered[name], "%s has no definition", name)
		assert.Contains(t, want, name)
	}
	assert.Len(t, moduleTools, len(want))
	for name, perm := range want {
		assert.Equal(t, perm, qrdbToolExactMapping[name], name)
	}
	assert.False(t, isModuleTool("project_get"), "a project tool is not a module's tool")
	assert.Len(t, ModuleToolNames(), len(moduleTools))
}

// TestModuleTools_RefusedWithoutAHandler: a tool no module serves on this node
// answers unavailable, and a name that is not a module's tool is unknown.
func TestModuleTools_RefusedWithoutAHandler(t *testing.T) {
	registry := newModuleToolRegistry(t)
	for name := range moduleTools {
		_, err := registry.ExecuteTool(context.Background(), name, map[string]interface{}{})
		var refused *qberrors.QBError
		require.ErrorAs(t, err, &refused, name)
		assert.Equal(t, qberrors.ErrUnavailable, refused.Code, name)
	}
	registry.SetModuleTools(map[string]ModuleToolHandler{
		"sdlc_nope": func(context.Context, map[string]interface{}) (interface{}, error) { return "answered", nil },
	})
	_, err := registry.ExecuteTool(context.Background(), "sdlc_nope", nil)
	require.Error(t, err, "a handler for a tool this package does not define was routed")
	_, err = registry.executeModuleTool(context.Background(), "sdlc_nope", nil)
	require.Error(t, err)
}

// TestServerSetModuleTools_RoutesToTheHandler: the injected handler gets the
// call's context and arguments, and its result and error reach the caller.
func TestServerSetModuleTools_RoutesToTheHandler(t *testing.T) {
	type key struct{}
	boom := errors.New("handler refused")
	for name := range moduleTools {
		server := &Server{tools: newModuleToolRegistry(t)}
		server.SetModuleTools(map[string]ModuleToolHandler{
			name: func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
				assert.Equal(t, "bound", ctx.Value(key{}))
				if args["project_id"] != "p1" {
					return nil, boom
				}
				return "answered " + name, nil
			},
		})
		ctx := context.WithValue(context.Background(), key{}, "bound")
		got, err := server.tools.ExecuteTool(ctx, name, map[string]interface{}{"project_id": "p1"})
		require.NoError(t, err, name)
		assert.Equal(t, "answered "+name, got)
		_, err = server.tools.ExecuteTool(ctx, name, map[string]interface{}{"project_id": "p2"})
		require.ErrorIs(t, err, boom, name)
	}
	(&Server{}).SetModuleTools(nil) // no registry: a no-op, like the other setters
}

// TestSDLCBindingSchema_DescribesClusteringNotTheTrain keeps the tool's schema
// honest: an agent reading it learns the clustering policy exists, and finds
// no merge_train setting, which is retired with the merge train (SF-TR-01).
func TestSDLCBindingSchema_DescribesClusteringNotTheTrain(t *testing.T) {
	properties := sdlcBindingSchema["properties"].(map[string]interface{})
	if _, ok := properties["merge_train"]; ok {
		t.Fatalf("the binding schema still describes the retired merge_train")
	}
	block, ok := properties["clustering"].(map[string]interface{})
	if !ok {
		t.Fatalf("the binding schema lacks %q", "clustering")
	}
	fields := block["properties"].(map[string]interface{})
	for _, key := range []string{"disabled", "max_size"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("clustering lacks %s", key)
		}
	}
	capField, ok := properties["open_pr_cap"].(map[string]interface{})
	if !ok || capField["type"] != "integer" || capField["minimum"] != 1 {
		t.Fatalf("the binding schema does not describe open_pr_cap as an integer of at least 1: %v", properties["open_pr_cap"])
	}
}
