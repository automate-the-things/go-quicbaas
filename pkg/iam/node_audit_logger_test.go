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
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// newTestNodeAuditLogger builds a NodeAuditLogger over a real (in-memory)
// qrdbsdk audit ring, so these tests exercise the actual sink contract
// (Emit/Query/pagination), not a hand-rolled fake.
func newTestNodeAuditLogger() *NodeAuditLogger {
	return NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000))
}

func TestNodeAuditLogger_Log_StampsIDAndTimestamp(t *testing.T) {
	l := newTestNodeAuditLogger()
	event := &AuditEvent{
		TenantID:  "tenant-a",
		EventType: AuditEventAuthentication,
		Category:  AuditCategoryAuthentication,
		Action:    "login",
		Outcome:   AuditOutcomeSuccess,
		Actor:     &AuditActor{UserID: "alice"},
	}

	require.NoError(t, l.Log(context.Background(), event))
	assert.NotEmpty(t, event.ID)
	assert.False(t, event.Timestamp.IsZero())
}

func TestNodeAuditLogger_Log_NilEvent(t *testing.T) {
	l := newTestNodeAuditLogger()
	err := l.Log(context.Background(), nil)
	var nilErr *NilAuditEventError
	assert.ErrorAs(t, err, &nilErr)
}

func TestNodeAuditLogger_LogAsync_NilEventIsNoop(t *testing.T) {
	l := newTestNodeAuditLogger()
	// Must not panic.
	l.LogAsync(nil)
}

// failingAuditSink is a NodeAuditLogger whose Emit never reaches its
// durability boundary; every other method is the embedded ring buffer's.
type failingAuditSink struct {
	qrdbsdk.NodeAuditLogger
}

func (failingAuditSink) Emit(context.Context, qrdbsdk.NodeAuditEvent) error {
	return &qrdbsdk.NodeAuditWriteError{Backend: "test-chain", Err: errors.New("disk full")}
}

func newFailingNodeAuditLogger() *NodeAuditLogger {
	return NewNodeAuditLogger(failingAuditSink{qrdbsdk.NewAuditRingBuffer(10)})
}

// TestNodeAuditLogger_Log_SinkWriteErrorFailsClosed proves Log surfaces the
// sink's write error instead of reporting an unrecorded event as recorded.
func TestNodeAuditLogger_Log_SinkWriteErrorFailsClosed(t *testing.T) {
	l := newFailingNodeAuditLogger()
	err := l.Log(context.Background(), &AuditEvent{TenantID: "t1", Action: "user.create"})
	require.Error(t, err)
	var writeErr *qrdbsdk.NodeAuditWriteError
	require.ErrorAs(t, err, &writeErr)
	assert.Equal(t, "test-chain", writeErr.Backend)
}

// TestNodeAuditLogger_LogAsync_SinkWriteErrorIsLogged proves LogAsync, which
// cannot return the error, logs it rather than discarding it.
func TestNodeAuditLogger_LogAsync_SinkWriteErrorIsLogged(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	l := newFailingNodeAuditLogger()
	l.LogAsync(&AuditEvent{TenantID: "t1", Action: "user.create"})

	out := buf.String()
	assert.Contains(t, out, "audit event not recorded")
	assert.Contains(t, out, "disk full")
}

