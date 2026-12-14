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

package mcp

import (
	"context"
	"fmt"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func TestQRDBAuditClient_QueryAudit_SendsGoQRDBArgsAndDecodesPage(t *testing.T) {
	var got map[string]any
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("qrdb_audit_query"), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		got = req.GetArguments()
		return mcpgo.NewToolResultText(`{"events":[{"actor":"alice","tenant_id":"t1","client_ip":"10.0.0.1","request_id":"r1","prev_hash":"h0","attributes":{"k":"v"}}],"next":"c2","total":1}`), nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)

	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	page, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{Actor: "alice", TenantID: "t1", Limit: 5})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"actor": "alice", "tenant_id": "t1", "limit": "5"}, got)
	assert.Equal(t, &qrdbtransport.AuditPage{
		Events: []qrdbtransport.AuditEvent{{
			Actor:      "alice",
			TenantID:   "t1",
			ClientIP:   "10.0.0.1",
			RequestID:  "r1",
			PrevHash:   "h0",
			Attributes: map[string]any{"k": "v"},
		}},
		Next:  "c2",
		Total: 1,
	}, page)
}

// TestQRDBAuditClient_QueryAudit_BoundsKeepFractionalSeconds: From and To
// reach go-qrdb with their fractional seconds, so a sub-second range is
// neither widened nor narrowed.
func TestQRDBAuditClient_QueryAudit_BoundsKeepFractionalSeconds(t *testing.T) {
	cases := []struct {
		name             string
		from, to         time.Time
		wantFrom, wantTo string
	}{
		{
			name:     "fractional",
			from:     time.Date(2026, 1, 2, 11, 59, 59, 100_000_000, time.UTC),
			to:       time.Date(2026, 1, 2, 13, 0, 0, 900_000_000, time.FixedZone("UTC+1", 3600)),
			wantFrom: "2026-01-02T11:59:59.1Z",
			wantTo:   "2026-01-02T12:00:00.9Z",
		},
		{
			name:     "whole second unchanged",
			from:     time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
			wantFrom: "2026-01-02T12:00:00Z",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
			srv.AddTool(mcpgo.NewTool("qrdb_audit_query"), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				got = req.GetArguments()
				return mcpgo.NewToolResultText(`{"events":[],"total":0}`), nil
			})
			httpSrv := servertest.NewTestStreamableHTTPServer(srv)
			t.Cleanup(httpSrv.Close)

			tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
			require.NoError(t, err)
			t.Cleanup(func() { _ = tr.Close() })

			_, err = tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{From: tc.from, To: tc.to})
			require.NoError(t, err)

			assert.Equal(t, tc.wantFrom, got["from"], "from")
			if tc.wantTo == "" {
				assert.NotContains(t, got, "to")
			} else {
				assert.Equal(t, tc.wantTo, got["to"], "to")
			}
			for _, b := range []struct {
				key  string
				want time.Time
			}{{"from", tc.from}, {"to", tc.to}} {
				s, ok := got[b.key].(string)
				if !ok {
					continue
				}
				ts, err := time.Parse(time.RFC3339, s)
				if assert.NoError(t, err, "%s: server parse of %q", b.key, s) {
					assert.True(t, ts.Equal(b.want), "%s: server reads %s, want %s", b.key, ts.Format(time.RFC3339Nano), b.want.UTC().Format(time.RFC3339Nano))
				}
			}
		})
	}
}

func TestQRDBAuditClient_EmitAudit_NotImplemented(t *testing.T) {
	tr, err := New(&transport.Config{Address: "http://127.0.0.1:1", Timeout: time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })

	err = tr.QRDBAudit().EmitAudit(context.Background(), qrdbtransport.AuditEvent{Actor: "a"})
	var ni *qrdbtransport.NotImplementedError
	assert.ErrorAs(t, err, &ni)
}

// qrdbAuditQueryServer serves qrdb_audit_query with a fixed text result.
func qrdbAuditQueryServer(t *testing.T, text string) *Transport {
	t.Helper()
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	srv.AddTool(mcpgo.NewTool("qrdb_audit_query"), func(_ context.Context, _ mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		return mcpgo.NewToolResultText(text), nil
	})
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

// TestQRDBAuditClient_QueryAudit_NullResultIsAnError: a null result is not
// an empty page; it must not read as "no audit events".
func TestQRDBAuditClient_QueryAudit_NullResultIsAnError(t *testing.T) {
	tr := qrdbAuditQueryServer(t, `null`)
	page, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{})
	require.Error(t, err, "a null result must be an error, got page %+v", page)
	assert.Nil(t, page)
}

func TestQRDBAuditClient_QueryAudit_EmptyEventsIsAnEmptyPage(t *testing.T) {
	tr := qrdbAuditQueryServer(t, `{"events":[]}`)
	page, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{})
	require.NoError(t, err)
	require.NotNil(t, page)
	assert.Empty(t, page.Events)
}

// TestQRDBAuditClient_QueryAudit_LargeIntegerAttributeIsExact: an integer
// above 2^53 survives the decode without float64 rounding.
func TestQRDBAuditClient_QueryAudit_LargeIntegerAttributeIsExact(t *testing.T) {
	tr := qrdbAuditQueryServer(t, `{"events":[{"actor":"alice","attributes":{"seq":9007199254740993}}],"total":1}`)
	page, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{})
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	got := page.Events[0].Attributes["seq"]
	assert.Equal(t, "9007199254740993", fmt.Sprint(got), "attribute must round-trip exactly (got %T %v)", got, got)
}
