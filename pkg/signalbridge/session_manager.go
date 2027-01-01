// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"slices"
	"sync"
	"time"
)

// SessionManager owns the per-conversation attachment and verbosity
// state. It is a narrow wrapper over StateStore that enforces the
// invariant that a conversation has at most one attached session at a
// time.
type SessionManager struct {
	store    StateStore
	defaults VerbosityPrefs

	mu    sync.Mutex
	cache map[string]*ConversationState
}

// NewSessionManager wraps store with an in-process cache layered in
// front of it. The cache is load-through: reads miss the store once
// per conversation, subsequent reads hit the cache.
func NewSessionManager(store StateStore, defaults VerbosityPrefs) (*SessionManager, error) {
	if store == nil {
		return nil, newError("signalbridge.NewSessionManager", ErrKindInvalidInput, "store is required")
	}
	m := &SessionManager{
		store:    store,
		defaults: defaults,
		cache:    make(map[string]*ConversationState),
	}
	// Warm the cache from existing persisted state so restart is a
	// drop-in resume.
	list, err := store.ListConversations()
	if err != nil {
		return nil, err
	}
	for _, rec := range list {
		m.cache[rec.ConversationID] = rec
	}
	return m, nil
}

// Get returns a snapshot of the conversation state, creating a fresh
// record with defaults when none exists.
func (m *SessionManager) Get(conversationID string, kind ConversationKind) *ConversationState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getLocked(conversationID, kind)
}

func (m *SessionManager) getLocked(conversationID string, kind ConversationKind) *ConversationState {
	if rec, ok := m.cache[conversationID]; ok {
		return rec.clone()
	}
	fresh := &ConversationState{
		ConversationID:       conversationID,
		Kind:                 kind,
		Verbosity:            m.defaults,
		InvocationTimestamps: make(map[string]int64),
		UpdatedAt:            time.Now().UTC(),
	}
	m.cache[conversationID] = fresh
	// Persist asynchronously later via Save, not here: Get is a
	// read-like operation. Callers that mutate must call Save.
	return fresh.clone()
}

// watermarkSession returns the session that rec's watermark belongs to.
func watermarkSession(rec *ConversationState) string {
	if rec.LastDeliveredSessionID != "" {
		return rec.LastDeliveredSessionID
	}
	return rec.AttachedSessionID
}

// raiseEarlier raises the sequence kept in rec for sessionID, a session that
// the watermark does not belong to, to seq.
func raiseEarlier(rec *ConversationState, sessionID string, seq uint64) bool {
	if sessionID == "" || seq <= rec.EarlierDeliveredSeqs[sessionID] {
		return false
	}
	if rec.EarlierDeliveredSeqs == nil {
		rec.EarlierDeliveredSeqs = make(map[string]uint64)
	}
	rec.EarlierDeliveredSeqs[sessionID] = seq
	return true
}

