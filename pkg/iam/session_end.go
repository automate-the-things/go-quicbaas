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
	"errors"
	"fmt"
	"strings"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// sessionEndMaxPasses bounds the token passes of one EndSession or
// EndOtherSessions call. See endSessionTokens.
const sessionEndMaxPasses = 8

// SessionRecord is what ending a session needs to know of a stored session
// record: the id it is stored under and its owner.
type SessionRecord struct {
	ID       string
	TenantID string
	UserID   uint64
}

// SessionRecords is the part of a session record store that ending a session
// uses. FindSession answers (nil, nil) when no record has the id;
// DeleteSession of a record that is already gone may answer a not-found
// error, which SessionEnder reads as success.
type SessionRecords interface {
	FindSession(ctx context.Context, sessionID string) (*SessionRecord, error)
	ListSessionIDs(ctx context.Context, tenantID string, uid uint64) ([]string, error)
	DeleteSession(ctx context.Context, sessionID string) error
}

// SessionEndInputError reports a call that named no tenant, no account or no
// session. A session id that is only the tenant prefix names no session.
type SessionEndInputError struct {
	// Field is the missing input.
	Field string
}

func (e *SessionEndInputError) Error() string {
	return "iam: ending a session requires " + e.Field
}

// SessionEndUnavailableError reports a SessionEnder built without a token
// provider or without session records: it can end nothing, so it refuses.
type SessionEndUnavailableError struct{}

func (e *SessionEndUnavailableError) Error() string {
	return "iam: session ending is not available"
}

// SessionEndNotFoundError reports a session id that names neither a record
// nor a token of the caller. It unwraps to ErrSessionNotFound.
type SessionEndNotFoundError struct {
	SessionID string
}

func (e *SessionEndNotFoundError) Error() string {
	return "iam: session not found: " + e.SessionID
}

// Unwrap returns ErrSessionNotFound, so the not-found class is recognised.
func (e *SessionEndNotFoundError) Unwrap() error {
	return ErrSessionNotFound
}

// SessionEndRefusedError reports a session record of another account or
// another tenant. Nothing is ended.
type SessionEndRefusedError struct {
	SessionID string
}

func (e *SessionEndRefusedError) Error() string {
	return "iam: session belongs to another account: " + e.SessionID
}

// SessionEndError reports a step of ending a session that failed: a token
// that could not be listed or revoked, a record that could not be read or
// deleted, or tokens still live after the last pass.
type SessionEndError struct {
	// Op is the step: "list", "revoke", "passes", "find", "list_records"
	// or "delete".
	Op string
	// ID names the token or record the step was for, when there is one.
	ID string
	// Cause is the underlying error.
	Cause error
}

func (e *SessionEndError) Error() string {
	if e.ID != "" {
		return fmt.Sprintf("iam: ending session: %s %s: %v", e.Op, e.ID, e.Cause)
	}
	return fmt.Sprintf("iam: ending session: %s: %v", e.Op, e.Cause)
}

func (e *SessionEndError) Unwrap() error {
	return e.Cause
}

// SessionEnder ends sessions of an account: the session records and every
// access and refresh token minted for them. A login keeps no session record,
// so deleting records alone leaves its tokens usable; every verb that ends a
// session goes through here.
type SessionEnder struct {
	provider *OIDCProvider
	records  SessionRecords
}

// NewSessionEnder returns a SessionEnder over provider's token store and the
// session records. A nil provider or records gives an ender whose every call
// fails with SessionEndUnavailableError.
func NewSessionEnder(provider *OIDCProvider, records SessionRecords) *SessionEnder {
	return &SessionEnder{provider: provider, records: records}
}

func (e *SessionEnder) tokenStorage() (TokenStorage, error) {
	if e == nil || e.provider == nil || e.records == nil || e.provider.tokenService == nil || e.provider.tokenService.storage == nil {
		return nil, &SessionEndUnavailableError{}
	}
	return e.provider.tokenService.storage, nil
}

