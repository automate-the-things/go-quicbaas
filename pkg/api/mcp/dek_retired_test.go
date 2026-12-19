//go:build mcp

package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// retiredDEKTools are the path-addressed DEK tools retired with the
// /api/v1/kms/deks routes (docs/plans/1653.md slice 7, R4).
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

// TestToolRegistry_NoPathAddressedDEKTools checks that the registry built by
// NewToolRegistry lists no quicbaas_dek_* tool and that a call of each
// retired tool fails as an unknown tool: a tool still dispatched by
// ExecuteTool would answer, even with its listing or authorization row gone.
func TestToolRegistry_NoPathAddressedDEKTools(t *testing.T) {
	registry := newExtendedRegistry(t)

	tools := registry.ListTools()
	require.NotEmpty(t, tools, "the registry lists no tools at all")
	listed := make(map[string]bool, len(tools))
	for _, tool := range tools {
		listed[tool.Name] = true
		assert.False(t, strings.HasPrefix(tool.Name, "quicbaas_dek_"),
			"retired DEK tool %s is still registered", tool.Name)
	}
	// The KMS key tools registered beside the DEK tools stay, so an empty
	// or unrelated registry cannot pass this test.
	require.True(t, listed["quicbaas_kms_unwrap_key"], "the KMS key tools are missing from the registry")

	for _, name := range retiredDEKTools {
		t.Run(name, func(t *testing.T) {
			result, err := registry.ExecuteTool(context.Background(), name, map[string]interface{}{
				"path": "retired/dek",
			})
			require.Error(t, err, "retired DEK tool %s still answers: %+v", name, result)
			assert.Nil(t, result)
			assert.Contains(t, err.Error(), "unknown tool: "+name)
		})
	}
}
