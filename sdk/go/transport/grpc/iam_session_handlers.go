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
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// handleListSessions handles ListSessions requests.
func (h *iamHandler) handleListSessions(ctx context.Context, client iampb.SessionServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListSessions", "invalid request type")
	}

	// Extract from nested "request" field if present (SDK wraps in listSessionsRequestInternal).
	if nested, ok := reqMap["request"].(map[string]interface{}); ok {
		reqMap = nested
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")
	limit, _ := getInt(reqMap, "limit")

	pbReq := &iampb.ListSessionsRequest{
		TenantId: tenantID,
		UserId:   userID,
		Limit:    int32(limit),
	}

	resp, err := client.ListSessions(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListSessions")
	}

	sessions := make([]iam.Session, 0, len(resp.Sessions))
	for _, s := range resp.Sessions {
		if converted := convertProtoSessionToSDK(s); converted != nil {
			sessions = append(sessions, *converted)
		}
	}

	return &iam.ListSessionsResponse{
		Sessions:   sessions,
		TotalCount: int(resp.Total),
	}, nil
}

// handleGetSession handles GetSession requests.
func (h *iamHandler) handleGetSession(ctx context.Context, client iampb.SessionServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetSession", "invalid request type")
	}

	sessionID, _ := getString(reqMap, "session_id")

	pbReq := &iampb.GetSessionRequest{
		SessionId: sessionID,
	}

	resp, err := client.GetSession(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetSession")
	}

	return convertProtoSessionToSDK(resp), nil
}

// ambiguousSessionMessage begins the status message of a session that the
// server cannot tell apart from another login. The server sends it as
// FailedPrecondition, which it also sends when it cannot end sessions at all,
// so the code alone does not name the answer.
const ambiguousSessionMessage = "the session cannot be told apart from another login"

// convertSessionEndError converts an error of a verb that ends sessions. An
// ambiguous session is a conflict, as on every other transport; the rest
// converts as for any verb.
func convertSessionEndError(err error, op string) error {
	st, ok := status.FromError(err)
	if ok && st.Code() == codes.FailedPrecondition && strings.HasPrefix(st.Message(), ambiguousSessionMessage) {
		return errors.Wrap(err, errors.CodeConflict, op, st.Message())
	}
	return convertGRPCError(err, op)
}