// Attach records that conversationID is now driving sessionID. Returns
// an ErrKindConflict error when a different session is already
// attached. Delivery goes on after the last event this conversation got
// from sessionID, with the events that failed before it sent again, and
// starts at the first event of a session that is new to it.
func (m *SessionManager) Attach(conversationID, sessionID string, kind ConversationKind, operator OperatorIdentity) error {
	const op = "signalbridge.SessionManager.Attach"
	if sessionID == "" {
		return newError(op, ErrKindInvalidInput, "sessionID required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLocked(conversationID, kind)
	if rec.AttachedSessionID != "" && rec.AttachedSessionID != sessionID {
		return &Error{Op: op, Kind: ErrKindConflict, Msg: "conversation already attached to session " + rec.AttachedSessionID}
	}
	if previous := watermarkSession(rec); previous != sessionID {
		raiseEarlier(rec, previous, rec.LastDeliveredSeq)
		rec.LastDeliveredSeq = rec.EarlierDeliveredSeqs[sessionID]
		delete(rec.EarlierDeliveredSeqs, sessionID)
	}
	rec.LastDeliveredSessionID = sessionID
	rec.AttachedSessionID = sessionID
	rec.OperatorSubject = operator.SubjectID
	rec.OperatorTenant = operator.TenantID
	rec.UpdatedAt = time.Now().UTC()
	m.cache[conversationID] = rec
	return m.store.SaveConversation(rec)
}

// Detach clears the attachment and resets the rolling message marker.
// Verbosity preferences are retained, and so is the watermark with its
// session: attaching that session again goes on after it.
func (m *SessionManager) Detach(conversationID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return nil
	}
	rec.LastDeliveredSessionID = watermarkSession(rec)
	rec.AttachedSessionID = ""
	rec.RollingMsgTimestamp = 0
	rec.InvocationTimestamps = make(map[string]int64)
	rec.UpdatedAt = time.Now().UTC()
	return m.store.SaveConversation(rec)
}

// SetVerbosity replaces the verbosity preferences for conversationID.
func (m *SessionManager) SetVerbosity(conversationID string, kind ConversationKind, prefs VerbosityPrefs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLocked(conversationID, kind)
	rec.Verbosity = prefs
	m.cache[conversationID] = rec
	return m.store.SaveConversation(rec)
}

// UpdateRollingMessage records the timestamp of an in-progress
// assistant message. timestamp==0 clears the marker (finalizing the
// rolling message).
func (m *SessionManager) UpdateRollingMessage(conversationID string, kind ConversationKind, timestamp int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLocked(conversationID, kind)
	rec.RollingMsgTimestamp = timestamp
	m.cache[conversationID] = rec
	return m.store.SaveConversation(rec)
}

// RecordInvocation maps an orchestrator invocation ID to the Signal
// timestamp that was used when the 🔧 line was sent. Used by the
// translator to reply-thread tool results.
func (m *SessionManager) RecordInvocation(conversationID, invocationID string, timestamp int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return nil
	}
	if rec.InvocationTimestamps == nil {
		rec.InvocationTimestamps = make(map[string]int64)
	}
	rec.InvocationTimestamps[invocationID] = timestamp
	rec.UpdatedAt = time.Now().UTC()
	return m.store.SaveConversation(rec)
}

// InvocationTimestamp returns the timestamp recorded by RecordInvocation.
func (m *SessionManager) InvocationTimestamp(conversationID, invocationID string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return 0
	}
	return rec.InvocationTimestamps[invocationID]
}

// AdvanceWatermark records the highest event sequence successfully
// forwarded to a conversation, underpinning exactly-once delivery on
// restart.
func (m *SessionManager) AdvanceWatermark(conversationID string, seq uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return nil
	}
	return m.advanceLocked(rec, seq)
}

// advanceSessionWatermark is AdvanceWatermark for a delivered event of
// sessionID: the event is no longer owed, even when it is below the
// watermark. When the watermark belongs to another session, the sequence is
// kept for sessionID alone, so an event whose delivery ends after a switch
// does not move the watermark of the new session.
func (m *SessionManager) advanceSessionWatermark(conversationID, sessionID string, seq uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return nil
	}
	settled := settleUndelivered(rec, sessionID, seq)
	if !raiseDelivered(rec, sessionID, seq) && !settled {
		return nil
	}
	rec.UpdatedAt = time.Now().UTC()
	return m.store.SaveConversation(rec)
}

// recordUndelivered keeps seq of sessionID as owed to the conversation and
// moves the delivered sequence past it, so the events after it go on.
func (m *SessionManager) recordUndelivered(conversationID, sessionID string, seq uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok || !raiseDelivered(rec, sessionID, seq) {
		// An event at or below the delivered sequence that is sent again is
		// recorded already.
		return nil
	}
	if rec.UndeliveredEvents == nil {
		rec.UndeliveredEvents = make(map[string][]SequenceRange)
	}
	ranges := rec.UndeliveredEvents[sessionID]
	if n := len(ranges); n > 0 && ranges[n-1].Last+1 == seq {
		ranges[n-1].Last = seq
	} else {
		rec.UndeliveredEvents[sessionID] = append(ranges, SequenceRange{First: seq, Last: seq})
	}
	rec.UpdatedAt = time.Now().UTC()
	return m.store.SaveConversation(rec)
}

