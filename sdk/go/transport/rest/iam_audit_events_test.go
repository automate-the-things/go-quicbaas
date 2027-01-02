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
	"net/url"
	"reflect"
	"strings"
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

// refusedAuditFilters are the filters the audit service reads on no
// transport.
var refusedAuditFilters = map[string]iam.AuditFilter{
	"actor_type":     {ActorType: "user"},
	"target_id":      {TargetID: "x"},
	"target_type":    {TargetType: "user"},
	"actions":        {Actions: []string{"role.assign"}},
	"severity":       {Severity: ptr(iam.AuditSeverityInfo)},
	"ip_address":     {IPAddress: "192.0.2.1"},
	"ip_addresses":   {IPAddresses: []string{"192.0.2.1"}},
	"session_id":     {SessionID: "s1"},
	"correlation_id": {CorrelationID: "c1"},
	"resource_type":  {ResourceType: "role"},
	"order_by":       {OrderBy: "timestamp"},
	"order_desc":     {OrderDesc: true},
}

func ptr[T any](v T) *T { return &v }

// requireEveryAuditFilterTested fails for a field of iam.AuditFilter that no
// case names, so a new filter cannot be dropped without a test saying so.
func requireEveryAuditFilterTested(t *testing.T, tested map[string]bool) {
	t.Helper()
	typ := reflect.TypeOf(iam.AuditFilter{})
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		assert.True(t, tested[name], "no case covers the filter %s", name)
	}
}

