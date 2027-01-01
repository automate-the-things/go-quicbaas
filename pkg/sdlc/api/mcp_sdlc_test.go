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

package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// newMCPRegistry is core's tool registry over svc with the factory's handlers
// injected, as the server start assembles it.
func newMCPRegistry(svc service.QuicBaaS, log *logger.Logger) *mcpapi.ToolRegistry {
	registry := mcpapi.NewToolRegistry(svc, log)
	registry.SetModuleTools(NewMCPHandlers(svc).Tools())
	return registry
}

// newFactoryRegistry is newMCPRegistry over a node running svc; nil is a node
// without the factory.
func newFactoryRegistry(t *testing.T, svc *service.SDLCService) *mcpapi.ToolRegistry {
	t.Helper()
	mock := testutil.NewMockQuicBaaS()
	mock.SetSDLCService(svc)
	return newMCPRegistry(mock, sdlcTestLogger(t))
}

// TestMCPHandlers_AnswerEveryModuleTool: core defines the tools and this
// package answers them, so a tool on one side only is a tool nobody can call.
func TestMCPHandlers_AnswerEveryModuleTool(t *testing.T) {
	var names []string
	for name, handler := range NewMCPHandlers(nilSDLCProvider{}).Tools() {
		require.NotNil(t, handler, name)
		names = append(names, name)
	}
	assert.ElementsMatch(t, mcpapi.ModuleToolNames(), names)
}

// TestMCPHandlers_RefuseWithoutTheFactory: every tool answers unavailable on a
// node that does not run the factory, with a provider or without one.
func TestMCPHandlers_RefuseWithoutTheFactory(t *testing.T) {
	registry := newFactoryRegistry(t, nil)
	unwired := NewMCPHandlers(nil).Tools()
	for name, handler := range NewMCPHandlers(nilSDLCProvider{}).Tools() {
		args := map[string]interface{}{"project_id": "p", "binding": map[string]interface{}{"project_id": "p"}}
		for from, call := range map[string]mcpapi.ModuleToolHandler{
			"no service":  handler,
			"no provider": unwired[name],
			"the registry": func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
				return registry.ExecuteTool(ctx, name, args)
			},
		} {
			_, err := call(context.Background(), args)
			var refused *qberrors.QBError
			require.ErrorAs(t, err, &refused, "%s, %s", name, from)
			assert.Equal(t, qberrors.ErrUnavailable, refused.Code, "%s, %s", name, from)
		}
	}
}

// TestSDLCForgesTool_ListsTheRegisteredAdapters renders the build's registered forge adapters. The
// sdlc package registers the Gitea factory in its own init, so a build carrying
// the module always carries at least that one.
func TestSDLCForgesTool_ListsTheRegisteredAdapters(t *testing.T) {
	registry := newFactoryRegistry(t, &service.SDLCService{})

	result, err := registry.ExecuteTool(context.Background(), "sdlc_forges", nil)
	if err != nil {
		t.Fatalf("sdlc_forges: %v", err)
	}

	payload, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("sdlc_forges returned %T, want map[string]interface{}", result)
	}
	forges, ok := payload["forges"].([]string)
	if !ok {
		t.Fatalf("forges is %T, want []string", payload["forges"])
	}
	registered := sdlc.RegisteredForgeTypes()
	if len(forges) != len(registered) {
		t.Fatalf("got %d forges, registry holds %d", len(forges), len(registered))
	}
	if payload["count"] != len(registered) {
		t.Errorf("count is %v but %d forges were returned", payload["count"], len(forges))
	}
	for i, want := range registered {
		if forges[i] != string(want) {
			t.Fatalf("forge %d: got %q, want %q (the registry's sort order must be preserved)",
				i, forges[i], want)
		}
	}
}
