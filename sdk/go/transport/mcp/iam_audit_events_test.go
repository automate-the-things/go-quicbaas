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

package mcp_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	serveriam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

const (
	auditTestTenant = "t1"
	auditQueryTool  = "quicbaas_iam_audit_query"
	auditGetTool    = "quicbaas_iam_audit_get"
)

// auditToolFunc runs one audit tool, as the server's tool registry does.
type auditToolFunc func(ctx context.Context, name string, args map[string]interface{}) (interface{}, error)

// auditOverMCP returns the SDK audit client on an MCP transport connected
// to a server whose audit tools are run by call.
func auditOverMCP(t *testing.T, call auditToolFunc) iam.AuditClient {
	t.Helper()
	srv := mcpserver.NewMCPServer("TestServer", "1.0.0")
	for _, tool := range []string{auditQueryTool, auditGetTool} {
		srv.AddTool(mcpgo.NewTool(tool),
			func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				result, err := call(ctx, req.Params.Name, req.GetArguments())
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				raw, err := json.Marshal(result)
				if err != nil {
					return mcpgo.NewToolResultError(err.Error()), nil
				}
				return mcpgo.NewToolResultText(string(raw)), nil
			})
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	t.Cleanup(httpSrv.Close)

	tr, err := mcp.New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return iam.NewAuditClient(tr)
}

func storedAuditEvent(outcome serveriam.AuditOutcome) *serveriam.AuditEvent {
	return &serveriam.AuditEvent{
		ID:        "evt-1",
		TenantID:  auditTestTenant,
		Timestamp: time.Date(2026, 3, 4, 5, 6, 7, 89000000, time.UTC),
		EventType: serveriam.AuditEventRoleManagement,
		Category:  serveriam.AuditCategoryAdministration,
		Actor: &serveriam.AuditActor{
			UserID: "user-1", Username: "name", Email: "name@example.com",
			SessionID: "session-1", Roles: []string{"admin"},
		},
		Resource:      &serveriam.AuditResource{Type: "role", ID: "role-1", Name: "Role"},
		Action:        "role.assign",
		Outcome:       outcome,
		Details:       map[string]interface{}{"reason": "r"},
		IPAddress:     "192.0.2.1",
		UserAgent:     "agent",
		CorrelationID: "corr-1",
	}
}

// auditReplies answers both audit tools with the server's own event type.
func auditReplies(events ...*serveriam.AuditEvent) auditToolFunc {
	return func(_ context.Context, name string, _ map[string]interface{}) (interface{}, error) {
		if name == auditGetTool {
			return events[0], nil
		}
		return map[string]interface{}{"events": events, "total": len(events), "timestamp": time.Now()}, nil
	}
}

func checkAuditEventReturnedAsStored(t *testing.T, tools func(t *testing.T, events ...*serveriam.AuditEvent) auditToolFunc) {
	t.Helper()
	tests := []struct {
		stored serveriam.AuditOutcome
		want   iam.AuditOutcome
	}{
		{serveriam.AuditOutcomeDenied, iam.AuditOutcomeDenied},
		{serveriam.AuditOutcomeFailure, iam.AuditOutcomeFailure},
		{serveriam.AuditOutcomeSuccess, iam.AuditOutcomeSuccess},
		{serveriam.AuditOutcomePending, iam.AuditOutcomePending},
	}
	for _, tt := range tests {
		t.Run(string(tt.stored), func(t *testing.T) {
			stored := storedAuditEvent(tt.stored)
			client := auditOverMCP(t, tools(t, stored))
			want := iam.AuditEvent{
				ID:        "evt-1",
				TenantID:  auditTestTenant,
				Timestamp: stored.Timestamp,
				EventType: iam.AuditEventTypeRoleManagement,
				Action:    "role.assign",
				Outcome:   tt.want,
				Actor: &iam.AuditActor{
					ID: "user-1", Type: "user", Name: "name", Email: "name@example.com",
					Roles: []string{"admin"}, IPAddress: "192.0.2.1", UserAgent: "agent",
				},
				Resource:      &iam.AuditResource{ID: "role-1", Type: "role", Name: "Role"},
				SessionID:     "session-1",
				CorrelationID: "corr-1",
				Details:       map[string]interface{}{"reason": "r"},
			}

			list, err := client.Query(context.Background(), &iam.AuditFilter{TenantID: auditTestTenant})
			require.NoError(t, err)
			assert.Equal(t, int64(1), list.TotalCount)
			assert.Equal(t, []iam.AuditEvent{want}, list.Events)

			got, err := client.Get(context.Background(), auditTestTenant, "evt-1")
			require.NoError(t, err)
			assert.Equal(t, &want, got)
		})
	}
}

func TestAuditEventReturnedAsStored(t *testing.T) {
	checkAuditEventReturnedAsStored(t, func(_ *testing.T, events ...*serveriam.AuditEvent) auditToolFunc {
		return auditReplies(events...)
	})
}

// An event with no actor and no resource is not given empty ones.
func TestAuditEventWithoutActorOrResource(t *testing.T) {
	stored := storedAuditEvent(serveriam.AuditOutcomeSuccess)
	stored.Actor, stored.Resource, stored.IPAddress, stored.UserAgent = nil, nil, "", ""

	got, err := auditOverMCP(t, auditReplies(stored)).Get(context.Background(), auditTestTenant, "evt-1")
	require.NoError(t, err)
	assert.Nil(t, got.Actor)
	assert.Nil(t, got.Resource)
}