// firstOwed returns the lowest sequence of sessionID that the conversation
// has not received.
func (m *SessionManager) firstOwed(conversationID, sessionID string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok {
		return 1
	}
	if ranges := rec.UndeliveredEvents[sessionID]; len(ranges) > 0 {
		return ranges[0].First
	}
	return deliveredSeq(rec, sessionID) + 1
}

// owes reports whether seq of sessionID is still to be delivered to the
// conversation.
func (m *SessionManager) owes(conversationID, sessionID string, seq uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.cache[conversationID]
	if !ok || seq > deliveredSeq(rec, sessionID) {
		return true
	}
	return slices.ContainsFunc(rec.UndeliveredEvents[sessionID], func(r SequenceRange) bool {
		return r.First <= seq && seq <= r.Last
	})
}

// deliveredSeq returns the delivered sequence that rec holds for sessionID.
func deliveredSeq(rec *ConversationState, sessionID string) uint64 {
	if watermarkSession(rec) == sessionID {
		return rec.LastDeliveredSeq
	}
	return rec.EarlierDeliveredSeqs[sessionID]
}

// raiseDelivered raises the delivered sequence that rec holds for sessionID
// to seq. It reports whether rec changed.
func raiseDelivered(rec *ConversationState, sessionID string, seq uint64) bool {
	if watermarkSession(rec) != sessionID {
		return raiseEarlier(rec, sessionID, seq)
	}
	if seq <= rec.LastDeliveredSeq {
		return false
	}
	rec.LastDeliveredSeq = seq
	return true
}

// settleUndelivered removes seq from the undelivered events of sessionID. It
// reports whether rec changed.
func settleUndelivered(rec *ConversationState, sessionID string, seq uint64) bool {
	ranges := rec.UndeliveredEvents[sessionID]
	i := slices.IndexFunc(ranges, func(r SequenceRange) bool { return r.First <= seq && seq <= r.Last })
	if i < 0 {
		return false
	}
	var rest []SequenceRange
	if r := ranges[i]; r.First < seq {
		rest = append(rest, SequenceRange{First: r.First, Last: seq - 1})
	}
	if r := ranges[i]; seq < r.Last {
		rest = append(rest, SequenceRange{First: seq + 1, Last: r.Last})
	}
	ranges = slices.Replace(ranges, i, i+1, rest...)
	if len(ranges) == 0 {
		delete(rec.UndeliveredEvents, sessionID)
		return true
	}
	rec.UndeliveredEvents[sessionID] = ranges
	return true
}

// advanceLocked raises rec's watermark to seq and saves the record. The
// caller holds m.mu.
func (m *SessionManager) advanceLocked(rec *ConversationState, seq uint64) error {
	if seq <= rec.LastDeliveredSeq {
		return nil
	}
	rec.LastDeliveredSeq = seq
	rec.UpdatedAt = time.Now().UTC()
	return m.store.SaveConversation(rec)
}

// ConversationsForSession returns all conversations currently
// attached to sessionID. Used by the event forwarder to fan out.
func (m *SessionManager) ConversationsForSession(sessionID string) []*ConversationState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*ConversationState, 0)
	for _, rec := range m.cache {
		if rec.AttachedSessionID == sessionID {
			out = append(out, rec.clone())
		}
	}
	return out
}

// AttachedSessions returns a deduplicated list of session IDs the bot
// currently tracks. Used at startup to resubscribe on restart.
func (m *SessionManager) AttachedSessions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]struct{})
	for _, rec := range m.cache {
		if rec.AttachedSessionID != "" {
			seen[rec.AttachedSessionID] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	return out
}
