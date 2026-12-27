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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// retiredDEKTools are the eleven path-addressed DEK tools the server served
// before row #1653 retired them (R4, owner decision 2026-12-09).
var retiredDEKTools = []string{
	"quicbaas_dek_create",
	"quicbaas_dek_get",
	"quicbaas_dek_list",
	"quicbaas_dek_rotate",
	"quicbaas_dek_delete",
	"quicbaas_dek_status",
	"quicbaas_dek_set_default",
	"quicbaas_dek_set_safety",
	"quicbaas_dek_clear_safety",
	"quicbaas_dek_start_reencryption",
	"quicbaas_dek_get_reencryption_progress",
}

// TestDEKToolsRetired_NotRegistered proves neither the tool registry nor the
// MCP server lists a quicbaas_dek_* tool.
func TestDEKToolsRetired_NotRegistered(t *testing.T) {
	for _, name := range registeredToolNames(t) {
		assert.False(t, strings.HasPrefix(name, "quicbaas_dek_"),
			"retired path-addressed DEK tool %q is still registered", name)
	}
}

// TestDEKToolsRetired_CallIsUnknownTool proves a call of each former DEK tool
// reaches no handler: the registry answers unknown tool (before the
// retirement it reached the DEK handler, which failed for want of a KMS
// service instead).
func TestDEKToolsRetired_CallIsUnknownTool(t *testing.T) {
	log, err := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	require.NoError(t, err)
	registry := NewToolRegistry(&agentMockQuicBaaS{}, log)

	for _, name := range retiredDEKTools {
		t.Run(name, func(t *testing.T) {
			result, err := registry.ExecuteTool(context.Background(), name, map[string]interface{}{"path": "app/data"})
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), "unknown tool")
		})
	}
}

// TestDEKToolsRetired_NoAuthzRow proves no authorization row, exact or by
// prefix, is left for a former DEK tool, so no grant maps onto one.
func TestDEKToolsRetired_NoAuthzRow(t *testing.T) {
	for _, name := range retiredDEKTools {
		resource, action, ok := getToolQRDBPermission(name)
		assert.False(t, ok, "authorization row %s:%s left for retired tool %q", resource, action, name)
	}
}