// TestNodeAuditLogger_RoundTrip proves an event emitted via LogAsync
// round-trips through Query with every field (including the fields bucketed
// into Attributes — P3 Option B) intact.
func TestNodeAuditLogger_RoundTrip(t *testing.T) {
	l := newTestNodeAuditLogger()
	event := &AuditEvent{
		TenantID:  "tenant-a",
		EventType: AuditEventUserManagement,
		Category:  AuditCategoryAdministration,
		Action:    "user.create",
		Outcome:   AuditOutcomeSuccess,
		Actor: &AuditActor{
			UserID:   "admin-1",
			Username: "admin",
			Email:    "admin@example.com",
			Roles:    []string{"admin", "operator"},
			Scopes:   []string{"users:create"},
		},
		Resource:      &AuditResource{Type: "user", ID: "u-42", Name: "bob"},
		IPAddress:     "10.0.0.5",
		UserAgent:     "test-agent/1.0",
		CorrelationID: "corr-123",
	}
	l.LogAsync(event)

	events, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "tenant-a"})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, events, 1)

	got := events[0]
	assert.Equal(t, "tenant-a", got.TenantID)
	assert.Equal(t, AuditEventUserManagement, got.EventType)
	assert.Equal(t, AuditCategoryAdministration, got.Category)
	assert.Equal(t, "user.create", got.Action)
	assert.Equal(t, AuditOutcomeSuccess, got.Outcome)
	require.NotNil(t, got.Actor)
	assert.Equal(t, "admin-1", got.Actor.UserID)
	assert.Equal(t, "admin", got.Actor.Username)
	assert.Equal(t, "admin@example.com", got.Actor.Email)
	assert.Equal(t, []string{"admin", "operator"}, got.Actor.Roles)
	assert.Equal(t, []string{"users:create"}, got.Actor.Scopes)
	require.NotNil(t, got.Resource)
	assert.Equal(t, "user", got.Resource.Type)
	assert.Equal(t, "u-42", got.Resource.ID)
	assert.Equal(t, "bob", got.Resource.Name)
	assert.Equal(t, "10.0.0.5", got.IPAddress)
	assert.Equal(t, "test-agent/1.0", got.UserAgent)
	assert.Equal(t, "corr-123", got.CorrelationID)
}

// TestNodeAuditLogger_Query_FiltersByEveryCriterion proves Query applies
// TenantID (server-side), plus EventTypes/Categories/Outcomes/ActorID/
// ResourceID (client-side post-filter, since the node chain's own Filter
// has no equivalent for these).
func TestNodeAuditLogger_Query_FiltersByEveryCriterion(t *testing.T) {
	l := newTestNodeAuditLogger()
	seed := func(tenant, actor, resType, resID string, evType AuditEventType, cat AuditCategory, outcome AuditOutcome) {
		l.LogAsync(&AuditEvent{
			TenantID:  tenant,
			EventType: evType,
			Category:  cat,
			Action:    "x",
			Outcome:   outcome,
			Actor:     &AuditActor{UserID: actor},
			Resource:  &AuditResource{Type: resType, ID: resID},
		})
	}
	seed("t1", "alice", "user", "u1", AuditEventAuthentication, AuditCategoryAuthentication, AuditOutcomeSuccess)
	seed("t1", "bob", "user", "u2", AuditEventUserManagement, AuditCategoryAdministration, AuditOutcomeFailure)
	seed("t2", "alice", "user", "u3", AuditEventAuthentication, AuditCategoryAuthentication, AuditOutcomeSuccess)

	cases := []struct {
		name   string
		filter *AuditFilter
		want   int
	}{
		{"tenant only", &AuditFilter{TenantID: "t1"}, 2},
		{"event type", &AuditFilter{TenantID: "t1", EventTypes: []AuditEventType{AuditEventUserManagement}}, 1},
		{"category", &AuditFilter{TenantID: "t1", Categories: []AuditCategory{AuditCategoryAdministration}}, 1},
		{"outcome", &AuditFilter{TenantID: "t1", Outcomes: []AuditOutcome{AuditOutcomeFailure}}, 1},
		{"actor", &AuditFilter{TenantID: "t1", ActorID: "alice"}, 1},
		{"resource", &AuditFilter{TenantID: "t1", ResourceID: "u2"}, 1},
		{"other tenant isolated", &AuditFilter{TenantID: "t2"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events, total, err := l.Query(context.Background(), tc.filter)
			require.NoError(t, err)
			assert.Equal(t, tc.want, total)
			assert.Len(t, events, tc.want)
		})
	}
}