func checkSessionEndScope(tenantID string, uid uint64) error {
	if tenantID == "" {
		return &SessionEndInputError{Field: "tenant_id"}
	}
	if uid == 0 {
		return &SessionEndInputError{Field: "uid"}
	}
	return nil
}

// rawSessionID removes tenantID's own prefix from a session id. Another
// tenant's prefix is left as it is, so such an id never matches a token of
// tenantID.
func rawSessionID(tenantID, sessionID string) string {
	return strings.TrimPrefix(sessionID, tenantID+tenantIDSeparator)
}

// tokenSessionID returns the session id a token carries.
func tokenSessionID(token *Token) string {
	if token.SessionID != "" {
		return token.SessionID
	}
	if token.Session != nil {
		return token.Session.SessionID
	}
	return ""
}

// EndSession ends one session of account uid in tenantID: every token minted
// for it, then its record. sessionID may be the raw id a token carries or the
// tenant-encoded id the record is stored under. A record of another account
// or tenant is refused with SessionEndRefusedError. A session with no record
// is the caller's when a token of the caller in the tenant carries the id (a
// revoked one too, so a repeated call succeeds); otherwise the answer is
// SessionEndNotFoundError.
func (e *SessionEnder) EndSession(ctx context.Context, tenantID string, uid uint64, sessionID string) error {
	storage, err := e.tokenStorage()
	if err != nil {
		return err
	}
	if err := checkSessionEndScope(tenantID, uid); err != nil {
		return err
	}
	raw := rawSessionID(tenantID, sessionID)
	if raw == "" {
		return &SessionEndInputError{Field: "session_id"}
	}
	ctx = withTokenTenant(ctx, tenantID)
	record, err := e.ownedSession(ctx, storage, tenantID, uid, sessionID)
	if err != nil {
		return err
	}
	if _, err := endSessionTokens(ctx, storage, tenantID, uid, func(sid string) bool {
		return rawSessionID(tenantID, sid) == raw
	}); err != nil {
		return err
	}
	if record != nil {
		if err := e.deleteRecord(ctx, record.ID); err != nil {
			return err
		}
	}
	return nil
}

// EndUserSessions ends every session of account uid in tenantID: all its
// tokens through RevokeSubjectCredentials, whose generation fence refuses a
// refresh in flight, then all its records. It returns how many tokens and
// records it ended. If a token could not be ended the records stay.
func (e *SessionEnder) EndUserSessions(ctx context.Context, tenantID string, uid uint64) (int, error) {
	if _, err := e.tokenStorage(); err != nil {
		return 0, err
	}
	if err := checkSessionEndScope(tenantID, uid); err != nil {
		return 0, err
	}
	ctx = withTokenTenant(ctx, tenantID)
	count, err := e.provider.RevokeSubjectCredentials(ctx, tenantID, uid)
	if err != nil {
		return count, err
	}
	deleted, err := e.deleteRecords(ctx, tenantID, uid, func(string) bool { return true })
	return count + deleted, err
}

// EndOtherSessions ends every session of account uid in tenantID except
// keepSessionID: their tokens, including tokens that carry no session id,
// then their records. The kept session must be the caller's by the same rule
// as EndSession. It returns how many tokens and records it ended.
func (e *SessionEnder) EndOtherSessions(ctx context.Context, tenantID string, uid uint64, keepSessionID string) (int, error) {
	storage, err := e.tokenStorage()
	if err != nil {
		return 0, err
	}
	if err := checkSessionEndScope(tenantID, uid); err != nil {
		return 0, err
	}
	keep := rawSessionID(tenantID, keepSessionID)
	if keep == "" {
		return 0, &SessionEndInputError{Field: "keep_session_id"}
	}
	ctx = withTokenTenant(ctx, tenantID)
	if _, err := e.ownedSession(ctx, storage, tenantID, uid, keepSessionID); err != nil {
		return 0, err
	}
	others := func(sid string) bool { return rawSessionID(tenantID, sid) != keep }
	count, err := endSessionTokens(ctx, storage, tenantID, uid, others)
	if err != nil {
		return count, err
	}
	deleted, err := e.deleteRecords(ctx, tenantID, uid, others)
	return count + deleted, err
}

