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

package grpc

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	serveriam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const auditTestTenant = "t1"

// recordingAuditServer is the server's own audit service, which also keeps
// each query and each event it is sent.
type recordingAuditServer struct {
	*grpcapi.AuditServer
	queries []*iampb.QueryAuditEventsRequest
	records []*iampb.RecordAuditEventRequest
}

func (s *recordingAuditServer) RecordAuditEvent(ctx context.Context, req *iampb.RecordAuditEventRequest) (*iampb.RecordAuditEventResponse, error) {
	s.records = append(s.records, req)
	return s.AuditServer.RecordAuditEvent(ctx, req)
}

func (s *recordingAuditServer) QueryAuditEvents(ctx context.Context, req *iampb.QueryAuditEventsRequest) (*iampb.QueryAuditEventsResponse, error) {
	s.queries = append(s.queries, req)
	return s.AuditServer.QueryAuditEvents(ctx, req)
}

// newAuditEventsClient returns the SDK audit client on a gRPC transport
// connected to the server's audit service, which holds the given events.
func newAuditEventsClient(t *testing.T, events ...*serveriam.AuditEvent) (iam.AuditClient, *recordingAuditServer) {
	t.Helper()
	store := grpcapi.NewMemoryAuditService()
	for _, e := range events {
		store.AddEvent(e)
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json"})
	require.NoError(t, err)
	audit := &recordingAuditServer{AuditServer: grpcapi.NewAuditServer(store, log)}

	inTenant := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(tenantctx.WithTenant(ctx, auditTestTenant), req)
	}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterAuditServiceServer(s, audit)
	}, grpc.UnaryInterceptor(inTenant))
	tr := &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}
	return iam.NewAuditClient(tr), audit
}

func storedAuditEvent(outcome serveriam.AuditOutcome) *serveriam.AuditEvent {
	return &serveriam.AuditEvent{
		ID:        "evt-1",
		TenantID:  auditTestTenant,
		Timestamp: time.Date(2026, 3, 4, 5, 6, 7, 89000000, time.UTC),
		EventType: serveriam.AuditEventRoleManagement,
		Category:  serveriam.AuditCategoryAdministration,
		Actor:     &serveriam.AuditActor{UserID: "user-1"},
		Resource:  &serveriam.AuditResource{Type: "role", ID: "role-1"},
		Action:    "role.assign",
		Outcome:   outcome,
		Details:   map[string]interface{}{"reason": "r"},
		IPAddress: "192.0.2.1",
		UserAgent: "agent",
	}
}