// TestNodeAuditLogger_Query_Pagination proves Offset/Limit apply to the
// post-filter result set correctly.
func TestNodeAuditLogger_Query_Pagination(t *testing.T) {
	l := newTestNodeAuditLogger()
	for i := 0; i < 5; i++ {
		l.LogAsync(&AuditEvent{
			TenantID: "t1", Action: "x", Outcome: AuditOutcomeSuccess,
			Actor: &AuditActor{UserID: "u"},
		})
	}

	page1, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1", Limit: 2, Offset: 0})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, page1, 2)

	page2, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1", Limit: 2, Offset: 2})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, page2, 2)

	page3, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1", Limit: 2, Offset: 4})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, page3, 1)

	beyond, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1", Limit: 2, Offset: 10})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, beyond, 0)
}

func TestNodeAuditLogger_GetEvent_FoundAndNotFound(t *testing.T) {
	l := newTestNodeAuditLogger()
	event := &AuditEvent{
		TenantID: "t1", Action: "x", Outcome: AuditOutcomeSuccess,
		Actor: &AuditActor{UserID: "u"},
	}
	require.NoError(t, l.Log(context.Background(), event))

	got, err := l.GetEvent(context.Background(), "t1", event.ID)
	require.NoError(t, err)
	assert.Equal(t, event.ID, got.ID)

	_, err = l.GetEvent(context.Background(), "t1", "nonexistent")
	var notFound *AuditEventNotFoundError
	assert.ErrorAs(t, err, &notFound)
}

// TestNodeAuditLogger_SinkNativeEvent_HasStableID pins that an event another
// emitter put on the shared chain (qrdb's authorization decision logger
// stamps neither an iam_id nor a request ID) reads back under the SAME ID on
// every read, so a listed event can be fetched by its ID and recognized in a
// later read of the append-only chain.
func TestNodeAuditLogger_SinkNativeEvent_HasStableID(t *testing.T) {
	l := newTestNodeAuditLogger()
	ctx := context.Background()
	require.NoError(t, l.sink.Emit(ctx, qrdbsdk.NodeAuditEvent{
		Timestamp: time.Now().UTC(),
		Actor:     "auditor",
		TenantID:  "t1",
		Resource:  "audit",
		Action:    "read",
		Outcome:   "success",
	}))

	first, total, err := l.Query(ctx, &AuditFilter{TenantID: "t1"})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	second, _, err := l.Query(ctx, &AuditFilter{TenantID: "t1"})
	require.NoError(t, err)
	require.Len(t, second, 1)
	assert.NotEmpty(t, first[0].ID)
	assert.Equal(t, first[0].ID, second[0].ID, "a chain event's ID must not change between reads")

	got, err := l.GetEvent(ctx, "t1", first[0].ID)
	require.NoError(t, err, "a listed event must be fetchable by its listed ID")
	assert.Equal(t, first[0].ID, got.ID)
}

func TestNodeAuditLogger_AuditEventNotFound_MatchesIAMSentinel(t *testing.T) {
	assert.True(t, errors.Is(&AuditEventNotFoundError{EventID: "x"}, ErrAuditEventNotFound))

	l := newTestNodeAuditLogger()
	_, err := l.GetEvent(context.Background(), "t1", "nonexistent")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrAuditEventNotFound))
}

// TestAuditEventNotFoundError_ClassIsNotFound pins the error class a missing
// audit event carries: not found, the class REST answers. A transport that
// classifies by ErrorCode (MCP) then answers not found and keeps the message
// naming the event, instead of sanitizing it to an internal error.
func TestAuditEventNotFoundError_ClassIsNotFound(t *testing.T) {
	_, err := newTestNodeAuditLogger().GetEvent(context.Background(), "t1", "nonexistent")
	require.Error(t, err)

	var classified interface{ ErrorCode() qberrors.ErrorCode }
	require.True(t, errors.As(err, &classified), "a missing audit event must carry an error class")
	assert.Equal(t, qberrors.ErrNotFound, classified.ErrorCode())
}