// handleRevokeSession handles RevokeSession requests.
func (h *iamHandler) handleRevokeSession(ctx context.Context, client iampb.SessionServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRevokeSession", "invalid request type")
	}

	sessionID, _ := getString(reqMap, "session_id")

	pbReq := &iampb.RevokeSessionRequest{
		SessionId: sessionID,
	}

	_, err := client.RevokeSession(ctx, pbReq)
	if err != nil {
		return nil, convertSessionEndError(err, "handleRevokeSession")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleRevokeAllSessions handles RevokeAllSessions requests.
func (h *iamHandler) handleRevokeAllSessions(ctx context.Context, client iampb.SessionServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRevokeAllSessions", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	userID, _ := getString(reqMap, "user_id")

	pbReq := &iampb.RevokeAllSessionsRequest{
		TenantId: tenantID,
		UserId:   userID,
	}

	_, err := client.RevokeAllSessions(ctx, pbReq)
	if err != nil {
		return nil, convertSessionEndError(err, "handleRevokeAllSessions")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleRevokeOtherSessions handles RevokeOtherSessions requests.
func (h *iamHandler) handleRevokeOtherSessions(ctx context.Context, client iampb.SessionServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRevokeOtherSessions", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	keepSessionID, _ := getString(reqMap, "keep_session_id")

	pbReq := &iampb.RevokeOtherSessionsRequest{
		TenantId:      tenantID,
		KeepSessionId: keepSessionID,
	}

	_, err := client.RevokeOtherSessions(ctx, pbReq)
	if err != nil {
		return nil, convertSessionEndError(err, "handleRevokeOtherSessions")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleQueryAuditEvents handles QueryAuditEvents requests.
func (h *iamHandler) handleQueryAuditEvents(ctx context.Context, client iampb.AuditServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleQueryAuditEvents", "invalid request type")
	}

	// Extract from nested "filter" field if present (SDK wraps in queryAuditRequest).
	if nested, ok := reqMap["filter"].(map[string]interface{}); ok {
		reqMap = nested
	}

	query, err := iam.NewAuditQuery("gRPC", reqMap)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.QueryAuditEventsRequest{
		TenantId:   query.TenantID,
		EventTypes: query.EventTypes,
		Categories: query.Categories,
		Outcomes:   query.Outcomes,
		ActorId:    query.ActorID,
		ResourceId: query.ResourceID,
		Limit:      int32(query.Limit),
		Offset:     int32(query.Offset),
	}
	if query.StartTime != nil {
		pbReq.StartTime = timestamppb.New(*query.StartTime)
	}
	if query.EndTime != nil {
		pbReq.EndTime = timestamppb.New(*query.EndTime)
	}

	resp, err := client.QueryAuditEvents(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleQueryAuditEvents")
	}

	events := make([]iam.AuditEvent, 0, len(resp.Events))
	for _, e := range resp.Events {
		if converted := convertProtoAuditEventToSDK(e); converted != nil {
			events = append(events, *converted)
		}
	}

	return &iam.AuditQueryResponse{
		Events:     events,
		TotalCount: int64(resp.Total),
	}, nil
}

// handleGetAuditEvent handles GetAuditEvent requests.
func (h *iamHandler) handleGetAuditEvent(ctx context.Context, client iampb.AuditServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetAuditEvent", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	eventID, _ := getString(reqMap, "event_id")

	pbReq := &iampb.GetAuditEventRequest{
		TenantId: tenantID,
		EventId:  eventID,
	}

	resp, err := client.GetAuditEvent(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetAuditEvent")
	}

	return convertProtoAuditEventToSDK(resp), nil
}

// recordAuditWireRequest mirrors the SDK's unexported recordAuditRequest
// (sdk/go/client/iam/audit.go) for cross-package JSON decoding: this
// package cannot reference that unexported type directly, but Event's type
// (iam.AuditEvent) is exported and already JSON-tagged, so a local wrapper
// with the same wire shape decodes it faithfully — including EventType and
// Outcome as their proper enum types, not raw JSON numbers.
type recordAuditWireRequest struct {
	Event *iam.AuditEvent `json:"event"`
	Async bool            `json:"async"`
}

// handleRecordAuditEvent handles Record and RecordAsync requests (async is
// carried on the request itself, not the method name, so both dispatch
// here — see iam_handler.go's handleAuditRequest).
func (h *iamHandler) handleRecordAuditEvent(ctx context.Context, client iampb.AuditServiceClient, req interface{}) (interface{}, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, errors.NewInvalidInput("handleRecordAuditEvent", "invalid request type")
	}
	var wire recordAuditWireRequest
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, errors.NewInvalidInput("handleRecordAuditEvent", "invalid request type")
	}
	if wire.Event == nil {
		return nil, errors.NewInvalidInput("handleRecordAuditEvent", "event is required")
	}

	pbEvent, err := convertSDKAuditEventToProto(wire.Event)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.RecordAuditEventRequest{
		TenantId: wire.Event.TenantID,
		Event:    pbEvent,
		Async:    wire.Async,
	}

	resp, err := client.RecordAuditEvent(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleRecordAuditEvent")
	}

	return &iam.RecordAuditResponse{EventID: resp.EventId}, nil
}

// convertSDKAuditEventToProto converts an SDK AuditEvent to a proto
// AuditEvent — the reverse of convertProtoAuditEventToSDK above, used by
// the Record/RecordAsync remote-write path.
//
// The proto carries Details as map<string,string>. A non-string value
// cannot travel, so the conversion refuses it (naming the key) rather than
// recording an event that silently lost part of its details.
func convertSDKAuditEventToProto(e *iam.AuditEvent) (*iampb.AuditEvent, error) {
	if e == nil {
		return nil, nil
	}

	pb := &iampb.AuditEvent{
		Id:        e.ID,
		TenantId:  e.TenantID,
		EventType: e.EventType.String(),
		Action:    e.Action,
		Outcome:   e.Outcome.String(),
	}
	if e.Actor != nil {
		pb.ActorId = e.Actor.ID
		pb.ActorType = e.Actor.Type
		pb.IpAddress = e.Actor.IPAddress
		pb.UserAgent = e.Actor.UserAgent
	}
	if e.Target != nil {
		pb.ResourceId = e.Target.ID
	} else if e.Resource != nil {
		pb.ResourceId = e.Resource.ID
	}
	if len(e.Details) > 0 {
		details := make(map[string]string, len(e.Details))
		for k, v := range e.Details {
			s, ok := v.(string)
			if !ok {
				return nil, errors.NewInvalidInput("convertSDKAuditEventToProto",
					fmt.Sprintf("audit detail %q has a %T value; the gRPC transport carries only string details", k, v))
			}
			details[k] = s
		}
		pb.Details = details
	}
	if !e.Timestamp.IsZero() {
		pb.Timestamp = timestamppb.New(e.Timestamp)
	}
	return pb, nil
}

// convertProtoSessionToSDK converts a protobuf Session to SDK Session.
func convertProtoSessionToSDK(s *iampb.Session) *iam.Session {
	if s == nil {
		return nil
	}

	resp := &iam.Session{
		ID:          s.Id,
		UserID:      s.UserId,
		TenantID:    s.TenantId,
		MFAVerified: s.MfaVerified,
		IPAddress:   s.IpAddress,
		UserAgent:   s.UserAgent,
		DeviceInfo:  s.DeviceInfo,
	}

	if s.CreatedAt != nil {
		resp.CreatedAt = s.CreatedAt.AsTime()
		resp.Created = s.CreatedAt.AsTime()
	}
	if s.LastActive != nil {
		resp.LastActive = s.LastActive.AsTime()
	}
	if s.ExpiresAt != nil {
		resp.ExpiresAt = s.ExpiresAt.AsTime()
	}

	return resp
}

// convertProtoAuditEventToSDK converts a protobuf AuditEvent to SDK AuditEvent.
func convertProtoAuditEventToSDK(e *iampb.AuditEvent) *iam.AuditEvent {
	if e == nil {
		return nil
	}

	resp := &iam.AuditEvent{
		ID:        e.Id,
		TenantID:  e.TenantId,
		EventType: iam.ParseAuditEventType(e.EventType),
		Action:    e.Action,
		Outcome:   iam.ParseAuditOutcome(e.Outcome),
	}

	if e.ActorId != "" || e.ActorType != "" || e.IpAddress != "" || e.UserAgent != "" {
		resp.Actor = &iam.AuditActor{
			ID:        e.ActorId,
			Type:      e.ActorType,
			IPAddress: e.IpAddress,
			UserAgent: e.UserAgent,
		}
	}

	if e.ResourceId != "" {
		resp.Resource = &iam.AuditResource{ID: e.ResourceId}
	}

	if e.Details != nil {
		details := make(map[string]interface{}, len(e.Details))
		for k, v := range e.Details {
			details[k] = v
		}
		resp.Details = details
	}

	if e.Timestamp != nil {
		resp.Timestamp = e.Timestamp.AsTime()
	}

	return resp
}
