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
	"cmp"
	"context"
	"slices"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// sessionAuthMethodKey is the metadata key of a session's login method.
const sessionAuthMethodKey = "auth_method"

// SessionListRecords is the part of a session record store that listing
// sessions uses. ActiveSessions leaves out idle and expired records.
// SessionByID answers a record as it is stored, an expired one too, and
// (nil, nil) when no record has the id.
type SessionListRecords interface {
	ActiveSessions(ctx context.Context, tenantID string, uid uint64) ([]*SessionExt, error)
	SessionByID(ctx context.Context, sessionID string) (*SessionExt, error)
}

// SessionListInputError reports a call that named no tenant, no account or no
// session.
type SessionListInputError struct {
	// Field is the missing input.
	Field string
}

func (e *SessionListInputError) Error() string {
	return "iam: reading sessions requires " + e.Field
}

// SessionListUnavailableError reports a SessionLister built without a token
// provider or without session records. A list without either would be short, so
// it refuses.
type SessionListUnavailableError struct{}

func (e *SessionListUnavailableError) Error() string {
	return "iam: session listing is not available"
}

// SessionListError reports a step of reading sessions that failed.
type SessionListError struct {
	// Op is the step: "list_records", "find", "list", "generation" or
	// "check".
	Op string
	// Cause is the underlying error.
	Cause error
}

func (e *SessionListError) Error() string {
	return "iam: reading sessions: " + e.Op + ": " + e.Cause.Error()
}

func (e *SessionListError) Unwrap() error {
	return e.Cause
}

// SessionLister reads the sessions of an account: its session records, and the
// logins that keep none and are known by their tokens alone.
type SessionLister struct {
	provider *OIDCProvider
	records  SessionListRecords
}

// NewSessionLister returns a SessionLister over provider's token store and the
// session records. A nil provider or records gives a lister whose every call
// fails with SessionListUnavailableError.
func NewSessionLister(provider *OIDCProvider, records SessionListRecords) *SessionLister {
	return &SessionLister{provider: provider, records: records}
}

func (l *SessionLister) tokenStorage(tenantID string, uid uint64) (TokenStorage, error) {
	if l == nil || l.provider == nil || l.records == nil || l.provider.tokenService == nil || l.provider.tokenService.storage == nil {
		return nil, &SessionListUnavailableError{}
	}
	if tenantID == "" {
		return nil, &SessionListInputError{Field: "tenant_id"}
	}
	if uid == 0 {
		return nil, &SessionListInputError{Field: "uid"}
	}
	return l.provider.tokenService.storage, nil
}

