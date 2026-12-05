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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// TestMCPSpawnSession_PreservesEnvKeys checks that a spawn sent through the
// SDK transport carries environment variable names exactly as the caller gave
// them: the snake_case conversion of argument keys must not reach them.
func TestMCPSpawnSession_PreservesEnvKeys(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_orchestrator_spawn",
		assertArgs: func(t *testing.T, args map[string]interface{}) {
			if args["backend"] != "claude" {
				t.Errorf("backend argument = %v, want claude", args["backend"])
			}
			env, ok := args["env"].(map[string]interface{})
			if !ok {
				t.Fatalf("env argument = %#v, want a map", args["env"])
			}
			want := map[string]string{"FOO": "bar", "MixedCase_Var": "x"}
			if len(env) != len(want) {
				t.Errorf("env argument = %v, want exactly %v", env, want)
			}
			for k, v := range want {
				if env[k] != v {
					t.Errorf("env[%q] = %v, want %q", k, env[k], v)
				}
			}
			for _, k := range []string{"foo", "mixed_case__var", "mixed_case_var"} {
				if _, found := env[k]; found {
					t.Errorf("env argument carries converted key %q: %v", k, env)
				}
			}
		},
		result: map[string]interface{}{"session_id": "sess-1", "backend": "claude"},
	})
	defer cleanup()

	if _, err := tr.Request(context.Background(), "quicbaas.Orchestrator", "SpawnSession",
		&orchestrator.SpawnSessionRequest{
			Backend: "claude",
			Env:     map[string]string{"FOO": "bar", "MixedCase_Var": "x"},
		}); err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
}
