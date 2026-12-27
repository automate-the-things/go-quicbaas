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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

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
// each query it is sent.
type recordingAuditServer struct {
	*grpcapi.AuditServer
	queries []*iampb.QueryAuditEventsRequest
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