// auditRequests records the requests of a server that holds no events.
func auditRequests(t *testing.T) (iam.AuditClient, *[]*url.URL) {
	t.Helper()
	var requests []*url.URL
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL)
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"events":[],"total":0}`)); err != nil {
			t.Errorf("write reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return iam.NewAuditClient(newTestTransport(t, srv)), &requests
}

func TestAuditQueryFilters(t *testing.T) {
	start := time.Date(2026, 3, 4, 5, 6, 7, 89000000, time.FixedZone("plus2", 2*60*60))
	tests := []struct {
		field  string
		filter iam.AuditFilter
		want   url.Values
	}{
		{"tenant_id", iam.AuditFilter{TenantID: "t 1&x=y"}, url.Values{"tenant_id": {"t 1&x=y"}}},
		{"actor_id", iam.AuditFilter{ActorID: "a+b&outcome=success#z"}, url.Values{"actor_id": {"a+b&outcome=success#z"}}},
		{"resource_id", iam.AuditFilter{ResourceID: "r%1"}, url.Values{"resource_id": {"r%1"}}},
		{"event_type", iam.AuditFilter{EventType: iam.AuditEventTypeSession}, url.Values{"event_type": {"session"}}},
		{"event_types", iam.AuditFilter{EventTypes: []iam.AuditEventType{iam.AuditEventTypeAuthentication}}, url.Values{"event_type": {"authentication"}}},
		{"categories", iam.AuditFilter{Categories: []string{"security"}}, url.Values{"category": {"security"}}},
		{"outcome", iam.AuditFilter{Outcome: ptr(iam.AuditOutcomeSuccess)}, url.Values{"outcome": {"success"}}},
		{"outcome", iam.AuditFilter{Outcome: ptr(iam.AuditOutcomeDenied)}, url.Values{"outcome": {"denied"}}},
		{"start_time", iam.AuditFilter{StartTime: start}, url.Values{"start_time": {"2026-03-04T03:06:07.089Z"}}},
		{"end_time", iam.AuditFilter{EndTime: start}, url.Values{"end_time": {"2026-03-04T03:06:07.089Z"}}},
		{"limit", iam.AuditFilter{Limit: 7}, url.Values{"limit": {"7"}}},
		{"offset", iam.AuditFilter{Offset: 9}, url.Values{"offset": {"9"}}},
		{"include_details", iam.AuditFilter{IncludeDetails: true}, url.Values{}},
		{"action", iam.AuditFilter{Action: "tenant"}, url.Values{"event_type": {"tenant"}}},
		{"action", iam.AuditFilter{Action: "role.assign"}, url.Values{}},
	}
	tested := map[string]bool{}
	for _, tt := range tests {
		tested[tt.field] = true
		t.Run(tt.field, func(t *testing.T) {
			client, requests := auditRequests(t)
			_, err := client.Query(context.Background(), &tt.filter)
			require.NoError(t, err)
			require.Len(t, *requests, 1)
			if !tt.want.Has("limit") {
				tt.want.Set("limit", "100")
			}
			assert.Equal(t, tt.want, (*requests)[0].Query())
		})
	}
	refuse := func(t *testing.T, field string, filter iam.AuditFilter) {
		client, requests := auditRequests(t)
		_, err := client.Query(context.Background(), &filter)
		var refused *iam.AuditFilterUnsupportedError
		require.ErrorAs(t, err, &refused)
		assert.Equal(t, field, refused.Field)
		assert.Empty(t, *requests)
	}
	for field, filter := range refusedAuditFilters {
		tested[field] = true
		t.Run(field, func(t *testing.T) { refuse(t, field, filter) })
	}
	// The server reads one event type.
	t.Run("two event types", func(t *testing.T) {
		refuse(t, "event_types", iam.AuditFilter{EventTypes: []iam.AuditEventType{iam.AuditEventTypeMFA, iam.AuditEventTypeSession}})
	})
	requireEveryAuditFilterTested(t, tested)
}

func TestAuditGetEscapesItsValues(t *testing.T) {
	client, requests := auditRequests(t)
	_, err := client.Get(context.Background(), "t 1&x=y", "evt 1?tenant_id=t2#z")
	require.NoError(t, err)
	require.Len(t, *requests, 1)
	assert.Equal(t, "/api/v1/iam/audit/evt 1?tenant_id=t2#z", (*requests)[0].Path)
	assert.Equal(t, url.Values{"tenant_id": {"t 1&x=y"}}, (*requests)[0].Query())
}

// auditCategories is the category of each event type the SDK can record.
var auditCategories = map[iam.AuditEventType]serveriam.AuditCategory{
	iam.AuditEventTypeAuthentication:   serveriam.AuditCategoryAuthentication,
	iam.AuditEventTypeMFA:              serveriam.AuditCategoryAuthentication,
	iam.AuditEventTypeSession:          serveriam.AuditCategoryAuthentication,
	iam.AuditEventTypeAuthorization:    serveriam.AuditCategoryAuthorization,
	iam.AuditEventTypePolicyChange:     serveriam.AuditCategoryAuthorization,
	iam.AuditEventTypeUserManagement:   serveriam.AuditCategoryAdministration,
	iam.AuditEventTypeRoleManagement:   serveriam.AuditCategoryAdministration,
	iam.AuditEventTypeTenant:           serveriam.AuditCategoryAdministration,
	iam.AuditEventTypeApplication:      serveriam.AuditCategoryAdministration,
	iam.AuditEventTypeKeyUse:           serveriam.AuditCategorySecurity,
	iam.AuditEventTypePolicyManagement: serveriam.AuditCategorySecurity,
	iam.AuditEventTypeDataAccess:       serveriam.AuditCategorySecurity,
	iam.AuditEventTypeConfiguration:    serveriam.AuditCategorySecurity,
	iam.AuditEventTypeSystem:           serveriam.AuditCategorySecurity,
	iam.AuditEventTypeGDPR:             serveriam.AuditCategorySecurity,
	iam.AuditEventTypeAdmin:            serveriam.AuditCategorySecurity,
}

func TestRecordedAuditEventCategory(t *testing.T) {
	for eventType := iam.AuditEventType(0); eventType.String() != "unknown"; eventType++ {
		t.Run(eventType.String(), func(t *testing.T) {
			want, ok := auditCategories[eventType]
			require.True(t, ok, "no case covers the event type")
			sent := sdkAuditEventToServerWire(&iam.AuditEvent{EventType: eventType})
			assert.Equal(t, eventType.String(), sent["event_type"])
			assert.Equal(t, string(want), sent["category"])
		})
	}
}

// A recorded event is sent with the category that a query for it sends.
func TestRecordedAuditEventMatchesCategoryQuery(t *testing.T) {
	var recorded struct {
		Event serveriam.AuditEvent `json:"event"`
	}
	var queried string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := `{"events":[],"total":0}`
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&recorded); err != nil {
				t.Errorf("decode the recorded event: %v", err)
			}
			reply = `{"event_id":"evt-1"}`
		} else {
			queried = r.URL.Query().Get("category")
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(reply)); err != nil {
			t.Errorf("write reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	client := iam.NewAuditClient(newTestTransport(t, srv))

	_, err := client.Record(context.Background(), &iam.AuditEvent{
		TenantID: auditTestTenant, EventType: iam.AuditEventTypeRoleManagement, Action: "role.assign",
	})
	require.NoError(t, err)
	_, err = client.Query(context.Background(), &iam.AuditFilter{
		TenantID: auditTestTenant, Categories: []string{"administration"},
	})
	require.NoError(t, err)
	assert.Equal(t, "administration", queried)
	assert.Equal(t, queried, string(recorded.Event.Category))
}
