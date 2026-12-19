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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oneLine collapses the line breaks and indentation of wrapped markdown.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// ragEntryHeading opens the rag row's changelog entry (go-quicbaas#1672).
const ragEntryHeading = "**The rag row of the SPEC"

// ragChangelogEntry returns the rag row's changelog entry on one line: from
// its changelog.d fragment while unreleased, or from CHANGELOG.md once
// `make changelog` has folded the fragment into a release (#3622).
func ragChangelogEntry(t *testing.T, root string) string {
	t.Helper()
	fragment, err := os.ReadFile(filepath.Join(root, "changelog.d", "1672-rag-shipped.md"))
	if err == nil {
		return oneLine(string(fragment))
	}
	if !os.IsNotExist(err) {
		t.Fatalf("read changelog.d/1672-rag-shipped.md: %v", err)
	}
	changelog := oneLine(readFile(t, filepath.Join(root, "CHANGELOG.md")))
	start := strings.Index(changelog, ragEntryHeading)
	if start < 0 {
		t.Fatal("neither changelog.d/1672-rag-shipped.md nor CHANGELOG.md carries the rag row entry")
	}
	entry := changelog[start:]
	// The entry ends where the next bullet or heading starts.
	for _, next := range []string{" - ", " #"} {
		if end := strings.Index(entry, next); end >= 0 {
			entry = entry[:end]
		}
	}
	return entry
}


// TestRAGChangelogEntryAfterRelease: once a release folds the fragment into
// CHANGELOG.md, the entry is read from there, up to the next entry (#3622).
func TestRAGChangelogEntryAfterRelease(t *testing.T) {
	root := t.TempDir()
	changelog := "# Changelog\n\n## v1.0.0\n\n### Changed\n\n" +
		"- **The rag row of the SPEC stays in progress (go-quicbaas#1672).** On a\n" +
		"  clustered node document ingest and delete are refused.\n" +
		"- **Another entry.** The row of the SPEC is shipped.\n\n### Fixed\n"
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte(changelog), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := ragChangelogEntry(t, root)
	if !strings.Contains(entry, "clustered node document ingest and delete are refused") {
		t.Errorf("entry = %q, want the folded rag entry", entry)
	}
	if strings.Contains(entry, "Another entry") || strings.Contains(entry, "is shipped") {
		t.Errorf("entry = %q runs into the next entry", entry)
	}
}

// TestRAGDocsStateTheClusteredWriteRefusal: the shared go-qrdb RAG service
// refuses document ingest and delete on a clustered node. While it does, the
// RAG API docs and the changelog say so, and the changelog does not call the
// rag row shipped (#3526).
func TestRAGDocsStateTheClusteredWriteRefusal(t *testing.T) {
	server := readFile(t, filepath.Join(repoRoot, "pkg", "server", "lifecycle_qrdb_rag.go"))
	if !strings.Contains(server, "type qrdbRAGClusteredMutationError struct") {
		return
	}
	api := oneLine(readFile(t, filepath.Join(repoRoot, "docs", "rag", "api.md")))
	if !strings.Contains(api, "On a clustered node `RAGIngestDocument` and `RAGDeleteDocument` are refused") {
		t.Error("docs/rag/api.md does not state that a clustered node refuses RAG ingest and delete")
	}
	entry := ragChangelogEntry(t, repoRoot)
	if strings.Contains(entry, "row of the SPEC is shipped") {
		t.Error("the rag changelog entry calls the rag row shipped while a clustered node refuses RAG ingest and delete")
	}
	if !strings.Contains(entry, "clustered node document ingest and delete are refused") {
		t.Error("the rag changelog entry does not name the clustered ingest and delete refusal")
	}
}

// TestRAGDocsStateTheMCPChunkMinSizeRefusal: the SDK's MCP adapter refuses an
// ingest with a nonzero ChunkMinSize that the other transports forward.
// While it does, the changelog makes no unqualified parity claim and the RAG
// API docs name the gap (#3526).
func TestRAGDocsStateTheMCPChunkMinSizeRefusal(t *testing.T) {
	adapter := readFile(t, filepath.Join(repoRoot, "sdk", "go", "transport", "mcp", "qrdb_rag_client.go"))
	if !strings.Contains(adapter, `Field: "chunk_min_size"`) {
		return
	}
	api := oneLine(readFile(t, filepath.Join(repoRoot, "docs", "rag", "api.md")))
	if !strings.Contains(api, "Over MCP an ingest with a nonzero `ChunkMinSize` is refused") {
		t.Error("docs/rag/api.md does not state that MCP refuses a nonzero ChunkMinSize")
	}
	entry := ragChangelogEntry(t, repoRoot)
	if !strings.Contains(entry, "short of full parity") || !strings.Contains(entry, "`ChunkMinSize` is refused") {
		t.Error("the rag changelog entry claims transport parity while MCP refuses a nonzero ChunkMinSize")
	}
}
