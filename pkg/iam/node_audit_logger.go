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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// nodeAuditMaxScan bounds how many chain events NodeAuditLogger.Query walks
// (via the sink's opaque cursor) while assembling one page: the node chain
// has no offset-based pagination, only cursor chaining, so satisfying an
// AuditFilter's Offset/Limit contract means walking pages until enough
// post-filter matches accumulate. This caps that walk so a pathological
// filter (a huge Offset against a huge chain) cannot loop unbounded.
const nodeAuditMaxScan = 5000

// NodeAuditLogger implements AuditLogger backed by the embedded qrdb
// node's compliance-grade audit chain (Server.qrdbAuditSink,
// qrdb_node.go newQRDBAuditSink) — the ONE audit plane every subsystem in
// this daemon emits onto (P5.2 of the login-plane plan). There is no parallel logger anywhere in the stack, and no
// record is lost on restart — the sink itself is the durable, tamper-evident
// HMAC-chained file logger (or, in embedded/test contexts without a
// persistent path, the queryable in-memory ring the sink construction
// already falls back to).
//
// Every AuditEvent field with no direct qrdbsdk.NodeAuditEvent
// counterpart rides in Attributes, never dropped and never a second
// parallel schema (P3 Option B).
type NodeAuditLogger struct {
	sink qrdbsdk.NodeAuditLogger
}

// NewNodeAuditLogger wraps sink (the node's audit chain) as an
// AuditLogger. sink must be non-nil; every IAM component that consumes
// GetAuditLogger() shares this SAME instance, so audit events from every
// emit site land on the ONE chain in a single, coherent order.
func NewNodeAuditLogger(sink qrdbsdk.NodeAuditLogger) *NodeAuditLogger {
	return &NodeAuditLogger{sink: sink}
}

// Compile-time interface check.
var _ AuditLogger = (*NodeAuditLogger)(nil)

// Log synchronously emits event onto the node's audit chain. It fails closed:
// when the sink reports that the event did not reach its durability boundary
// (a *qrdbsdk.NodeAuditWriteError), Log returns that error so the caller does
// not treat an unrecorded action as recorded (ruling 189, issue #827).
func (l *NodeAuditLogger) Log(ctx context.Context, event *AuditEvent) error {
	if event == nil {
		return &NilAuditEventError{}
	}
	stampAuditEvent(event)
	if err := l.sink.Emit(ctx, toNodeAuditEvent(event)); err != nil {
		return fmt.Errorf("audit event %s not recorded: %w", event.ID, err)
	}
	return nil
}

// LogAsync emits event onto the node's audit chain without blocking the
// caller. The qrdbsdk.NodeAuditLogger.Emit contract is itself documented
// non-blocking and best-effort, so no additional goroutine indirection is
// needed here.
func (l *NodeAuditLogger) LogAsync(event *AuditEvent) {
	if event == nil {
		return
	}
	stampAuditEvent(event)
	// LogAsync has no error return (AuditLogger), so a failed write is
	// logged rather than discarded. Callers that must not proceed on an
	// unrecorded event use Log.
	if err := l.sink.Emit(context.Background(), toNodeAuditEvent(event)); err != nil {
		slog.Warn("audit event not recorded",
			slog.String("event_id", event.ID),
			slog.String("error", err.Error()))
	}
}

// stampAuditEvent assigns event's ID and Timestamp when unset, so callers
// may rely on Log and LogAsync auto-stamping both.
func stampAuditEvent(event *AuditEvent) {
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}
	if event.ID == "" {
		event.ID = uuid.New().String()
	}
}