// ownedSession decides whether sessionID is a session of account uid in
// tenantID. It returns the record when there is one. A store error is
// returned, never read as not found.
func (e *SessionEnder) ownedSession(ctx context.Context, storage TokenStorage, tenantID string, uid uint64, sessionID string) (*SessionRecord, error) {
	raw := rawSessionID(tenantID, sessionID)
	candidates := []string{encodeTenantID(tenantID, raw)}
	if sessionID != candidates[0] {
		candidates = append(candidates, sessionID)
	}
	for _, id := range candidates {
		record, err := e.records.FindSession(ctx, id)
		if err != nil {
			return nil, &SessionEndError{Op: "find", ID: id, Cause: err}
		}
		if record == nil {
			continue
		}
		if record.UserID != uid || record.TenantID != tenantID {
			return nil, &SessionEndRefusedError{SessionID: sessionID}
		}
		return record, nil
	}
	tokens, err := storage.ListTokensByOwner(ctx, tenantID, uid)
	if err != nil {
		return nil, &SessionEndError{Op: "list", Cause: err}
	}
	for _, token := range tokens {
		if tokenOwnedBy(token, tenantID, uid) && rawSessionID(tenantID, tokenSessionID(token)) == raw {
			return nil, nil
		}
	}
	return nil, &SessionEndNotFoundError{SessionID: sessionID}
}

// deleteRecords deletes the records of account uid in tenantID whose id
// match selects, and returns how many it deleted.
func (e *SessionEnder) deleteRecords(ctx context.Context, tenantID string, uid uint64, match func(string) bool) (int, error) {
	ids, err := e.records.ListSessionIDs(ctx, tenantID, uid)
	if err != nil {
		return 0, &SessionEndError{Op: "list_records", Cause: err}
	}
	count := 0
	var errs []error
	for _, id := range ids {
		if !match(id) {
			continue
		}
		if err := e.deleteRecord(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		}
		count++
	}
	return count, errors.Join(errs...)
}

func (e *SessionEnder) deleteRecord(ctx context.Context, id string) error {
	if err := e.records.DeleteSession(ctx, id); err != nil && !dberrors.IsNotFound(err) {
		return &SessionEndError{Op: "delete", ID: id, Cause: err}
	}
	return nil
}

// endSessionTokens revokes the live tokens of account uid in tenantID whose
// session id match selects, and returns how many it revoked.
//
// It cannot move the account's revocation generation on, as logging out
// everywhere does: the generation belongs to the account, so the kept
// sessions would end too. The fence is the order in which RefreshSession
// writes instead: it stores the renewed access token and the successor
// refresh token BEFORE it spends the presented refresh token by the
// conditional revocation. So the work goes in passes. A pass lists the
// account's tokens, selects the live ones of the sessions to end, revokes
// access tokens with RevokeToken and refresh tokens with the same
// conditional revocation (RevokeToken when the store has none, since such a
// store refuses every refresh). When this call wins the conditional
// revocation, the refresh in flight loses and discards what it stored. When
// it loses, the refresh spent the token first, so its successor is already
// stored and the next pass finds it. A listing is no snapshot, so one empty
// pass proves nothing: the call stops only after a pass that found nothing
// live and was not the first. Every token of a pass is tried and the errors
// are joined; a pass with an error ends the call with it. After
// sessionEndMaxPasses passes that still find live tokens it fails.
func endSessionTokens(ctx context.Context, storage TokenStorage, tenantID string, uid uint64, match func(sid string) bool) (int, error) {
	// A store without a conditional revocation answers nil and an error;
	// RevokeToken is used then.
	revokeIfLive, _ := conditionalRevocation(storage)
	count := 0
	for pass := 1; pass <= sessionEndMaxPasses; pass++ {
		tokens, err := storage.ListTokensByOwner(ctx, tenantID, uid)
		if err != nil {
			return count, &SessionEndError{Op: "list", Cause: err}
		}
		live := 0
		var errs []error
		for _, token := range tokens {
			if !tokenOwnedBy(token, tenantID, uid) || token.Revoked || !match(tokenSessionID(token)) {
				continue
			}
			live++
			if token.TokenType == TokenTypeRefresh && revokeIfLive != nil {
				spent, err := revokeIfLive(ctx, token.JTI)
				if err != nil {
					errs = append(errs, &SessionEndError{Op: "revoke", ID: token.JTI, Cause: err})
					continue
				}
				if spent {
					count++
				}
				continue
			}
			if err := storage.RevokeToken(ctx, token.JTI); err != nil {
				errs = append(errs, &SessionEndError{Op: "revoke", ID: token.JTI, Cause: err})
				continue
			}
			count++
		}
		if len(errs) > 0 {
			return count, errors.Join(errs...)
		}
		if live == 0 && pass > 1 {
			return count, nil
		}
	}
	return count, &SessionEndError{Op: "passes", Cause: fmt.Errorf("tokens still live after %d passes", sessionEndMaxPasses)}
}

