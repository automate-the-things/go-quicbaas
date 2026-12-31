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

package iam

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The embedded transport replies with flat keys and a time value. They are
// still read, and an event type is not replaced by the category beside it.
func TestParseAuditEventFlatKeys(t *testing.T) {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	got := parseAuditEventFromMap(map[string]interface{}{
		"id": "evt-1", "tenant_id": "t1", "timestamp": at,
		"event_type": "role_management", "category": "administration",
		"actor_id": "svc-1", "actor_type": "service", "resource_id": "role-1",
		"action": "role.assign", "outcome": "denied",
		"ip_address": "192.0.2.1", "user_agent": "agent",
	})
	assert.Equal(t, AuditEvent{
		ID: "evt-1", TenantID: "t1", Timestamp: at,
		EventType: AuditEventTypeRoleManagement,
		Action:    "role.assign",
		Outcome:   AuditOutcomeDenied,
		Actor:     &AuditActor{ID: "svc-1", Type: "service", IPAddress: "192.0.2.1", UserAgent: "agent"},
		Resource:  &AuditResource{ID: "role-1"},
	}, got)
}

// The actor of a reply keeps what the server recorded about it.
func TestParseAuditEventActor(t *testing.T) {
	tests := []struct {
		name  string
		actor map[string]interface{}
		want  AuditActor
	}{
		{"user", map[string]interface{}{"user_id": "u1", "username": "name", "email": "a@example.com", "roles": []interface{}{"r1", "r2"}},
			AuditActor{ID: "u1", Type: "user", Name: "name", Email: "a@example.com", Roles: []string{"r1", "r2"}}},
		{"service", map[string]interface{}{"client_id": "c1"}, AuditActor{ID: "c1", Type: "service"}},
		{"user of a client", map[string]interface{}{"user_id": "u1", "client_id": "c1"}, AuditActor{ID: "u1", Type: "service"}},
		{"impersonated", map[string]interface{}{"user_id": "u1", "impersonating_user_id": "a1", "impersonating_username": "admin"},
			AuditActor{ID: "u1", Type: "user", Impersonator: &AuditActor{ID: "a1", Type: "user", Name: "admin"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseAuditEventFromMap(map[string]interface{}{"actor": tt.actor})
			require.NotNil(t, got.Actor)
			assert.Equal(t, tt.want, *got.Actor)
		})
	}
}

func TestParseAuditQueryTotal(t *testing.T) {
	for _, total := range []interface{}{float64(7), int64(7), int32(7), 7} {
		got, err := parseAuditQueryResponse(map[string]interface{}{"events": []interface{}{}, "total": total})
		require.NoError(t, err)
		assert.Equal(t, int64(7), got.TotalCount, "%T", total)
	}
}
