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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	serveriam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

const auditTestTenant = "t1"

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

// auditReplyServer answers an audit query and an audit get with the
// server's own event type, encoded as the server encodes it.
func auditReplyServer(t *testing.T, events ...*serveriam.AuditEvent) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply interface{} = map[string]interface{}{
			"events": events, "total": len(events), "limit": 100, "offset": 0,
		}
		if r.URL.Path != "/api/v1/iam/audit" {
			reply = events[0]
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("encode reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// auditServerFunc starts a server that holds the given events.
type auditServerFunc func(t *testing.T, events ...*serveriam.AuditEvent) *httptest.Server

func checkAuditEventReturnedAsStored(t *testing.T, serve auditServerFunc) {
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
			client := iam.NewAuditClient(newTestTransport(t, serve(t, stored)))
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
	checkAuditEventReturnedAsStored(t, auditReplyServer)
}

// An event with no actor and no resource is not given empty ones.
func TestAuditEventWithoutActorOrResource(t *testing.T) {
	stored := storedAuditEvent(serveriam.AuditOutcomeSuccess)
	stored.Actor, stored.Resource, stored.IPAddress, stored.UserAgent = nil, nil, "", ""
	client := iam.NewAuditClient(newTestTransport(t, auditReplyServer(t, stored)))

	got, err := client.Get(context.Background(), auditTestTenant, "evt-1")
	require.NoError(t, err)
	assert.Nil(t, got.Actor)
	assert.Nil(t, got.Resource)
}