// sessionRecordManager is the part of a session manager that
// sessionManagerRecords uses. SessionManager has it, and so has every
// narrower session manager a transport holds.
type sessionRecordManager interface {
	Lookup(ctx context.Context, sessionID string) (*SessionExt, error)
	ListAll(ctx context.Context, userID uint64, tenantID string) ([]*SessionExt, error)
	Revoke(ctx context.Context, sessionID string) error
}

// sessionManagerRecords reads and deletes session records through a
// session manager. It reads with Lookup and ListAll, not with Get and List:
// Get deletes an expired record before its owner is checked, and List leaves
// out the idle and expired ones.
type sessionManagerRecords struct{ m sessionRecordManager }

// SessionManagerRecords returns the SessionRecords of a session manager.
func SessionManagerRecords(m sessionRecordManager) SessionRecords {
	if m == nil {
		return nil
	}
	return sessionManagerRecords{m: m}
}

func (r sessionManagerRecords) FindSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	session, err := r.m.Lookup(ctx, sessionID)
	switch {
	case err != nil && (dberrors.IsNotFound(err) || IsSessionExpired(err)):
		return nil, nil
	case err != nil:
		return nil, err
	case session == nil:
		return nil, nil
	}
	return &SessionRecord{ID: session.ID, TenantID: session.TenantID, UserID: session.UserID}, nil
}

func (r sessionManagerRecords) ListSessionIDs(ctx context.Context, tenantID string, uid uint64) ([]string, error) {
	sessions, err := r.m.ListAll(ctx, uid, tenantID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session != nil {
			ids = append(ids, session.ID)
		}
	}
	return ids, nil
}

func (r sessionManagerRecords) DeleteSession(ctx context.Context, sessionID string) error {
	return r.m.Revoke(ctx, sessionID)
}

// sessionStorageRecords reads and deletes session records in a
// SessionStorage.
type sessionStorageRecords struct{ s SessionStorage }

// SessionStorageRecords returns the SessionRecords of a SessionStorage.
func SessionStorageRecords(s SessionStorage) SessionRecords {
	if s == nil {
		return nil
	}
	return sessionStorageRecords{s: s}
}

func (r sessionStorageRecords) FindSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	session, err := r.s.GetSession(ctx, sessionID)
	switch {
	case err != nil && dberrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case session == nil:
		return nil, nil
	}
	return &SessionRecord{ID: session.ID, TenantID: session.TenantID, UserID: session.UserID}, nil
}

func (r sessionStorageRecords) ListSessionIDs(ctx context.Context, tenantID string, uid uint64) ([]string, error) {
	sessions, err := r.s.GetSessionsByUser(ctx, tenantID, uid)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session != nil {
			ids = append(ids, session.ID)
		}
	}
	return ids, nil
}

func (r sessionStorageRecords) DeleteSession(ctx context.Context, sessionID string) error {
	return r.s.DeleteSession(ctx, sessionID)
}
