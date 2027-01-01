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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// fakeSessionRecords is a map of session records.
type fakeSessionRecords struct {
	mu        sync.Mutex
	records   map[string]*SessionRecord
	deleteErr error
}

func newFakeSessionRecords() *fakeSessionRecords {
	return &fakeSessionRecords{records: map[string]*SessionRecord{}}
}

func (f *fakeSessionRecords) add(id, tenantID string, uid uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[id] = &SessionRecord{ID: id, TenantID: tenantID, UserID: uid}
}

func (f *fakeSessionRecords) has(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.records[id]
	return ok
}

func (f *fakeSessionRecords) FindSession(_ context.Context, id string) (*SessionRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.records[id], nil
}

func (f *fakeSessionRecords) ListSessionIDs(_ context.Context, tenantID string, uid uint64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id, r := range f.records {
		if r.TenantID == tenantID && r.UserID == uid {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (f *fakeSessionRecords) DeleteSession(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.records[id]; !ok {
		return ErrSessionNotFound
	}
	delete(f.records, id)
	return nil
}

// endLogin makes one login of session sid: a refresh token, renewed once, so
// the session holds a live access token and a live refresh token.
func endLogin(t *testing.T, p *OIDCProvider, sid string) (string, string) {
	t.Helper()
	opts := loginSession()
	opts.Session.SessionID = sid
	value, _, err := p.IssueSessionRefresh(context.Background(), opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	tokens, err := p.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: value})
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	return tokens.AccessToken, tokens.RefreshToken
}

func requireEnded(t *testing.T, p *OIDCProvider, what, access, refresh string) {
	t.Helper()
	if access != "" {
		if _, err := p.ValidateAccessToken(context.Background(), access); err == nil {
			t.Fatalf("%s: the access token still validates", what)
		}
	}
	if refresh != "" {
		if _, err := p.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: refresh}); err == nil {
			t.Fatalf("%s: the refresh token still renews", what)
		}
	}
}

func requireLive(t *testing.T, p *OIDCProvider, what, access, refresh string) {
	t.Helper()
	if _, err := p.ValidateAccessToken(context.Background(), access); err != nil {
		t.Fatalf("%s: the access token no longer validates: %v", what, err)
	}
	if _, err := p.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: refresh}); err != nil {
		t.Fatalf("%s: the refresh token no longer renews: %v", what, err)
	}
}

func TestEndSession_EndsRecordAccessAndRefresh(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	ender := NewSessionEnder(provider, records)

	accessA, refreshA := endLogin(t, provider, "sid-a")
	accessB, refreshB := endLogin(t, provider, "sid-b")

	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-a"); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	requireEnded(t, provider, "ended session", accessA, refreshA)
	if records.has("acme.sid-a") {
		t.Fatal("the record of the ended session is still stored")
	}
	requireLive(t, provider, "the other session", accessB, refreshB)

	// Repeating the call succeeds: the revoked tokens still prove the session
	// was the caller's.
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "acme.sid-a"); err != nil {
		t.Fatalf("repeated EndSession: %v", err)
	}
}

func TestEndSession_BothIDFormsAndNoRecord(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ender := NewSessionEnder(provider, newFakeSessionRecords())

	accessA, refreshA := endLogin(t, provider, "sid-a")
	accessB, refreshB := endLogin(t, provider, "sid-b")
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "acme.sid-a"); err != nil {
		t.Fatalf("EndSession by the encoded id without a record: %v", err)
	}
	requireEnded(t, provider, "encoded id", accessA, refreshA)
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-b"); err != nil {
		t.Fatalf("EndSession by the raw id without a record: %v", err)
	}
	requireEnded(t, provider, "raw id", accessB, refreshB)

	var notFound *SessionEndNotFoundError
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-unknown"); !errors.As(err, &notFound) {
		t.Fatalf("unknown session: err = %v, want SessionEndNotFoundError", err)
	}
	// Another tenant's prefix is not removed, so it names no token here.
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "other.sid-b"); !errors.As(err, &notFound) {
		t.Fatalf("another tenant's prefix: err = %v, want SessionEndNotFoundError", err)
	}
}