// ListSessions returns the sessions of account uid in tenantID, newest first:
// its active session records, and one entry for each login that has a live
// token and no active record. The id of such an entry is one
// SessionEnder.EndSession takes. A login whose live tokens carry no session id
// has no id to end it by and is left out. A store that fails is an error, never
// a short list.
func (l *SessionLister) ListSessions(ctx context.Context, tenantID string, uid uint64) ([]*SessionExt, error) {
	storage, err := l.tokenStorage(tenantID, uid)
	if err != nil {
		return nil, err
	}
	ctx = withTokenTenant(ctx, tenantID)
	records, err := l.records.ActiveSessions(ctx, tenantID, uid)
	if err != nil {
		return nil, &SessionListError{Op: "list_records", Cause: err}
	}
	tokens, err := ownedTokens(ctx, storage, tenantID, uid)
	if err != nil {
		return nil, err
	}
	sessions := make([]*SessionExt, 0, len(records))
	grouped := make(map[string]struct{})
	for _, record := range records {
		if record == nil || record.UserID != uid || record.TenantID != tenantID {
			continue
		}
		sessions = append(sessions, record)
		groupLogin(tenantID, uid, rawSessionID(tenantID, record.ID), tokens, grouped)
	}
	live, err := l.liveTokens(ctx, storage, tenantID, uid, tokens, grouped)
	if err != nil {
		return nil, err
	}
	for _, token := range live {
		id := rawSessionID(tenantID, tokenSessionID(token))
		if _, ok := grouped[token.JTI]; ok || id == "" {
			continue
		}
		login := groupLogin(tenantID, uid, id, tokens, grouped)
		sessions = append(sessions, loginSessionEntry(tenantID, uid, id, login, live))
	}
	slices.SortStableFunc(sessions, func(a, b *SessionExt) int {
		if c := b.Created.Compare(a.Created); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return sessions, nil
}

// GetSession returns one session of account uid in tenantID. sessionID may be
// the raw id a token carries or the tenant-encoded id of a record, as in
// SessionEnder.EndSession, so every id ListSessions shows can be read. A record
// of another account or tenant is refused with SessionEndRefusedError. An
// expired record with no live login answers ErrSessionExpired, and an id that
// names neither answers SessionEndNotFoundError.
func (l *SessionLister) GetSession(ctx context.Context, tenantID string, uid uint64, sessionID string) (*SessionExt, error) {
	storage, err := l.tokenStorage(tenantID, uid)
	if err != nil {
		return nil, err
	}
	raw := rawSessionID(tenantID, sessionID)
	if raw == "" {
		return nil, &SessionListInputError{Field: "session_id"}
	}
	ctx = withTokenTenant(ctx, tenantID)
	record, err := l.findRecord(ctx, tenantID, uid, sessionID)
	if err != nil {
		return nil, err
	}
	if record != nil && !record.IsExpired() {
		return record, nil
	}
	tokens, err := ownedTokens(ctx, storage, tenantID, uid)
	if err != nil {
		return nil, err
	}
	login := groupLogin(tenantID, uid, raw, tokens, make(map[string]struct{}))
	live, err := l.liveTokens(ctx, storage, tenantID, uid, login, nil)
	if err != nil {
		return nil, err
	}
	if len(live) > 0 {
		return loginSessionEntry(tenantID, uid, raw, login, live), nil
	}
	if record != nil {
		return nil, ErrSessionExpired
	}
	return nil, &SessionEndNotFoundError{SessionID: sessionID}
}

// findRecord looks sessionID up as it was given and then encoded, and returns
// the record of account uid. A record of another account or tenant is refused
// when the account has none.
func (l *SessionLister) findRecord(ctx context.Context, tenantID string, uid uint64, sessionID string) (*SessionExt, error) {
	candidates := []string{sessionID}
	if encoded := encodeTenantID(tenantID, rawSessionID(tenantID, sessionID)); encoded != sessionID {
		candidates = append(candidates, encoded)
	}
	refused := false
	for _, id := range candidates {
		record, err := l.records.SessionByID(ctx, id)
		if err != nil {
			return nil, &SessionListError{Op: "find", Cause: err}
		}
		if record == nil {
			continue
		}
		if record.UserID == uid && record.TenantID == tenantID {
			return record, nil
		}
		refused = true
	}
	if refused {
		return nil, &SessionEndRefusedError{SessionID: sessionID}
	}
	return nil, nil
}

// ownedTokens lists the access and refresh tokens of account uid in tenantID,
// revoked and expired ones too: they still tell which tokens are one login.
func ownedTokens(ctx context.Context, storage TokenStorage, tenantID string, uid uint64) ([]*Token, error) {
	listed, err := storage.ListTokensByOwner(ctx, tenantID, uid)
	if err != nil {
		return nil, &SessionListError{Op: "list", Cause: err}
	}
	tokens := make([]*Token, 0, len(listed))
	for _, token := range listed {
		if tokenOwnedBy(token, tenantID, uid) && (token.TokenType == TokenTypeAccess || token.TokenType == TokenTypeRefresh) {
			tokens = append(tokens, token)
		}
	}
	return tokens, nil
}

// groupLogin returns the tokens that ending session raw would end, and adds
// them to grouped.
func groupLogin(tenantID string, uid uint64, raw string, tokens []*Token, grouped map[string]struct{}) []*Token {
	session := newSessionTokens(tenantID, uid, raw)
	session.collect(tokens)
	var login []*Token
	for _, token := range tokens {
		if session.has(token) {
			login = append(login, token)
			grouped[token.JTI] = struct{}{}
		}
	}
	return login
}

// liveTokens returns the tokens of account uid in tenantID that are neither
// expired nor revoked and not in skip: the access tokens, then the refresh
// tokens, each newest first. A listing may still show a revoked token as not
// revoked, so the store is asked for each one, as the validation of a token
// does. A token older than the account's revocation generation is refused by
// validation although it is not revoked, so it is left out too. The generation
// is read once, after the tokens were listed.
func (l *SessionLister) liveTokens(ctx context.Context, storage TokenStorage, tenantID string, uid uint64, tokens []*Token, skip map[string]struct{}) ([]*Token, error) {
	generation, err := l.provider.tokenService.currentRevocationGeneration(ctx, tenantID, uid)
	if err != nil {
		return nil, &SessionListError{Op: "generation", Cause: err}
	}
	now := time.Now()
	var live []*Token
	for _, token := range tokens {
		if _, ok := skip[token.JTI]; ok || token.Revoked || !now.Before(token.Expires) || olderGeneration(token, generation) {
			continue
		}
		revoked, err := storage.IsTokenRevoked(ctx, token.JTI)
		if err != nil {
			return nil, &SessionListError{Op: "check", Cause: err}
		}
		if !revoked {
			live = append(live, token)
		}
	}
	slices.SortStableFunc(live, func(a, b *Token) int {
		if a.TokenType != b.TokenType {
			if a.TokenType == TokenTypeAccess {
				return -1
			}
			return 1
		}
		if c := b.Issued.Compare(a.Issued); c != 0 {
			return c
		}
		return cmp.Compare(a.JTI, b.JTI)
	})
	return live, nil
}

// loginSessionEntry describes a login without a record by its tokens. It was
// created when its first token was issued and last active when its newest one
// was; it expires with the last of its live tokens. live may hold tokens of
// other logins. No token, token id or hash goes into the entry.
func loginSessionEntry(tenantID string, uid uint64, id string, login, live []*Token) *SessionExt {
	entry := &SessionExt{ID: id, TenantID: tenantID, UserID: uid}
	isLive := make(map[string]struct{}, len(live))
	for _, token := range live {
		isLive[token.JTI] = struct{}{}
	}
	for _, token := range login {
		if entry.Created.IsZero() || token.Issued.Before(entry.Created) {
			entry.Created = token.Issued
		}
		if token.Issued.After(entry.LastActive) {
			entry.LastActive = token.Issued
		}
		if _, ok := isLive[token.JTI]; ok && token.Expires.After(entry.ExpiresAt) {
			entry.ExpiresAt = token.Expires
		}
		if token.Session == nil {
			continue
		}
		entry.MFAVerified = entry.MFAVerified || token.Session.MFAVerified
		if token.Session.AuthMethod != "" {
			entry.Metadata = map[string]string{sessionAuthMethodKey: token.Session.AuthMethod}
		}
	}
	return entry
}

// sessionListManager is the part of a session manager that listing uses.
type sessionListManager interface {
	Lookup(ctx context.Context, sessionID string) (*SessionExt, error)
	List(ctx context.Context, userID uint64, tenantID string) ([]*SessionExt, error)
}

type sessionManagerListRecords struct{ m sessionListManager }

// SessionManagerListRecords returns the SessionListRecords of a session
// manager.
func SessionManagerListRecords(m sessionListManager) SessionListRecords {
	if m == nil {
		return nil
	}
	return sessionManagerListRecords{m: m}
}

func (r sessionManagerListRecords) ActiveSessions(ctx context.Context, tenantID string, uid uint64) ([]*SessionExt, error) {
	return r.m.List(ctx, uid, tenantID)
}

// SessionByID reads with Lookup: Get deletes an expired record before its owner
// is checked. A manager that answers neither a record nor an error has told
// nothing of the owner, so the record is nobody's and is refused.
func (r sessionManagerListRecords) SessionByID(ctx context.Context, sessionID string) (*SessionExt, error) {
	session, err := r.m.Lookup(ctx, sessionID)
	switch {
	case err != nil && dberrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case session == nil:
		return &SessionExt{ID: sessionID}, nil
	}
	return session, nil
}

type sessionStorageListRecords struct{ s SessionStorage }

// SessionStorageListRecords returns the SessionListRecords of a
// SessionStorage.
func SessionStorageListRecords(s SessionStorage) SessionListRecords {
	if s == nil {
		return nil
	}
	return sessionStorageListRecords{s: s}
}

func (r sessionStorageListRecords) ActiveSessions(ctx context.Context, tenantID string, uid uint64) ([]*SessionExt, error) {
	stored, err := r.s.GetSessionsByUser(ctx, tenantID, uid)
	if err != nil {
		return nil, err
	}
	sessions := make([]*SessionExt, 0, len(stored))
	for _, session := range stored {
		if session != nil {
			sessions = append(sessions, storedSessionEntry(session))
		}
	}
	return sessions, nil
}

func (r sessionStorageListRecords) SessionByID(ctx context.Context, sessionID string) (*SessionExt, error) {
	session, err := r.s.GetSession(ctx, sessionID)
	switch {
	case err != nil && dberrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case session == nil:
		return nil, nil
	}
	return storedSessionEntry(session), nil
}

func storedSessionEntry(s *Session) *SessionExt {
	entry := &SessionExt{
		ID:          s.ID,
		UserID:      s.UserID,
		TenantID:    s.TenantID,
		MFAVerified: s.MFAVerified,
		IPAddress:   s.IPAddress,
		UserAgent:   s.UserAgent,
		Created:     s.Created,
		LastActive:  s.LastActivity,
		ExpiresAt:   s.Expires,
	}
	if s.AuthMethod != "" {
		entry.Metadata = map[string]string{sessionAuthMethodKey: s.AuthMethod}
	}
	return entry
}