func TestNodeAuditLogger_DeleteOlderThan_IsNoop(t *testing.T) {
	l := newTestNodeAuditLogger()
	n, err := l.DeleteOlderThan(context.Background(), "t1", time.Now())
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

// TestNodeAuditLogger_Close_DoesNotCloseSharedSink proves Close is a no-op:
// the sink stays usable afterward (its lifecycle belongs to
// Server.stopQRDBNode, not the IAM component teardown).
func TestNodeAuditLogger_Close_DoesNotCloseSharedSink(t *testing.T) {
	l := newTestNodeAuditLogger()
	require.NoError(t, l.Close())

	// The underlying sink must still accept emits/queries after Close.
	require.NoError(t, l.Log(context.Background(), &AuditEvent{
		TenantID: "t1", Action: "x", Outcome: AuditOutcomeSuccess,
		Actor: &AuditActor{UserID: "u"},
	}))
	_, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1"})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
}

// queryFailingSink is a NodeAuditLogger whose Query always fails; every
// other method is the embedded ring buffer's.
type queryFailingSink struct {
	qrdbsdk.NodeAuditLogger
}

func (queryFailingSink) Query(context.Context, qrdbsdk.NodeAuditFilter) (*qrdbsdk.NodeAuditPage, error) {
	return nil, errors.New("chain unreadable")
}

// TestNodeAuditLogger_Query_SinkErrorIsReturned proves a sink read failure
// reaches the caller of Query and GetEvent instead of an empty result.
func TestNodeAuditLogger_Query_SinkErrorIsReturned(t *testing.T) {
	l := NewNodeAuditLogger(queryFailingSink{qrdbsdk.NewAuditRingBuffer(10)})

	events, total, err := l.Query(context.Background(), &AuditFilter{TenantID: "t1"})
	require.Error(t, err)
	assert.Nil(t, events)
	assert.Zero(t, total)

	got, err := l.GetEvent(context.Background(), "t1", "any")
	require.Error(t, err)
	assert.Nil(t, got)
	var notFound *AuditEventNotFoundError
	assert.False(t, errors.As(err, &notFound), "a read failure is not a not-found")
}

// TestNodeAuditLogger_Query_NilFilterTimeRangeAndPaging covers a nil
// filter, the time window mapped onto the chain filter, the default page
// size and an offset past the end.
func TestNodeAuditLogger_Query_NilFilterTimeRangeAndPaging(t *testing.T) {
	l := newTestNodeAuditLogger()
	ctx := context.Background()
	base := time.Now().Add(-time.Hour).UTC()
	for i := 0; i < 3; i++ {
		require.NoError(t, l.Log(ctx, &AuditEvent{
			TenantID:  "t1",
			Timestamp: base.Add(time.Duration(i) * time.Minute),
			Action:    "read",
			Outcome:   AuditOutcomeSuccess,
		}))
	}

	all, total, err := l.Query(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Len(t, all, 3)

	start := base.Add(30 * time.Second)
	end := base.Add(90 * time.Second)
	windowed, total, err := l.Query(ctx, &AuditFilter{TenantID: "t1", StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	assert.Equal(t, 1, total)
	require.Len(t, windowed, 1)
	assert.True(t, windowed[0].Timestamp.Equal(base.Add(time.Minute)))

	past, total, err := l.Query(ctx, &AuditFilter{TenantID: "t1", Offset: 5})
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Empty(t, past)
}

// TestNodeAuditLogger_RoundTrip_EveryActorField proves every actor,
// resource and request field survives the trip through the node chain.
func TestNodeAuditLogger_RoundTrip_EveryActorField(t *testing.T) {
	l := newTestNodeAuditLogger()
	ctx := context.Background()
	event := &AuditEvent{
		TenantID:  "t1",
		EventType: AuditEventAuthentication,
		Category:  AuditCategoryAuthentication,
		Action:    "login",
		Outcome:   AuditOutcomeSuccess,
		Actor: &AuditActor{
			UserID:                "u1",
			Username:              "alice",
			Email:                 "alice@example.com",
			SessionID:             "s1",
			ClientID:              "c1",
			ImpersonatingUserID:   "u2",
			ImpersonatingUsername: "bob",
			ServiceIdentity:       "spiffe://example.org/svc",
			JTI:                   "jti-1",
			Scopes:                []string{"read", "write"},
			Roles:                 []string{"admin", "auditor"},
		},
		Resource:               &AuditResource{Type: "user", ID: "u9", Name: "carol"},
		Details:                map[string]interface{}{"reason": "test"},
		IPAddress:              "192.0.2.1",
		UserAgent:              "agent/1",
		ImpersonationSessionID: "imp-1",
		CorrelationID:          "corr-1",
	}
	require.NoError(t, l.Log(ctx, event))

	got, err := l.GetEvent(ctx, "t1", event.ID)
	require.NoError(t, err)
	assert.Equal(t, *event.Actor, *got.Actor)
	assert.Equal(t, *event.Resource, *got.Resource)
	assert.Equal(t, "test", got.Details["reason"])
	assert.Equal(t, event.IPAddress, got.IPAddress)
	assert.Equal(t, event.UserAgent, got.UserAgent)
	assert.Equal(t, event.ImpersonationSessionID, got.ImpersonationSessionID)
	assert.Equal(t, event.CorrelationID, got.CorrelationID)
	assert.Equal(t, event.EventType, got.EventType)
	assert.Equal(t, event.Category, got.Category)
}

// TestToNodeAuditEvent_ActorFallbacks proves the chain actor falls back
// from user ID to username to client ID, and a resource without an ID
// keeps only its type.
func TestToNodeAuditEvent_ActorFallbacks(t *testing.T) {
	byName := toNodeAuditEvent(&AuditEvent{Actor: &AuditActor{Username: "alice"}, Resource: &AuditResource{Type: "tenant"}})
	assert.Equal(t, "alice", byName.Actor)
	assert.Equal(t, "tenant", byName.Resource)
	assert.Empty(t, byName.Role)

	byClient := toNodeAuditEvent(&AuditEvent{Actor: &AuditActor{ClientID: "c1"}})
	assert.Equal(t, "c1", byClient.Actor)
	assert.Empty(t, byClient.Resource)

	noActor := toNodeAuditEvent(&AuditEvent{})
	assert.Empty(t, noActor.Actor)
}

// TestFromNodeAuditEvent_RoleAndIDFallbacks covers a sink-native event: the
// chain role stands in for missing actor roles, the request ID for a
// missing IAM ID, and a content hash when both are absent.
func TestFromNodeAuditEvent_RoleAndIDFallbacks(t *testing.T) {
	withRequest := fromNodeAuditEvent(&qrdbsdk.NodeAuditEvent{Role: "admin,ops", RequestID: "req-1", Resource: "db:orders"})
	assert.Equal(t, "req-1", withRequest.ID)
	assert.Equal(t, []string{"admin", "ops"}, withRequest.Actor.Roles)
	assert.Equal(t, &AuditResource{Type: "db", ID: "orders"}, withRequest.Resource)
	assert.Nil(t, withRequest.Details)

	bare := fromNodeAuditEvent(&qrdbsdk.NodeAuditEvent{Action: "x", Attributes: map[string]any{"iam_id": 7}})
	assert.Contains(t, bare.ID, "chain-")
	assert.Nil(t, bare.Resource)
}

// TestFromNodeAuditEvent_NamesTheTypeOfNodeRecords covers the records go-qrdb
// writes itself, which carry no IAM type: the resource names it, a permission
// decision stays one whatever permission it was about, and a type this package
// stamped always wins.
func TestFromNodeAuditEvent_NamesTheTypeOfNodeRecords(t *testing.T) {
	for _, tc := range []struct {
		name     string
		event    qrdbsdk.NodeAuditEvent
		want     AuditEventType
		category AuditCategory
	}{
		{"role", qrdbsdk.NodeAuditEvent{Action: "create", Resource: "role:r-1"}, AuditEventRoleManagement, AuditCategoryAdministration},
		{"user", qrdbsdk.NodeAuditEvent{Action: "create", Resource: "user:42"}, AuditEventUserManagement, AuditCategoryAdministration},
		{"login factor", qrdbsdk.NodeAuditEvent{Action: "delete", Resource: "authfactor:f-1"}, AuditEventUserManagement, AuditCategoryAdministration},
		{"certificate with a serial", qrdbsdk.NodeAuditEvent{Action: "revoke", Resource: "cert:0a1b"}, AuditEventUserManagement, AuditCategoryAdministration},
		{"certificate without a serial", qrdbsdk.NodeAuditEvent{Action: "enroll", Resource: "cert"}, AuditEventUserManagement, AuditCategoryAdministration},
		{"tenant", qrdbsdk.NodeAuditEvent{Action: "tenant.onboard", Resource: "tenant"}, AuditEventTenantEvent, AuditCategoryAdministration},
		{"decision about a user", qrdbsdk.NodeAuditEvent{Action: "auth.authorize", Resource: "user:read"}, AuditEventAuthorization, AuditCategoryAuthorization},
		{"peer refused for a role permission", qrdbsdk.NodeAuditEvent{Action: "auth.peer_attestation", Resource: "role:assign"}, AuditEventAuthorization, AuditCategoryAuthorization},
		{"unknown resource", qrdbsdk.NodeAuditEvent{Action: "create", Resource: "widget:1"}, AuditEventAuthorization, AuditCategoryAuthorization},
		{"no resource", qrdbsdk.NodeAuditEvent{Action: "create"}, AuditEventAuthorization, AuditCategoryAuthorization},
		{
			"stamped type",
			qrdbsdk.NodeAuditEvent{Action: "create", Resource: "role:r-1", Attributes: map[string]any{
				"iam_event_type": string(AuditEventAuthentication),
				"iam_category":   string(AuditCategorySecurity),
			}},
			AuditEventAuthentication, AuditCategorySecurity,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fromNodeAuditEvent(&tc.event)
			assert.Equal(t, tc.want, got.EventType)
			assert.Equal(t, tc.category, got.Category)
		})
	}
}

// TestNodeAuditLogger_QueryByTypeFindsNodeRecords proves a query by event type
// returns the role record go-qrdb wrote and not the decision beside it.
func TestNodeAuditLogger_QueryByTypeFindsNodeRecords(t *testing.T) {
	l := newTestNodeAuditLogger()
	ctx := context.Background()
	for _, ne := range []qrdbsdk.NodeAuditEvent{
		{TenantID: "t1", Action: "create", Resource: "role:r-1", Outcome: "success", Timestamp: time.Now()},
		{TenantID: "t1", Action: "auth.authorize", Resource: "role:create", Outcome: "success", Timestamp: time.Now()},
	} {
		require.NoError(t, l.sink.Emit(ctx, ne))
	}

	events, total, err := l.Query(ctx, &AuditFilter{TenantID: "t1", EventTypes: []AuditEventType{AuditEventRoleManagement}})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	assert.Equal(t, "create", events[0].Action)
	assert.Equal(t, &AuditResource{Type: "role", ID: "r-1"}, events[0].Resource)
}

// TestNodeAuditContentID_UnencodableAttributeStillHashes proves an
// attribute json cannot encode still yields a stable content ID.
func TestNodeAuditContentID_UnencodableAttributeStillHashes(t *testing.T) {
	ne := &qrdbsdk.NodeAuditEvent{Action: "x", Attributes: map[string]any{"ch": make(chan int)}}
	first := nodeAuditContentID(ne)
	assert.Contains(t, first, "chain-")
	assert.Equal(t, first, nodeAuditContentID(ne))
}

// TestNodeAuditLogger_ErrorStrings pins the messages of the logger's errors.
func TestNodeAuditLogger_ErrorStrings(t *testing.T) {
	assert.Equal(t, "audit: nil event", (&NilAuditEventError{}).Error())
	assert.Equal(t, "audit: event e1 not found", (&AuditEventNotFoundError{EventID: "e1"}).Error())
}