func TestEndSession_AnotherAccountOrTenantRefused(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-other", "acme", refreshUserID+1)
	records.add("other.sid-x", "other", refreshUserID)
	ender := NewSessionEnder(provider, records)

	access, refresh := endLogin(t, provider, "sid-other")
	var refused *SessionEndRefusedError
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-other"); !errors.As(err, &refused) {
		t.Fatalf("another account's record: err = %v, want SessionEndRefusedError", err)
	}
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "other.sid-x"); !errors.As(err, &refused) {
		t.Fatalf("another tenant's record: err = %v, want SessionEndRefusedError", err)
	}
	if _, err := ender.EndOtherSessions(context.Background(), "acme", refreshUserID, "sid-other"); !errors.As(err, &refused) {
		t.Fatalf("keeping another account's record: err = %v, want SessionEndRefusedError", err)
	}
	if !records.has("acme.sid-other") || !records.has("other.sid-x") {
		t.Fatal("a refused call deleted a record")
	}
	requireLive(t, provider, "a refused call", access, refresh)
}

func TestEndUserSessions_OtherUsersGoOn(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	other := uint64(refreshUserID + 1)
	if err := memory.CreateUser(context.Background(), &User{ID: other, TenantID: "acme", Username: "user-43", Email: "user43@example.com", Lifecycle: LifecycleActive}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	records.add("acme.sid-o", "acme", other)
	ender := NewSessionEnder(provider, records)

	access, refresh := endLogin(t, provider, "sid-a")
	opts := loginSession()
	opts.Subject = "user-43"
	opts.Session.UserID = other
	opts.Session.SessionID = "sid-o"
	value, _, err := provider.IssueSessionRefresh(context.Background(), opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}

	count, err := ender.EndUserSessions(context.Background(), "acme", refreshUserID)
	if err != nil {
		t.Fatalf("EndUserSessions: %v", err)
	}
	if count < 3 {
		t.Fatalf("ended %d, want the access token, the refresh token and the record", count)
	}
	requireEnded(t, provider, "ended account", access, refresh)
	if records.has("acme.sid-a") {
		t.Fatal("the account's record is still stored")
	}
	if !records.has("acme.sid-o") {
		t.Fatal("another account's record was deleted")
	}
	renewed, err := provider.RefreshSession(context.Background(), SessionRefreshRequest{RefreshToken: value})
	if err != nil {
		t.Fatalf("another account's refresh token no longer renews: %v", err)
	}
	if _, err := provider.ValidateAccessToken(context.Background(), renewed.AccessToken); err != nil {
		t.Fatalf("another account's access token does not validate: %v", err)
	}
}

func TestEndUserSessions_RefreshInFlightIsRefused(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	ctx := context.Background()

	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	presented, err := memory.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	racing := &logoutDuringRefreshStorage{MemoryStorage: memory, armed: true, presented: presented.JTI}
	racing.logout = func(ctx context.Context) error {
		_, err := ender.EndUserSessions(ctx, "acme", refreshUserID)
		return err
	}
	provider.tokenService.storage = racing

	tokens, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}
	racing.mu.Lock()
	endErr, fired := racing.logoutErr, !racing.armed
	racing.mu.Unlock()
	if !fired || endErr != nil {
		t.Fatalf("EndUserSessions during the renewal: fired=%v err=%v", fired, endErr)
	}
	if err := racing.releaseHeld(withTokenTenant(ctx, "acme")); err != nil {
		t.Fatalf("release held revoke: %v", err)
	}
	requireEnded(t, provider, "renewal during EndUserSessions", tokens.AccessToken, tokens.RefreshToken)
}

type endMarker struct{}

// endDuringRefreshStorage runs an end of a session while a renewal of it is
// in flight, in one of two interleavings. With endFirst the end runs to
// completion when the renewal stores its new access token, so the end spends
// the presented refresh token first. Without it the end lists the tokens
// before the renewal stores anything new, and its conditional revocation of
// the presented refresh token waits until the renewal has spent it.
type endDuringRefreshStorage struct {
	*MemoryStorage

	endFirst  bool
	presented string
	end       func(ctx context.Context) error

	mu     sync.Mutex
	armed  bool
	listed chan struct{}
	spent  chan struct{}
	done   chan error
	onceL  sync.Once
	onceS  sync.Once
}

func isEndCall(ctx context.Context) bool { return ctx.Value(endMarker{}) != nil }