// Query retrieves audit events matching filter from the node's audit
// chain. The chain paginates by opaque cursor, not by offset, and its
// Filter carries only a single Outcome prefix (no EventTypes/Categories
// lists) — so Query walks the chain via cursor chaining (bounded by
// nodeAuditMaxScan), applies the full AuditFilter server-side after
// translating each event back, and then applies Offset/Limit to the
// post-filter result set.
func (l *NodeAuditLogger) Query(ctx context.Context, filter *AuditFilter) ([]*AuditEvent, int, error) {
	if filter == nil {
		filter = &AuditFilter{}
	}
	nf := toNodeAuditFilter(filter)
	nf.Limit = 0 // walk full chain pages; post-filtering decides what counts

	var matched []*AuditEvent
	cursor := ""
	scanned := 0
	for {
		nf.Cursor = cursor
		page, err := l.sink.Query(ctx, nf)
		if err != nil {
			return nil, 0, err
		}
		for i := range page.Events {
			ev := fromNodeAuditEvent(&page.Events[i])
			if auditEventMatchesFilter(ev, filter) {
				matched = append(matched, ev)
			}
		}
		scanned += len(page.Events)
		if page.Next == "" || len(page.Events) == 0 || scanned >= nodeAuditMaxScan {
			break
		}
		cursor = page.Next
	}

	total := len(matched)
	offset := filter.Offset
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if offset >= total {
		return []*AuditEvent{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return matched[offset:end], total, nil
}

// GetEvent retrieves a specific audit event by ID. The node chain has no
// ID-indexed lookup (events are queried by filter, not fetched by a
// synthetic ID), so GetEvent scans a bounded window for the matching ID.
func (l *NodeAuditLogger) GetEvent(ctx context.Context, tenantID, eventID string) (*AuditEvent, error) {
	events, _, err := l.Query(ctx, &AuditFilter{TenantID: tenantID, Limit: nodeAuditMaxScan})
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		if e.ID == eventID {
			return e, nil
		}
	}
	return nil, &AuditEventNotFoundError{EventID: eventID}
}

// DeleteOlderThan is a no-op: the chain is append-only and tamper-evident
// by design (P5 explicitly forbids a lossy fallback), so retention is
// enforced by the sink's own file rotation/pruning
// (go-qrdb pkg/audit.ChainFileLogger), never by ad hoc per-tenant deletion
// that would break the hash chain.
func (l *NodeAuditLogger) DeleteOlderThan(_ context.Context, _ string, _ time.Time) (int, error) {
	return 0, nil
}

// Close is a no-op: the sink's lifecycle is owned exclusively by
// Server.stopQRDBNode (closed AFTER the qrdb node, qrdb_node.go), because
// the SAME sink instance backs the node's own audit emission — an IAM
// component teardown must never close a chain the node is still writing
// to.
func (l *NodeAuditLogger) Close() error {
	return nil
}

// NilAuditEventError is returned by Log when event is nil.
type NilAuditEventError struct{}

// Error implements the error interface.
func (e *NilAuditEventError) Error() string {
	return "audit: nil event"
}

// AuditEventNotFoundError is returned by GetEvent when no event with the
// given ID is found in the scanned window.
type AuditEventNotFoundError struct {
	EventID string
}

// Error implements the error interface.
func (e *AuditEventNotFoundError) Error() string {
	return "audit: event " + e.EventID + " not found"
}

// Is reports true for ErrAuditEventNotFound, so callers that map the
// IAM sentinel (the REST audit handler's 404) match the node chain's error.
func (e *AuditEventNotFoundError) Is(target error) bool {
	return target == ErrAuditEventNotFound
}

// ErrorCode reports the not-found class, the same class REST answers through
// the ErrAuditEventNotFound sentinel (pkg/api/rest/iam_audit.go). It makes
// the error a ClassifiedError, so MCP answers not found and keeps the message
// that names the event instead of sanitizing it to an internal error.
func (e *AuditEventNotFoundError) ErrorCode() qberrors.ErrorCode {
	return qberrors.ErrNotFound
}

// --- AuditEvent <-> qrdbsdk.NodeAuditEvent conversion (P3 Option B) ---

// toNodeAuditEvent projects an AuditEvent onto the node chain's fixed
// schema. Every field with no direct counterpart is bucketed into
// Attributes under an "iam_"/"actor_"/"resource_" prefixed key so it is
// never dropped and round-trips through fromNodeAuditEvent.
func toNodeAuditEvent(e *AuditEvent) qrdbsdk.NodeAuditEvent {
	attrs := map[string]any{
		"iam_id":         e.ID,
		"iam_event_type": string(e.EventType),
		"iam_category":   string(e.Category),
	}
	if e.UserAgent != "" {
		attrs["user_agent"] = e.UserAgent
	}
	if e.ImpersonationSessionID != "" {
		attrs["impersonation_session_id"] = e.ImpersonationSessionID
	}
	for k, v := range e.Details {
		attrs["detail_"+k] = v
	}

	var actor, role string
	if e.Actor != nil {
		actor = e.Actor.UserID
		if actor == "" {
			actor = e.Actor.Username
		}
		if actor == "" {
			actor = e.Actor.ClientID
		}
		if len(e.Actor.Roles) > 0 {
			role = strings.Join(e.Actor.Roles, ",")
		}
		if e.Actor.Username != "" {
			attrs["actor_username"] = e.Actor.Username
		}
		if e.Actor.Email != "" {
			attrs["actor_email"] = e.Actor.Email
		}
		if e.Actor.SessionID != "" {
			attrs["actor_session_id"] = e.Actor.SessionID
		}
		if e.Actor.ClientID != "" {
			attrs["actor_client_id"] = e.Actor.ClientID
		}
		if e.Actor.ImpersonatingUserID != "" {
			attrs["actor_impersonating_user_id"] = e.Actor.ImpersonatingUserID
		}
		if e.Actor.ImpersonatingUsername != "" {
			attrs["actor_impersonating_username"] = e.Actor.ImpersonatingUsername
		}
		if e.Actor.ServiceIdentity != "" {
			attrs["actor_service_identity"] = e.Actor.ServiceIdentity
		}
		if e.Actor.JTI != "" {
			attrs["actor_jti"] = e.Actor.JTI
		}
		if len(e.Actor.Scopes) > 0 {
			attrs["actor_scopes"] = strings.Join(e.Actor.Scopes, ",")
		}
		if len(e.Actor.Roles) > 0 {
			attrs["actor_roles"] = strings.Join(e.Actor.Roles, ",")
		}
	}

	var resource string
	if e.Resource != nil {
		resource = e.Resource.Type
		if e.Resource.ID != "" {
			resource = resource + ":" + e.Resource.ID
		}
		if e.Resource.Name != "" {
			attrs["resource_name"] = e.Resource.Name
		}
	}

	return qrdbsdk.NodeAuditEvent{
		Timestamp:  e.Timestamp,
		Actor:      actor,
		TenantID:   e.TenantID,
		Role:       role,
		Resource:   resource,
		Action:     e.Action,
		Outcome:    string(e.Outcome), // AuditOutcome* constants already match qrdb's "success"/"failure"/"denied"
		Attributes: attrs,
		ClientIP:   e.IPAddress,
		RequestID:  e.CorrelationID,
	}
}

// fromNodeAuditEvent is the best-effort reverse of toNodeAuditEvent, used
// by Query to project chain events back into iam's read model. Attributes
// bucketed by toNodeAuditEvent are unpacked back onto their original
// fields.
func fromNodeAuditEvent(ne *qrdbsdk.NodeAuditEvent) *AuditEvent {
	attrStr := func(key string) string {
		if ne.Attributes == nil {
			return ""
		}
		if v, ok := ne.Attributes[key].(string); ok {
			return v
		}
		return ""
	}

	id := attrStr("iam_id")
	if id == "" {
		id = ne.RequestID
	}
	if id == "" {
		id = nodeAuditContentID(ne)
	}

	details := map[string]interface{}{}
	for k, v := range ne.Attributes {
		if strings.HasPrefix(k, "detail_") {
			details[strings.TrimPrefix(k, "detail_")] = v
		}
	}
	if len(details) == 0 {
		details = nil
	}

	actor := &AuditActor{
		UserID:                ne.Actor,
		Username:              attrStr("actor_username"),
		Email:                 attrStr("actor_email"),
		SessionID:             attrStr("actor_session_id"),
		ClientID:              attrStr("actor_client_id"),
		ImpersonatingUserID:   attrStr("actor_impersonating_user_id"),
		ImpersonatingUsername: attrStr("actor_impersonating_username"),
		ServiceIdentity:       attrStr("actor_service_identity"),
		JTI:                   attrStr("actor_jti"),
	}
	if scopes := attrStr("actor_scopes"); scopes != "" {
		actor.Scopes = strings.Split(scopes, ",")
	}
	if roles := attrStr("actor_roles"); roles != "" {
		actor.Roles = strings.Split(roles, ",")
	} else if ne.Role != "" {
		actor.Roles = strings.Split(ne.Role, ",")
	}

	var resource *AuditResource
	if ne.Resource != "" {
		resType, resID, _ := strings.Cut(ne.Resource, ":")
		resource = &AuditResource{
			Type: resType,
			ID:   resID,
			Name: attrStr("resource_name"),
		}
	}

	eventType, category := nodeAuditEventType(ne)
	return &AuditEvent{
		ID:                     id,
		TenantID:               ne.TenantID,
		Timestamp:              ne.Timestamp,
		EventType:              eventType,
		Category:               category,
		Actor:                  actor,
		Resource:               resource,
		Action:                 ne.Action,
		Outcome:                AuditOutcome(ne.Outcome),
		Details:                details,
		IPAddress:              ne.ClientIP,
		UserAgent:              attrStr("user_agent"),
		ImpersonationSessionID: attrStr("impersonation_session_id"),
		CorrelationID:          ne.RequestID,
	}
}

// Actions go-qrdb gives the records of its permission decisions. The resource
// of such a record is the permission that was asked for ("user:read"), so its
// type reads like the record of a change to that resource.
const (
	nodeAuditActionAuthorize       = "auth.authorize"
	nodeAuditActionPeerAttestation = "auth.peer_attestation"
)

// nodeAuditEventType names the type and category of a record. A record this
// package wrote carries both as attributes, and they win. go-qrdb writes its
// own records without them, so theirs follow from the resource the record is
// about; whatever is not a change to a role, a user or a tenant is a
// permission decision.
func nodeAuditEventType(ne *qrdbsdk.NodeAuditEvent) (AuditEventType, AuditCategory) {
	category, _ := ne.Attributes["iam_category"].(string)
	if stamped, _ := ne.Attributes["iam_event_type"].(string); stamped != "" {
		return AuditEventType(stamped), AuditCategory(category)
	}
	if ne.Action != nodeAuditActionAuthorize && ne.Action != nodeAuditActionPeerAttestation {
		resourceType, _, _ := strings.Cut(ne.Resource, ":")
		switch resourceType {
		case "role":
			return AuditEventRoleManagement, AuditCategoryAdministration
		case "user", "authfactor", "cert":
			return AuditEventUserManagement, AuditCategoryAdministration
		case "tenant":
			return AuditEventTenantEvent, AuditCategoryAdministration
		}
	}
	return AuditEventAuthorization, AuditCategoryAuthorization
}

// nodeAuditContentID derives the ID of a chain event that carries neither an
// iam_id nor a request ID (qrdb's authorization decision logger stamps
// neither) from the event's own recorded content. The chain is append-only,
// so the same event reads back with the same content, and so the same ID, on
// every read: a listed event stays fetchable by GetEvent and recognizable
// across reads. encoding/json sorts map keys, so the encoding is canonical.
func nodeAuditContentID(ne *qrdbsdk.NodeAuditEvent) string {
	encoded, err := json.Marshal(ne)
	if err != nil {
		// Attributes decoded from the chain are always JSON values; an
		// in-process value json cannot encode still prints deterministically
		// (fmt sorts map keys).
		encoded = []byte(fmt.Sprintf("%+v", *ne))
	}
	sum := sha256.Sum256(encoded)
	return "chain-" + hex.EncodeToString(sum[:16])
}

// toNodeAuditFilter translates the tenant/time-range portion of an
// AuditFilter into a qrdbsdk.NodeAuditFilter. EventTypes/Categories/
// multi-value Outcomes/ActorID/ResourceID are NOT translated here — the
// node Filter has no equivalent (a single Outcome prefix, single Actor/
// Resource string) — Query applies them client-side via
// auditEventMatchesFilter instead, so no criterion is silently dropped.
func toNodeAuditFilter(f *AuditFilter) qrdbsdk.NodeAuditFilter {
	nf := qrdbsdk.NodeAuditFilter{TenantID: f.TenantID}
	if f.StartTime != nil {
		nf.From = *f.StartTime
	}
	if f.EndTime != nil {
		nf.To = *f.EndTime
	}
	return nf
}

// auditEventMatchesFilter applies the criteria toNodeAuditFilter could not
// express server-side: EventTypes, Categories, Outcomes (list),
// ActorID, and ResourceID.
func auditEventMatchesFilter(e *AuditEvent, f *AuditFilter) bool {
	if len(f.EventTypes) > 0 {
		found := false
		for _, t := range f.EventTypes {
			if e.EventType == t {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(f.Categories) > 0 {
		found := false
		for _, c := range f.Categories {
			if e.Category == c {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(f.Outcomes) > 0 {
		found := false
		for _, o := range f.Outcomes {
			if e.Outcome == o {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if f.ActorID != "" {
		if e.Actor == nil || e.Actor.UserID != f.ActorID {
			return false
		}
	}
	if f.ResourceID != "" {
		if e.Resource == nil || e.Resource.ID != f.ResourceID {
			return false
		}
	}
	return true
}
