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

//go:build integration && rag

package rag

// The RAG index tools validate their path input against the configured
// ingest root (rag.ingest_root). The integration cluster configures none, so
// both tools must refuse every call with an error naming the setting.
//
// The CLI reaches the index tools only through `quicbaas mcp call` on the mcp
// transport; the other transports reach the same handler through the shared
// MCP tool registry. The in-root behaviour (paths inside the root indexed,
// paths that resolve outside it refused or skipped) is covered by the unit
// tests in pkg/api/mcp/rag_ingest_root_test.go.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// TestRAGIndexToolsRequireIngestRoot checks that, with no ingest root
// configured, both RAG index tools refuse the call and name rag.ingest_root.
func TestRAGIndexToolsRequireIngestRoot(t *testing.T) {
	calls := []struct {
		tool string
		args string
	}{
		{
			tool: "quicbaas_rag_index_file",
			args: `{"file_path":"/ingest-root-check/a.go","namespace":"ingest-root-check"}`,
		},
		{
			tool: "quicbaas_rag_index_project",
			args: `{"project_path":"/ingest-root-check","namespace":"ingest-root-check"}`,
		},
	}

	cli.RunForTransports(t, "RAGIndexToolsRequireIngestRoot",
		[]cli.Transport{cli.TransportGRPC, cli.TransportREST, cli.TransportQUIC, cli.TransportUnix},
		func(t *testing.T, runner *cli.TestRunner) {
			for _, c := range calls {
				t.Run(c.tool, func(t *testing.T) {
					stdout, stderr, _ := runner.Run(cli.CommandDef{
						Name:    "mcp call " + c.tool + " without ingest root",
						Args:    []string{"mcp", "call", c.tool, "--args", c.args},
						Timeout: 30 * time.Second,
					})
					assert.Contains(t, stdout+stderr, "rag.ingest_root",
						"%s must be refused naming rag.ingest_root", c.tool)
				})
			}
		})
}
