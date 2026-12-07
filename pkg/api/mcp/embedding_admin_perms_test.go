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

import "testing"

// go-quicbaas#3104 — the MCP tools that flush the shared embedding cache and
// change the default provider require admin:capabilities, as REST and gRPC
// do; an embedding:embed or embedding:list_models grant does not satisfy them.
// The read and generate tools keep their embedding:* grants.
func TestEmbeddingAdminTools_RequireAdminCapabilities(t *testing.T) {
	want := map[string]string{
		"quicbaas_embedding_cache_clear":    "admin:capabilities",
		"quicbaas_embedding_set_default":    "admin:capabilities",
		"quicbaas_embedding_generate":       "embedding:embed",
		"quicbaas_embedding_batch":          "embedding:embed",
		"quicbaas_embedding_list_providers": "embedding:list_models",
		"quicbaas_embedding_get_provider":   "embedding:list_models",
		"quicbaas_embedding_cache_stats":    "embedding:list_models",
	}
	for tool, perm := range want {
		resource, action, ok := getToolQRDBPermission(tool)
		if !ok {
			t.Errorf("tool %q has no permission mapping", tool)
			continue
		}
		got := resource + ":" + action
		if got != perm {
			t.Errorf("tool %q requires %s, want %s", tool, got, perm)
		}
		if perm == "admin:capabilities" && (got == "embedding:embed" || got == "embedding:list_models") {
			t.Errorf("tool %q is satisfied by an embedding-only grant", tool)
		}
	}
}