func (s *endDuringRefreshStorage) StoreToken(ctx context.Context, token *Token) error {
	s.mu.Lock()
	fire := s.armed && !isEndCall(ctx) && token != nil && token.TokenType == TokenTypeAccess
	if fire {
		s.armed = false
	}
	s.mu.Unlock()
	if fire {
		endCtx := context.WithValue(context.Background(), endMarker{}, true)
		go func() { s.done <- s.end(endCtx) }()
		if s.endFirst {
			err := <-s.done
			s.done <- err
		} else {
			<-s.listed
		}
	}
	return s.MemoryStorage.StoreToken(ctx, token)
}

func (s *endDuringRefreshStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*Token, error) {
	tokens, err := s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
	if isEndCall(ctx) {
		s.onceL.Do(func() { close(s.listed) })
	}
	return tokens, err
}

func (s *endDuringRefreshStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if isEndCall(ctx) {
		if !s.endFirst && jti == s.presented {
			<-s.spent
		}
		return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
	}
	spent, err := s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
	if jti == s.presented {
		s.onceS.Do(func() { close(s.spent) })
	}
	return spent, err
}

// raceEnd runs end during a renewal of session sid-a and checks that no
// token of sid-a works afterwards while session sid-b goes on.
func raceEnd(t *testing.T, endFirst bool, end func(*SessionEnder, context.Context) error) {
	t.Helper()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	ctx := context.Background()

	accessB, refreshB := endLogin(t, provider, "sid-b")
	opts := loginSession()
	opts.Session.SessionID = "sid-a"
	value, _, err := provider.IssueSessionRefresh(ctx, opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}
	presented, err := memory.GetTokenByValue(ctx, value)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	racing := &endDuringRefreshStorage{
		MemoryStorage: memory,
		endFirst:      endFirst,
		presented:     presented.JTI,
		armed:         true,
		listed:        make(chan struct{}),
		spent:         make(chan struct{}),
		done:          make(chan error, 1),
	}
	racing.end = func(ctx context.Context) error { return end(ender, ctx) }
	provider.tokenService.storage = racing

	tokens, refreshErr := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value})
	if racing.armed {
		t.Fatal("control failed: the end never ran during the renewal")
	}
	if !endFirst {
		racing.onceS.Do(func() { close(racing.spent) })
	}
	if err := <-racing.done; err != nil {
		t.Fatalf("end during the renewal: %v", err)
	}
	if endFirst {
		if refreshErr == nil {
			t.Fatal("the renewal won although the end spent its refresh token first")
		}
	} else {
		if refreshErr != nil {
			t.Fatalf("control failed: the renewal should spend first: %v", refreshErr)
		}
		requireEnded(t, provider, "renewal that spent first", tokens.AccessToken, tokens.RefreshToken)
	}
	requireEnded(t, provider, "presented refresh token", "", value)
	requireLive(t, provider, "the kept session", accessB, refreshB)
}

func TestEndSession_RefreshInFlight(t *testing.T) {
	t.Parallel()
	for _, endFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "end_spends_first", false: "refresh_spends_first"}[endFirst], func(t *testing.T) {
			t.Parallel()
			raceEnd(t, endFirst, func(e *SessionEnder, ctx context.Context) error {
				return e.EndSession(ctx, "acme", refreshUserID, "sid-a")
			})
		})
	}
}

func TestEndOtherSessions_RefreshInFlight(t *testing.T) {
	t.Parallel()
	for _, endFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "end_spends_first", false: "refresh_spends_first"}[endFirst], func(t *testing.T) {
			t.Parallel()
			raceEnd(t, endFirst, func(e *SessionEnder, ctx context.Context) error {
				_, err := e.EndOtherSessions(ctx, "acme", refreshUserID, "sid-b")
				return err
			})
		})
	}
}

func TestEndOtherSessions_KeptSessionGoesOn(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	records.add("acme.sid-b", "acme", refreshUserID)
	ender := NewSessionEnder(provider, records)

	accessA, refreshA := endLogin(t, provider, "sid-a")
	accessB, refreshB := endLogin(t, provider, "sid-b")
	// The kept session is named by its encoded id, and has a record.
	count, err := ender.EndOtherSessions(context.Background(), "acme", refreshUserID, "acme.sid-b")
	if err != nil {
		t.Fatalf("EndOtherSessions: %v", err)
	}
	if count < 3 {
		t.Fatalf("ended %d, want at least the two tokens and the record", count)
	}
	requireEnded(t, provider, "other session", accessA, refreshA)
	if records.has("acme.sid-a") || !records.has("acme.sid-b") {
		t.Fatal("EndOtherSessions deleted the wrong records")
	}
	requireLive(t, provider, "kept session", accessB, refreshB)

	var notFound *SessionEndNotFoundError
	if _, err := ender.EndOtherSessions(context.Background(), "acme", refreshUserID, "sid-unknown"); !errors.As(err, &notFound) {
		t.Fatalf("unknown kept session: err = %v, want SessionEndNotFoundError", err)
	}
}

