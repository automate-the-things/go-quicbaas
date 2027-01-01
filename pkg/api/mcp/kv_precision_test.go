//go:build mcp

package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestEntityKVTools_IDAbove2To53RoundTrips proves the entity put and get
// tools keep an ID above 2^53 exact both ways: the decimal-string id the SDK
// sends (the MCP layer decodes a JSON number argument through float64) is
// stored under that exact ID, and the tool text the module adapter
// json.Marshals answers it with the exact integer token.
func TestEntityKVTools_IDAbove2To53RoundTrips(t *testing.T) {
	const idToken = "9007199254740993" // 2^53+1
	registry, _ := newKVStoreRegistry(t)
	ctx := context.Background()
	for _, call := range []struct {
		tool string
		args map[string]interface{}
	}{
		{"quicbaas_kv_put", map[string]interface{}{
			"entityType": "users", "id": idToken, "data": base64.StdEncoding.EncodeToString([]byte("v")),
		}},
		{"quicbaas_kv_get", map[string]interface{}{"entityType": "users", "id": idToken}},
	} {
		result, err := registry.ExecuteTool(ctx, call.tool, call.args)
		require.NoError(t, err, call.tool)
		text, err := json.Marshal(result)
		require.NoError(t, err, call.tool)
		if !strings.Contains(string(text), `"id":`+idToken) {
			t.Errorf("%s answered %s, want id %s", call.tool, text, idToken)
		}
	}
}

// TestCostTool_CountAbove2To53IsExact proves a tool outside the entity set
// answers an integer above 2^53 with its exact token.
func TestCostTool_CountAbove2To53IsExact(t *testing.T) {
	const tokens = 9007199254740993 // 2^53+1
	ctx := tenantctx.WithTenant(context.Background(), "tenant-1")
	ledger := orchestration.NewInMemoryConsumptionLedger()
	require.NoError(t, ledger.Record(ctx, orchestration.ConsumptionEntry{
		EntryID: "e1", TenantID: "tenant-1",
		ProjectID: "p1", TaskID: "w1", JobID: "j1", SessionID: "s1",
		AccountID: "a1", Engine: "acp", Model: "claude-opus-5",
		Outcome:     orchestration.ConsumptionOutcomeSuccess,
		InputTokens: tokens,
		OccurredAt:  time.Now().UTC().Add(-time.Minute),
	}))
	registry := newFleetRegistry(t, &ledgerAgentService{
		mockAgentService: &mockAgentService{}, ledger: ledger,
		accounts: orchestration.NewInMemoryAccountStore(),
	})

	result, err := registry.executeAgentTool(ctx, "quicbaas_orchestrator_cost",
		map[string]interface{}{"tenant_id": "tenant-1"})
	require.NoError(t, err)
	text, err := json.Marshal(result)
	require.NoError(t, err)
	require.Contains(t, string(text), `"total_tokens":9007199254740993`)
}

// TestMarshalResult_NumbersAreExact pins the two halves of the result's
// number contract: every number is encoded with the value it had, and a
// number float64 carries exactly stays a float64 for in-process callers.
func TestMarshalResult_NumbersAreExact(t *testing.T) {
	result, err := marshalResult(map[string]interface{}{
		"small":    7,
		"ratio":    0.1,
		"limit":    int64(1) << 53,
		"negative": int64(-9007199254740993),
		"nested":   []interface{}{map[string]interface{}{"max": uint64(math.MaxUint64)}},
		"raw":      json.RawMessage(`{"n":9007199254740993,"f":1.0000000000000001}`),
	})
	require.NoError(t, err)
	fields, ok := result.(map[string]interface{})
	require.True(t, ok, "result type = %T", result)
	require.Equal(t, float64(7), fields["small"])
	require.Equal(t, 0.1, fields["ratio"])
	require.Equal(t, float64(1<<53), fields["limit"])

	text, err := json.Marshal(result)
	require.NoError(t, err)
	require.Equal(t, `{"limit":9007199254740992,"negative":-9007199254740993,`+
		`"nested":[{"max":18446744073709551615}],"ratio":0.1,`+
		`"raw":{"f":1.0000000000000001,"n":9007199254740993},"small":7}`, string(text))
}