func TestAuditEventReturnedAsStored(t *testing.T) {
	tests := []struct {
		stored serveriam.AuditOutcome
		want   iam.AuditOutcome
	}{
		{serveriam.AuditOutcomeDenied, iam.AuditOutcomeDenied},
		{serveriam.AuditOutcomeFailure, iam.AuditOutcomeFailure},
		{serveriam.AuditOutcomeSuccess, iam.AuditOutcomeSuccess},
		{serveriam.AuditOutcomePending, iam.AuditOutcomePending},
		{"not-an-outcome", iam.AuditOutcomeUnknown},
		{"", iam.AuditOutcomeUnknown},
	}
	for _, tt := range tests {
		t.Run(string(tt.stored), func(t *testing.T) {
			stored := storedAuditEvent(tt.stored)
			client, _ := newAuditEventsClient(t, stored)
			want := iam.AuditEvent{
				ID:        "evt-1",
				TenantID:  auditTestTenant,
				Timestamp: stored.Timestamp,
				EventType: iam.AuditEventTypeRoleManagement,
				Action:    "role.assign",
				Outcome:   tt.want,
				Actor:     &iam.AuditActor{ID: "user-1", Type: "user", IPAddress: "192.0.2.1", UserAgent: "agent"},
				Resource:  &iam.AuditResource{ID: "role-1"},
				Details:   map[string]interface{}{"reason": "r"},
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

// An event with no actor and no resource is not given empty ones.
func TestAuditEventWithoutActorOrResource(t *testing.T) {
	stored := storedAuditEvent(serveriam.AuditOutcomeSuccess)
	stored.Actor, stored.Resource, stored.IPAddress, stored.UserAgent = nil, nil, "", ""
	client, _ := newAuditEventsClient(t, stored)

	got, err := client.Get(context.Background(), auditTestTenant, "evt-1")
	require.NoError(t, err)
	assert.Nil(t, got.Actor)
	assert.Nil(t, got.Resource)
	assert.Nil(t, got.Target)
}

// Every event type the server records keeps its own name in the SDK.
func TestAuditEventKeepsServerEventType(t *testing.T) {
	for _, eventType := range []serveriam.AuditEventType{
		serveriam.AuditEventAuthentication,
		serveriam.AuditEventAuthorization,
		serveriam.AuditEventUserManagement,
		serveriam.AuditEventRoleManagement,
		serveriam.AuditEventPolicyChange,
		serveriam.AuditEventMFAEvent,
		serveriam.AuditEventSessionEvent,
		serveriam.AuditEventTenantEvent,
		serveriam.AuditEventAppEvent,
	} {
		t.Run(string(eventType), func(t *testing.T) {
			stored := storedAuditEvent(serveriam.AuditOutcomeSuccess)
			stored.EventType = eventType
			client, _ := newAuditEventsClient(t, stored)

			got, err := client.Get(context.Background(), auditTestTenant, "evt-1")
			require.NoError(t, err)
			assert.Equal(t, string(eventType), got.EventType.String())
		})
	}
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

func TestAuditQueryFilters(t *testing.T) {
	start := time.Date(2026, 3, 4, 5, 6, 7, 89000000, time.FixedZone("plus2", 2*60*60))
	tests := []struct {
		field  string
		filter iam.AuditFilter
		want   *iampb.QueryAuditEventsRequest
	}{
		{"tenant_id", iam.AuditFilter{TenantID: auditTestTenant}, &iampb.QueryAuditEventsRequest{TenantId: auditTestTenant}},
		{"actor_id", iam.AuditFilter{ActorID: "a&b=c"}, &iampb.QueryAuditEventsRequest{ActorId: "a&b=c"}},
		{"resource_id", iam.AuditFilter{ResourceID: "r1"}, &iampb.QueryAuditEventsRequest{ResourceId: "r1"}},
		{"event_type", iam.AuditFilter{EventType: iam.AuditEventTypeSession}, &iampb.QueryAuditEventsRequest{EventTypes: []string{"session"}}},
		{"event_types", iam.AuditFilter{EventTypes: []iam.AuditEventType{iam.AuditEventTypeAuthentication, iam.AuditEventTypeMFA}},
			&iampb.QueryAuditEventsRequest{EventTypes: []string{"authentication", "mfa"}}},
		{"categories", iam.AuditFilter{Categories: []string{"security"}}, &iampb.QueryAuditEventsRequest{Categories: []string{"security"}}},
		{"outcome", iam.AuditFilter{Outcome: ptr(iam.AuditOutcomeSuccess)}, &iampb.QueryAuditEventsRequest{Outcomes: []string{"success"}}},
		{"outcome", iam.AuditFilter{Outcome: ptr(iam.AuditOutcomeDenied)}, &iampb.QueryAuditEventsRequest{Outcomes: []string{"denied"}}},
		{"start_time", iam.AuditFilter{StartTime: start}, &iampb.QueryAuditEventsRequest{StartTime: timestamppb.New(start)}},
		{"end_time", iam.AuditFilter{EndTime: start}, &iampb.QueryAuditEventsRequest{EndTime: timestamppb.New(start)}},
		{"limit", iam.AuditFilter{Limit: 7}, &iampb.QueryAuditEventsRequest{Limit: 7}},
		{"offset", iam.AuditFilter{Offset: 9}, &iampb.QueryAuditEventsRequest{Offset: 9}},
		{"include_details", iam.AuditFilter{IncludeDetails: true}, &iampb.QueryAuditEventsRequest{}},
		{"action", iam.AuditFilter{Action: "tenant"}, &iampb.QueryAuditEventsRequest{EventTypes: []string{"tenant"}}},
		{"action", iam.AuditFilter{Action: "role.assign"}, &iampb.QueryAuditEventsRequest{}},
	}
	tested := map[string]bool{}
	for _, tt := range tests {
		tested[tt.field] = true
		t.Run(tt.field, func(t *testing.T) {
			client, audit := newAuditEventsClient(t)
			_, err := client.Query(context.Background(), &tt.filter)
			require.NoError(t, err)
			require.Len(t, audit.queries, 1)
			if tt.want.Limit == 0 {
				tt.want.Limit = 100
			}
			assert.True(t, proto.Equal(tt.want, audit.queries[0]), "sent %v, want %v", audit.queries[0], tt.want)
		})
	}
	for field, filter := range refusedAuditFilters {
		tested[field] = true
		t.Run(field, func(t *testing.T) {
			client, audit := newAuditEventsClient(t)
			_, err := client.Query(context.Background(), &filter)
			var refused *iam.AuditFilterUnsupportedError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, field, refused.Field)
			assert.Empty(t, audit.queries)
		})
	}
	requireEveryAuditFilterTested(t, tested)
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
			sent, err := convertSDKAuditEventToProto(&iam.AuditEvent{EventType: eventType})
			require.NoError(t, err)
			assert.Equal(t, eventType.String(), sent.EventType)
			assert.Equal(t, string(want), sent.Category)
		})
	}
}

// A query for the category of a recorded event finds the event.
func TestRecordedAuditEventFoundByCategory(t *testing.T) {
	client, audit := newAuditEventsClient(t)
	id, err := client.Record(context.Background(), &iam.AuditEvent{
		TenantID: auditTestTenant, EventType: iam.AuditEventTypeRoleManagement, Action: "role.assign",
	})
	require.NoError(t, err)

	found, err := client.Query(context.Background(), &iam.AuditFilter{
		TenantID: auditTestTenant, Categories: []string{"administration"},
	})
	require.NoError(t, err)
	require.Len(t, audit.records, 1)
	require.Len(t, audit.queries, 1)
	assert.Equal(t, audit.queries[0].Categories, []string{audit.records[0].Event.Category})
	require.Len(t, found.Events, 1)
	assert.Equal(t, id, found.Events[0].ID)
}

// An offset that does not fit the 32 bits of the message is refused, not cut
// to its low bits, which are zero for both of these.
func TestAuditQueryRefusesOffsetOver32Bits(t *testing.T) {
	for _, offset := range []int{4294967296, -4294967296} {
		t.Run(strconv.Itoa(offset), func(t *testing.T) {
			client, audit := newAuditEventsClient(t)
			_, err := client.Query(context.Background(), &iam.AuditFilter{TenantID: auditTestTenant, Offset: offset})
			require.Error(t, err)
			assert.Empty(t, audit.queries)
		})
	}
}
