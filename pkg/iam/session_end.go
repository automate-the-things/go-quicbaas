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
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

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

// SessionEndRefusedError reports a session record, or the access token of a
// sign-out, that is not the caller's. Nothing is ended. SessionID is the id the
// caller asked for; it is empty for a sign-out, where no claim of the refused
// token is shown.
type SessionEndRefusedError struct {
	SessionID string
}

func (e *SessionEndRefusedError) Error() string {
	if e.SessionID == "" {
		return "iam: the access token is not the caller's"
	}
	return "iam: session belongs to another account: " + e.SessionID
}

// SessionEndAmbiguousError reports a session that cannot be told apart from
// another login of the account, because token records from before they named
// their renewal chain are still live. Either the session's access token names no
// chain while the account has a live refresh token that names no session, or the
// session has a chain while the account has a live access token that names none
// and that no refresh token accounts for. The two may be one login, so ending
// one alone could leave a token of the session working. Nothing is ended. The
// second case ends by itself when those access tokens expire.
type SessionEndAmbiguousError struct {
	SessionID string
}

func (e *SessionEndAmbiguousError) Error() string {
	return "iam: session " + e.SessionID + " cannot be told apart from another login of the account; ending all sessions ends it"
}

// SessionEndError reports a step of ending a session that failed: a token
// that could not be listed or revoked, a record that could not be read or
// deleted, or tokens still live after the last pass.
type SessionEndError struct {
	// Op is the step: "list", "check", "revoke", "passes", "find",
	// "list_records" or "delete".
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

// SessionCaller is the verified caller of a sign-out. It comes from the
// authentication of the request, never from the access token to sign out.
type SessionCaller struct {
	// TenantID is the caller's tenant.
	TenantID string
	// UserID is the caller's account; zero for a caller that is no account.
	UserID uint64
	// Credential is the access token the request was authenticated with, or
	// empty when it was authenticated in another way. Only a bearer that names
	// no account is compared with it.
	Credential string
	// RequestToken is the bearer token the request presented, or empty. It
	// decides only the order in which tokens are ended, never what the caller
	// may end, so it may be a value nobody verified.
	RequestToken string
}

// owns reports whether the caller may sign out bearer, whose verified claims
// are given. An account may end any session of its own. A bearer that names no
// account belongs to the caller only when the request was authenticated with
// that very token.
func (c SessionCaller) owns(bearer string, claims *Claims) bool {
	if claims.UserID == 0 {
		return c.Credential != "" && subtle.ConstantTimeCompare([]byte(c.Credential), []byte(bearer)) == 1
	}
	return claims.UserID == c.UserID && claims.TenantID == c.TenantID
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

// sessionTokens recognises the tokens of one session: those that carry its
// session id, and those of its renewal chains. A login whose refresh token
// carries no session id shows a new id on every renewal, so the id leads to an
// access token, that token's record to the chain, and the chain to the rest.
type sessionTokens struct {
	tenantID string
	uid      uint64
	// raw is the session id without the tenant prefix.
	raw    string
	chains map[string]struct{}
}

func newSessionTokens(tenantID string, uid uint64, raw string) *sessionTokens {
	return &sessionTokens{tenantID: tenantID, uid: uid, raw: raw, chains: make(map[string]struct{})}
}

func (s *sessionTokens) hasID(token *Token) bool {
	return rawSessionID(s.tenantID, tokenSessionID(token)) == s.raw
}

// collect adds the chains named by the listed tokens that carry the session
// id, revoked ones too. A chain found once stays, so a record that is gone
// from a later listing does not lose the rest of its session.
func (s *sessionTokens) collect(tokens []*Token) {
	for _, token := range tokens {
		if tokenOwnedBy(token, s.tenantID, s.uid) && token.RenewalChain != "" && s.hasID(token) {
			s.chains[token.RenewalChain] = struct{}{}
		}
	}
}

// has reports whether token belongs to the session. A chain is named after
// its first refresh token, whose own record does not name it.
func (s *sessionTokens) has(token *Token) bool {
	if s.hasID(token) {
		return true
	}
	if _, ok := s.chains[token.RenewalChain]; ok {
		return true
	}
	_, ok := s.chains[token.JTI]
	return ok
}

// checkUnambiguous fails with SessionEndAmbiguousError when a live token of the
// account may belong to the session and cannot be told apart from another
// login's. A session whose refresh token carries its id is never ambiguous:
// each renewal keeps the id. See ambiguousWith for the other ones.
//
// A renewal stores the successor before it spends the presented token. So a
// token that the listing shows as live and the store calls revoked may have a
// successor that the listing missed, and the tokens are listed again. Such a
// token is settled after that. The session is clear only after a listing that
// found nothing new and was not the first; after sessionEndMaxPasses listings
// that each found something new it is taken as ambiguous.
func (s *sessionTokens) checkUnambiguous(ctx context.Context, storage TokenStorage, sessionID string) error {
	settled := make(map[string]struct{})
	for pass := 1; pass <= sessionEndMaxPasses; pass++ {
		tokens, err := storage.ListTokensByOwner(ctx, s.tenantID, s.uid)
		if err != nil {
			return &SessionEndError{Op: "list", Cause: err}
		}
		s.collect(tokens)
		candidates, ownRefresh := s.ambiguousWith(tokens)
		if ownRefresh {
			return nil
		}
		again := false
		for _, token := range candidates {
			if _, ok := settled[token.JTI]; ok {
				continue
			}
			revoked, err := storage.IsTokenRevoked(ctx, token.JTI)
			if err != nil {
				return &SessionEndError{Op: "check", ID: token.JTI, Cause: err}
			}
			if !revoked {
				return &SessionEndAmbiguousError{SessionID: sessionID}
			}
			settled[token.JTI] = struct{}{}
			again = true
		}
		if !again && pass > 1 {
			return nil
		}
	}
	return &SessionEndAmbiguousError{SessionID: sessionID}
}

// ambiguousWith returns the tokens that the listing shows as live and that may
// belong to the session although nothing says so. ownRefresh reports a refresh
// token that carries the session id; then there are none. They are:
//
//   - the refresh tokens that name no session, when an access token of the
//     session names no chain. A chain does not tell such a refresh token apart:
//     it starts with the first renewal that records one, so a login from before
//     has one too, and the session ids its access tokens carry are new on every
//     renewal and prove no other login;
//   - the access tokens that name no chain and whose session id no refresh
//     token carries, when the session has a chain: it may have been renewed or
//     logged in before its chain was stored, with such an access token.
func (s *sessionTokens) ambiguousWith(tokens []*Token) (candidates []*Token, ownRefresh bool) {
	unlinked := false
	renewable := make(map[string]struct{})
	for _, token := range tokens {
		if !tokenOwnedBy(token, s.tenantID, s.uid) {
			continue
		}
		isRefresh := token.TokenType == TokenTypeRefresh
		if s.hasID(token) {
			if isRefresh {
				return nil, true
			}
			unlinked = unlinked || token.RenewalChain == ""
		}
		if id := tokenSessionID(token); isRefresh && id != "" {
			renewable[id] = struct{}{}
		}
	}
	for _, token := range tokens {
		if !tokenOwnedBy(token, s.tenantID, s.uid) || token.Revoked || !time.Now().Before(token.Expires) {
			continue
		}
		id := tokenSessionID(token)
		if token.TokenType == TokenTypeRefresh {
			if unlinked && id == "" {
				candidates = append(candidates, token)
			}
			continue
		}
		if _, ok := renewable[id]; !ok && len(s.chains) > 0 && token.RenewalChain == "" && !s.hasID(token) {
			candidates = append(candidates, token)
		}
	}
	return candidates, false
}

// EndSession ends one session of account uid in tenantID: every token minted
// for it, then its record. sessionID may be the raw id a token carries or the
// tenant-encoded id the record is stored under. A record of another account
// or tenant is refused with SessionEndRefusedError. A session with no record
// is the caller's when a token of the caller in the tenant carries the id (a
// revoked one too, so a repeated call succeeds); otherwise the answer is
// SessionEndNotFoundError. A session whose refresh token cannot be told from
// another login's is refused with SessionEndAmbiguousError.
func (e *SessionEnder) EndSession(ctx context.Context, tenantID string, uid uint64, sessionID string) error {
	return e.endSession(ctx, tenantID, uid, sessionID, "", "")
}

// endSession is EndSession for a sign-out of the access token bearerJTI by a
// request that the access token requestJTI of the same account authenticated;
// "" names none. The two are ended last, after the other tokens and the record
// and in this order, so every earlier failure leaves both valid. requestJTI is
// ended only when it belongs to the session.
func (e *SessionEnder) endSession(ctx context.Context, tenantID string, uid uint64, sessionID, bearerJTI, requestJTI string) error {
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
	session := newSessionTokens(tenantID, uid, raw)
	if err := session.checkUnambiguous(ctx, storage, sessionID); err != nil {
		return err
	}
	requestInSession := false
	match := func(token *Token) bool {
		if !session.has(token) {
			return false
		}
		if requestJTI != "" && token.JTI == requestJTI {
			requestInSession = true
			return false
		}
		return true
	}
	if _, err := endSessionTokens(ctx, storage, session, bearerJTI, match); err != nil {
		return err
	}
	if record != nil {
		if err := e.deleteRecord(ctx, record.ID); err != nil {
			return err
		}
	}
	last := make([]string, 0, 2)
	if bearerJTI != "" {
		last = append(last, bearerJTI)
	}
	if requestInSession {
		last = append(last, requestJTI)
	}
	for _, jti := range last {
		if _, err := endToken(ctx, storage, nil, &Token{JTI: jti, TokenType: TokenTypeAccess}); err != nil {
			return err
		}
	}
	return nil
}

// EndBearerSession signs out the login behind bearer, an access token of
// caller: it ends the bearer's session with every access and refresh token
// minted for it. The session comes from the bearer's verified claims. A bearer
// of another account or another tenant is refused with SessionEndRefusedError
// before anything is revoked, and so is one that names no account, such as a
// service token, unless the request was authenticated with that very token. A
// bearer that names no account or no session has no session, and only the token
// itself is revoked.
//
// The bearer is ended after every other token of the session is ended, a further
// look found no new one, and the record is gone. When the request was
// authenticated with another access token of the same session, the caller's
// RequestToken, that one is ended after the bearer, last of all. So a sign-out
// that fails before leaves both valid, and the client can repeat the call. A
// RequestToken that does not validate, or is of another account or session, is
// ignored; when the store cannot tell whether it is valid the call fails before
// anything is ended.
//
// When the session cannot be told apart from another login of the account,
// SessionEndAmbiguousError is returned and nothing is revoked: the client ends
// all sessions instead, and needs the bearer for that call. A bearer that names
// an account and a session but no tenant is revoked and SessionEndInputError is
// returned, because its session cannot be looked up. A bearer that does not validate
// and a failing store are returned as errors, and an ender that can end nothing
// refuses with SessionEndUnavailableError before it revokes the bearer.
func (e *SessionEnder) EndBearerSession(ctx context.Context, caller SessionCaller, bearer string) error {
	if _, err := e.tokenStorage(); err != nil {
		return err
	}
	claims, err := e.provider.ValidateAccessToken(ctx, bearer)
	if err != nil {
		return err
	}
	if !caller.owns(bearer, claims) {
		return &SessionEndRefusedError{}
	}
	if claims.TenantID != "" {
		ctx = withTokenTenant(ctx, claims.TenantID)
	}
	if claims.UserID == 0 || claims.SessionID == "" {
		return e.revokeBearer(ctx, bearer, claims)
	}
	requestJTI, err := e.requestTokenJTI(ctx, caller, bearer, claims)
	if err != nil {
		return err
	}
	err = e.endSession(ctx, claims.TenantID, claims.UserID, claims.SessionID, claims.JTI, requestJTI)
	var input *SessionEndInputError
	if errors.As(err, &input) {
		return errors.Join(err, e.revokeBearer(ctx, bearer, claims))
	}
	return err
}

// requestTokenJTI returns the id of caller's RequestToken when it is a valid
// access token of the account of bearer, whose claims are given, and is not
// bearer itself; otherwise "".
func (e *SessionEnder) requestTokenJTI(ctx context.Context, caller SessionCaller, bearer string, claims *Claims) (string, error) {
	if caller.RequestToken == "" || caller.RequestToken == bearer {
		return "", nil
	}
	request, err := e.provider.ValidateAccessToken(ctx, caller.RequestToken)
	if err != nil {
		var check *TokenRevocationCheckError
		if errors.As(err, &check) {
			return "", err
		}
		return "", nil
	}
	if request.UserID != claims.UserID || request.TenantID != claims.TenantID || request.JTI == claims.JTI {
		return "", nil
	}
	return request.JTI, nil
}

func (e *SessionEnder) revokeBearer(ctx context.Context, bearer string, claims *Claims) error {
	if err := e.provider.RevokeSessionToken(ctx, bearer); err != nil {
		return &SessionEndError{Op: "revoke", ID: claims.JTI, Cause: err}
	}
	return nil
}

// EndUserSessions ends every session of account uid in tenantID: all its
// tokens through RevokeSubjectCredentials, whose generation fence refuses a
// refresh in flight, then all its records. It returns how many tokens and
// records it ended. If a token could not be ended the records stay. After a
// failure behind the fence every earlier token of the account is refused: the
// caller signs in again and repeats the call, which ends what was left.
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
// as EndSession, and is refused as ambiguous like there. It returns how many
// tokens and records it ended.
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
	kept := newSessionTokens(tenantID, uid, keep)
	if err := kept.checkUnambiguous(ctx, storage, keepSessionID); err != nil {
		return 0, err
	}
	count, err := endSessionTokens(ctx, storage, kept, "", func(token *Token) bool { return !kept.has(token) })
	if err != nil {
		return count, err
	}
	deleted, err := e.deleteRecords(ctx, tenantID, uid, func(id string) bool { return rawSessionID(tenantID, id) != keep })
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

// endSessionTokens revokes the live tokens of session's account that match
// selects, and returns how many it revoked. match decides by session, whose
// renewal chains are collected from every listing before it is asked.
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
// it loses, the store says whether the token is revoked. If it is, the refresh
// spent it first, so its successor is already stored and the next pass finds
// it. If it is not, the store cannot revoke the record conditionally, as with
// one still under the retired global key; no refresh can spend such a record
// either, so RevokeToken ends it.
//
// A pass ends its refresh tokens before its access tokens. bearerJTI names the
// access token of the session that authorized the call, or is "". A pass leaves
// that token out and does not count it, so the caller of this function can end
// it after everything else, and a call that fails can be repeated with it.
//
// The listing may go on showing a token as not revoked after it was: the row
// under the retired global key stays as it was written. So a token the store
// calls revoked is not live, whatever the listing shows. The first time a
// revoked token turns up this way it may have been spent after the listing,
// which takes one more pass to find the successor; after that it is settled.
//
// A listing is no snapshot, so one empty pass proves nothing: the call stops
// only after a pass that found nothing live and was not the first. Every token
// of a pass is tried and the errors are joined; a pass with an error ends the
// call with it. After sessionEndMaxPasses passes that still find live tokens
// it fails.
func endSessionTokens(ctx context.Context, storage TokenStorage, session *sessionTokens, bearerJTI string, match func(token *Token) bool) (int, error) {
	// A store without a conditional revocation answers nil and an error;
	// RevokeToken is used then.
	revokeIfLive, _ := conditionalRevocation(storage)
	settled := make(map[string]struct{})
	count := 0
	for pass := 1; pass <= sessionEndMaxPasses; pass++ {
		tokens, err := storage.ListTokensByOwner(ctx, session.tenantID, session.uid)
		if err != nil {
			return count, &SessionEndError{Op: "list", Cause: err}
		}
		session.collect(tokens)
		again := false
		var errs []error
		for _, token := range tokenEndOrder(tokens) {
			if !tokenOwnedBy(token, session.tenantID, session.uid) || token.Revoked || !match(token) {
				continue
			}
			if bearerJTI != "" && token.JTI == bearerJTI {
				continue
			}
			outcome, err := endToken(ctx, storage, revokeIfLive, token)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if outcome == tokenAlreadyRevoked {
				if _, ok := settled[token.JTI]; ok {
					continue
				}
			}
			again = true
			if outcome == tokenGone {
				continue
			}
			settled[token.JTI] = struct{}{}
			if outcome == tokenEnded {
				count++
			}
		}
		if len(errs) > 0 {
			return count, errors.Join(errs...)
		}
		if !again && pass > 1 {
			return count, nil
		}
	}
	return count, &SessionEndError{Op: "passes", Cause: fmt.Errorf("tokens still live after %d passes", sessionEndMaxPasses)}
}

// tokenEndOrder returns tokens in the order a pass ends them: the refresh
// tokens, then the access tokens. Each kind keeps the order it was listed in.
func tokenEndOrder(tokens []*Token) []*Token {
	ordered := make([]*Token, 0, len(tokens))
	for _, refresh := range []bool{true, false} {
		for _, token := range tokens {
			if token != nil && (token.TokenType == TokenTypeRefresh) == refresh {
				ordered = append(ordered, token)
			}
		}
	}
	return ordered
}

// tokenEndOutcome is what endToken found.
type tokenEndOutcome int

const (
	// tokenEnded: this call revoked the token.
	tokenEnded tokenEndOutcome = iota
	// tokenAlreadyRevoked: the token was revoked before.
	tokenAlreadyRevoked
	// tokenGone: the refresh token's record was deleted after the listing.
	tokenGone
)

// endToken revokes one token that a listing showed as not revoked. See
// endSessionTokens for the order of the steps.
func endToken(ctx context.Context, storage TokenStorage, revokeIfLive func(ctx context.Context, jti string) (bool, error), token *Token) (tokenEndOutcome, error) {
	conditional := token.TokenType == TokenTypeRefresh && revokeIfLive != nil
	if conditional {
		won, err := revokeIfLive(ctx, token.JTI)
		if err != nil {
			return 0, &SessionEndError{Op: "revoke", ID: token.JTI, Cause: err}
		}
		if won {
			return tokenEnded, nil
		}
	}
	revoked, err := storage.IsTokenRevoked(ctx, token.JTI)
	if err != nil {
		return 0, &SessionEndError{Op: "check", ID: token.JTI, Cause: err}
	}
	if revoked {
		return tokenAlreadyRevoked, nil
	}
	if err := storage.RevokeToken(ctx, token.JTI); err != nil {
		if conditional && dberrors.IsNotFound(err) {
			return tokenGone, nil
		}
		return 0, &SessionEndError{Op: "revoke", ID: token.JTI, Cause: err}
	}
	return tokenEnded, nil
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

// sessionIDLister is a SessionStorage that lists the ids of every stored
// session record of an account, expired ones too, which GetSessionsByUser
// leaves out.
type sessionIDLister interface {
	ListSessionIDsByUser(ctx context.Context, tenantID string, userID uint64) ([]string, error)
}

var (
	_ sessionIDLister = (*MemorySessionStorage)(nil)
	_ sessionIDLister = (*BackendSessionStorage)(nil)
)

// sessionStorageRecords reads and deletes session records in a
// SessionStorage.
type sessionStorageRecords struct{ s SessionStorage }

// SessionStorageRecords returns the SessionRecords of a SessionStorage. The
// records of an account are listed with ListSessionIDsByUser when the store has
// it, as both stores of this package do. Another store falls back to
// GetSessionsByUser, which may leave out expired records; those then stay.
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
	if lister, ok := r.s.(sessionIDLister); ok {
		return lister.ListSessionIDsByUser(ctx, tenantID, uid)
	}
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
