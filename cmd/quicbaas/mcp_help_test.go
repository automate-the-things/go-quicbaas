//go:build mcp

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

package main

import (
	"os"
	"regexp"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// mcpToolNamePattern matches a tool name of either family in prose.
var mcpToolNamePattern = regexp.MustCompile(`\b(?:quicbaas|qrdb)_[a-z0-9_]+\b`)

// TestMCPHelp_NamesOnlyRegisteredTools requires every tool the mcp commands'
// help and their documentation page name to exist on the server, so a copied
// example works.
func TestMCPHelp_NamesOnlyRegisteredTools(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "console", Output: "stdout"})
	require.NoError(t, err)
	registered := make(map[string]bool)
	for _, tool := range mcpapi.NewToolRegistry(&testutil.MockQuicBaaS{}, log).ListTools() {
		registered[tool.Name] = true
	}
	require.NotEmpty(t, registered)

	texts := make(map[string]string)
	var collect func(cmd *cobra.Command)
	collect = func(cmd *cobra.Command) {
		texts[cmd.CommandPath()] = cmd.Short + "\n" + cmd.Long + "\n" + cmd.Example
		for _, sub := range cmd.Commands() {
			collect(sub)
		}
	}
	collect(newMCPCommand())

	page, err := os.ReadFile("../../docs/mcp-server/cli.md")
	require.NoError(t, err)
	texts["docs/mcp-server/cli.md"] = string(page)

	named := 0
	for where, text := range texts {
		for _, name := range mcpToolNamePattern.FindAllString(text, -1) {
			named++
			assert.Truef(t, registered[name], "%s names %q, which the server does not register", where, name)
		}
	}
	assert.NotZero(t, named, "the help names no tool: the pattern no longer matches")
}
