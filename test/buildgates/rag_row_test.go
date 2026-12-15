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

package buildgates

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestRAGDocsStateTheClusteredWriteRefusal: the shared go-qrdb RAG service
// refuses document ingest and delete on a clustered node. While it does, the
// RAG API docs and the changelog say so, and the changelog does not call the
// rag row shipped (#3526).
func TestRAGDocsStateTheClusteredWriteRefusal(t *testing.T) {
	server := readFile(t, filepath.Join(repoRoot, "pkg", "server", "lifecycle_qrdb_rag.go"))
	if !strings.Contains(server, "type qrdbRAGClusteredMutationError struct") {
		return
	}
	api := readFile(t, filepath.Join(repoRoot, "docs", "rag", "api.md"))
	if !strings.Contains(api, "On a clustered node `RAGIngestDocument` and `RAGDeleteDocument` are refused") {
		t.Error("docs/rag/api.md does not state that a clustered node refuses RAG ingest and delete")
	}
	fragment := readFile(t, filepath.Join(repoRoot, "changelog.d", "1672-rag-shipped.md"))
	if strings.Contains(fragment, "row of the SPEC is shipped") {
		t.Error("changelog.d/1672-rag-shipped.md calls the rag row shipped while a clustered node refuses RAG ingest and delete")
	}
	if !strings.Contains(fragment, "clustered node document ingest and delete are refused") {
		t.Error("changelog.d/1672-rag-shipped.md does not name the clustered ingest and delete refusal")
	}
}