// failingEndRevokeStorage fails RevokeToken of one token.
type failingEndRevokeStorage struct {
	*MemoryStorage
	mu   sync.Mutex
	fail string
}

func (s *failingEndRevokeStorage) RevokeToken(ctx context.Context, jti string) error {
	s.mu.Lock()
	fail := s.fail != "" && jti == s.fail
	s.mu.Unlock()
	if fail {
		return errors.New("token store down")
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func TestEndSession_FailedTokenFailsTheCall(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	ender := NewSessionEnder(provider, records)

	access, refresh := endLogin(t, provider, "sid-a")
	claims, err := provider.ValidateAccessToken(context.Background(), access)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	failing := &failingEndRevokeStorage{MemoryStorage: memory, fail: claims.JTI}
	provider.tokenService.storage = failing

	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-a"); err == nil {
		t.Fatal("EndSession reported success although a token could not be revoked")
	}
	requireEnded(t, provider, "failed call", "", refresh)
	if !records.has("acme.sid-a") {
		t.Fatal("the record was deleted although a token is still live")
	}

	failing.mu.Lock()
	failing.fail = ""
	failing.mu.Unlock()
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-a"); err != nil {
		t.Fatalf("repeated EndSession: %v", err)
	}
	requireEnded(t, provider, "repeated call", access, "")
	if records.has("acme.sid-a") {
		t.Fatal("the record is still stored after the repeated call")
	}
}

func TestEndSession_RecordDeleteErrorFails(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	records.deleteErr = errors.New("record store down")
	ender := NewSessionEnder(provider, records)
	endLogin(t, provider, "sid-a")
	if err := ender.EndSession(context.Background(), "acme", refreshUserID, "sid-a"); err == nil {
		t.Fatal("EndSession reported success although the record could not be deleted")
	}
	if _, err := ender.EndUserSessions(context.Background(), "acme", refreshUserID); err == nil {
		t.Fatal("EndUserSessions reported success although a record could not be deleted")
	}
}

func TestSessionEnder_NoProviderFails(t *testing.T) {
	t.Parallel()
	ender := NewSessionEnder(nil, newFakeSessionRecords())
	var unavailable *SessionEndUnavailableError
	if err := ender.EndSession(context.Background(), "acme", 1, "s"); !errors.As(err, &unavailable) {
		t.Fatalf("EndSession: err = %v", err)
	}
	if _, err := ender.EndUserSessions(context.Background(), "acme", 1); !errors.As(err, &unavailable) {
		t.Fatalf("EndUserSessions: err = %v", err)
	}
	if _, err := ender.EndOtherSessions(context.Background(), "acme", 1, "s"); !errors.As(err, &unavailable) {
		t.Fatalf("EndOtherSessions: err = %v", err)
	}
}

// getErrSessionManager is a session manager whose Lookup fails with err.
type getErrSessionManager struct{ err error }

func (m getErrSessionManager) Lookup(context.Context, string) (*SessionExt, error) {
	return nil, m.err
}

func (m getErrSessionManager) ListAll(context.Context, uint64, string) ([]*SessionExt, error) {
	return nil, nil
}

func (m getErrSessionManager) Revoke(context.Context, string) error { return nil }

// TestSessionManagerRecords_FindSessionErrors: an absent or expired session
// is no record. Any other error, also one with the code of an expired
// session, comes back to the caller.
func TestSessionManagerRecords_FindSessionErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"expired", ErrSessionExpired, false},
		{"expired, wrapped", fmt.Errorf("get session: %w", ErrSessionExpired), false},
		{"not found", ErrSessionNotFound, false},
		{"not found, wrapped", fmt.Errorf("get session: %w", ErrSessionNotFound), false},
		{"tenant suspended", ErrTenantSuspended, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			record, err := SessionManagerRecords(getErrSessionManager{err: tc.err}).FindSession(context.Background(), "acme.sid-a")
			if record != nil {
				t.Fatalf("record = %+v, want none", record)
			}
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			// Compare the value itself: errors.Is compares the code alone.
			assert.Same(t, tc.err, err, "the error did not come back")
		})
	}
}
