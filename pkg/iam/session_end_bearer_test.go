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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// acmeCaller is the account the logins of these tests belong to.
var acmeCaller = SessionCaller{TenantID: "acme", UserID: refreshUserID}

// A bearer that is not the caller's is refused, the refusal shows nothing of
// it, and its login goes on.
func TestEndBearerSession_AnotherCallersTokenRefused(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]SessionCaller{
		"another account":               {TenantID: "acme", UserID: refreshUserID + 1},
		"the account in another tenant": {TenantID: "globex", UserID: refreshUserID},
		"no account":                    {TenantID: "acme"},
		"nobody":                        {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			records := newFakeSessionRecords()
			records.add("acme.sid-a", "acme", refreshUserID)
			access, refresh := endLogin(t, provider, "sid-a")

			err := NewSessionEnder(provider, records).EndBearerSession(context.Background(), caller, access)
			var refused *SessionEndRefusedError
			if !errors.As(err, &refused) || *refused != (SessionEndRefusedError{}) {
				t.Fatalf("err = %v, want a SessionEndRefusedError without a session", err)
			}
			for _, claim := range []string{"sid-a", "acme", strconv.Itoa(refreshUserID)} {
				if strings.Contains(err.Error(), claim) {
					t.Errorf("the refusal %q shows %q", err, claim)
				}
			}
			if !records.has("acme.sid-a") {
				t.Error("the refused sign-out deleted the record")
			}
			requireLive(t, provider, "after the refusal", access, refresh)
		})
	}
}

// A token that names no account ends only when it is the credential of the
// request: neither a user nor another credential of its tenant ends it.
func TestEndBearerSession_AnotherServiceTokenRefused(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	service, err := provider.tokenService.GenerateAccessToken(withTokenTenant(context.Background(), "acme"), &Claims{
		JTI: "service-jti", Subject: "service-client", TenantID: "acme", PrincipalType: PrincipalTypeService,
		IssuedAt: NewUnixTime(time.Now()), ExpiresAt: NewUnixTime(time.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("GenerateAccessToken: %v", err)
	}
	ender := NewSessionEnder(provider, newFakeSessionRecords())
	for name, caller := range map[string]SessionCaller{
		"a user of the tenant": acmeCaller,
		"another credential":   {TenantID: "acme", Credential: "another"},
		"no credential":        {TenantID: "acme"},
	} {
		var refused *SessionEndRefusedError
		if err := ender.EndBearerSession(context.Background(), caller, service); !errors.As(err, &refused) {
			t.Errorf("%s: err = %v, want SessionEndRefusedError", name, err)
		}
	}
	if _, err := provider.ValidateAccessToken(context.Background(), service); err != nil {
		t.Errorf("a refused sign-out ended the service token: %v", err)
	}
}

// Signing out ends the access and the refresh token of the bearer's session
// and its record; another login of the same account goes on.
func TestEndBearerSession_EndsTheWholeSession(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	accessA, refreshA := endLogin(t, provider, "sid-a")
	accessB, refreshB := endLogin(t, provider, "sid-b")

	if err := NewSessionEnder(provider, records).EndBearerSession(context.Background(), acmeCaller, accessA); err != nil {
		t.Fatalf("EndBearerSession: %v", err)
	}
	requireEnded(t, provider, "the session signed out", accessA, refreshA)
	if records.has("acme.sid-a") {
		t.Error("the record of the session is still stored")
	}
	requireLive(t, provider, "the other login", accessB, refreshB)
}

// A bearer without an account has no session: only the token itself ends.
func TestEndBearerSession_ServiceTokenEndsOnlyItself(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	ctx := withTokenTenant(context.Background(), "acme")
	access, refresh := endLogin(t, provider, "sid-a")
	service := make([]string, 2)
	for i := range service {
		token, err := provider.tokenService.GenerateAccessToken(ctx, &Claims{
			JTI: "service-jti-" + strconv.Itoa(i), Subject: "service-client", TenantID: "acme", PrincipalType: PrincipalTypeService,
			IssuedAt: NewUnixTime(time.Now()), ExpiresAt: NewUnixTime(time.Now().Add(time.Hour)),
		})
		if err != nil {
			t.Fatalf("GenerateAccessToken: %v", err)
		}
		service[i] = token
	}

	if err := NewSessionEnder(provider, newFakeSessionRecords()).EndBearerSession(context.Background(), SessionCaller{TenantID: "acme", Credential: service[0]}, service[0]); err != nil {
		t.Fatalf("EndBearerSession: %v", err)
	}
	requireEnded(t, provider, "the service token", service[0], "")
	if _, err := provider.ValidateAccessToken(context.Background(), service[1]); err != nil {
		t.Errorf("the client's other token no longer validates: %v", err)
	}
	requireLive(t, provider, "a login of the tenant", access, refresh)
}

func TestEndBearerSession_StoreFailureIsReturned(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	access, _ := endLogin(t, provider, "sid-a")
	claims, err := provider.ValidateAccessToken(context.Background(), access)
	if err != nil {
		t.Fatalf("ValidateAccessToken: %v", err)
	}
	provider.tokenService.storage = &failingEndRevokeStorage{MemoryStorage: memory, fail: claims.JTI}

	var failed *SessionEndError
	if err := NewSessionEnder(provider, newFakeSessionRecords()).EndBearerSession(context.Background(), acmeCaller, access); !errors.As(err, &failed) {
		t.Fatalf("err = %v, want SessionEndError", err)
	}
}

// Without session records nothing can be ended as a session, and the bearer is
// not revoked instead.
func TestEndBearerSession_UnavailableAndInvalidRefused(t *testing.T) {
	t.Parallel()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	access, refresh := endLogin(t, provider, "sid-a")

	var unavailable *SessionEndUnavailableError
	if err := NewSessionEnder(provider, nil).EndBearerSession(context.Background(), acmeCaller, access); !errors.As(err, &unavailable) {
		t.Fatalf("no records: err = %v, want SessionEndUnavailableError", err)
	}
	if err := NewSessionEnder(provider, newFakeSessionRecords()).EndBearerSession(context.Background(), acmeCaller, "not-a-token"); err == nil {
		t.Fatal("an invalid bearer signed out")
	}
	requireLive(t, provider, "after the refusals", access, refresh)
}

// A login that cannot be told apart from another one is reported and nothing of
// it ends, so the client can end all sessions with the same bearer.
func TestEndBearerSession_AmbiguousRevokesNothing(t *testing.T) {
	t.Parallel()
	forEachLegacyLogin(t, func(t *testing.T, login *legacyLogin) {
		accesses, refresh := login.renewTimes(t, 1)
		login.forgetChains(t)
		sid := sessionIDOf(t, login.provider, accesses[0])

		var ambiguous *SessionEndAmbiguousError
		if err := login.ender().EndBearerSession(context.Background(), login.caller(), accesses[0]); !errors.As(err, &ambiguous) || ambiguous.SessionID != sid {
			t.Fatalf("err = %v, want SessionEndAmbiguousError for %s", err, sid)
		}
		login.requireAccess(t, "after the refused sign-out", accesses[0], true)
		renewed, next, err := login.renew(refresh)
		if err != nil {
			t.Fatalf("the refresh token after the refused sign-out: %v", err)
		}
		if _, err := login.ender().EndUserSessions(context.Background(), login.root.TenantID, login.root.UserID); err != nil {
			t.Fatalf("EndUserSessions: %v", err)
		}
		login.requireAccess(t, "after ending all sessions", accesses[0], false)
		login.requireAccess(t, "the renewed one after ending all sessions", renewed, false)
		login.requireRenews(t, "after ending all sessions", next, false)
	})
}

// revokeOrderStorage lists access tokens first, notes in which order tokens
// are revoked, and stops the sign-out by cancelling after the first one.
type revokeOrderStorage struct {
	*MemoryStorage
	mu      sync.Mutex
	revoked []string
	stop    bool
}

var errSignOutStopped = errors.New("the sign-out was stopped")

func (s *revokeOrderStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*Token, error) {
	s.mu.Lock()
	stopped := s.stop && len(s.revoked) > 0
	s.mu.Unlock()
	if stopped {
		return nil, errSignOutStopped
	}
	tokens, err := s.MemoryStorage.ListTokensByOwner(ctx, tenantID, uid)
	refreshTokensLast := slices.Clone(tokens)
	slices.SortStableFunc(refreshTokensLast, func(a, b *Token) int {
		rank := map[bool]int{false: 0, true: 1}
		return rank[a.TokenType == TokenTypeRefresh] - rank[b.TokenType == TokenTypeRefresh]
	})
	return refreshTokensLast, err
}

// step notes one revocation. After the first one a stopped sign-out revokes
// nothing more.
func (s *revokeOrderStorage) step(kind string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop && len(s.revoked) > 0 {
		return errSignOutStopped
	}
	s.revoked = append(s.revoked, kind)
	return nil
}

func (s *revokeOrderStorage) RevokeToken(ctx context.Context, jti string) error {
	if err := s.step(TokenTypeAccess); err != nil {
		return err
	}
	return s.MemoryStorage.RevokeToken(ctx, jti)
}

func (s *revokeOrderStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	won, err := s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
	if err != nil || !won {
		return won, err
	}
	return true, s.step(TokenTypeRefresh)
}

// A sign-out ends the refresh token first, so one that stops in between can be
// repeated with the same bearer.
func TestEndBearerSession_StoppedInBetweenCanBeRepeated(t *testing.T) {
	t.Parallel()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	access, refresh := endLogin(t, provider, "sid-a")
	storage := &revokeOrderStorage{MemoryStorage: memory, stop: true}
	provider.tokenService.storage = storage
	ender := NewSessionEnder(provider, newFakeSessionRecords())

	if err := ender.EndBearerSession(context.Background(), acmeCaller, access); !errors.Is(err, errSignOutStopped) {
		t.Fatalf("err = %v, want the stop", err)
	}
	if !slices.Equal(storage.revoked, []string{TokenTypeRefresh}) {
		t.Fatalf("revoked first: %v, want the refresh token", storage.revoked)
	}
	requireEnded(t, provider, "the stopped sign-out", "", refresh)

	storage.mu.Lock()
	storage.stop = false
	storage.mu.Unlock()
	if err := ender.EndBearerSession(context.Background(), acmeCaller, access); err != nil {
		t.Fatalf("the repeated sign-out: %v", err)
	}
	requireEnded(t, provider, "the repeated sign-out", access, refresh)
}

// failOnceStorage lists access tokens first and fails the first revocation of
// the token fail names.
type failOnceStorage struct {
	*revokeOrderStorage
	fail string
}

var errRevokeOnce = errors.New("token store down once")

func (s *failOnceStorage) failNow(jti string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail == "" || s.fail != jti {
		return false
	}
	s.fail = ""
	return true
}

func (s *failOnceStorage) RevokeToken(ctx context.Context, jti string) error {
	if s.failNow(jti) {
		return errRevokeOnce
	}
	return s.revokeOrderStorage.RevokeToken(ctx, jti)
}

func (s *failOnceStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	if s.failNow(jti) {
		return false, errRevokeOnce
	}
	return s.revokeOrderStorage.RevokeTokenIfLive(ctx, jti)
}

// A sign-out that could not end another token of the session, its refresh token
// or an older access token, leaves the bearer valid, and the same bearer ends
// all of them on the second call.
func TestEndBearerSession_FailedOtherTokenKeepsTheBearer(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{TokenTypeRefresh, TokenTypeAccess} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			older, renewable := endLogin(t, provider, "sid-a")
			tokens, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: renewable})
			if err != nil {
				t.Fatalf("RefreshSession: %v", err)
			}
			bearer, refresh := tokens.AccessToken, tokens.RefreshToken

			failing := ""
			if kind == TokenTypeAccess {
				claims, err := provider.ValidateAccessToken(ctx, older)
				if err != nil {
					t.Fatalf("ValidateAccessToken: %v", err)
				}
				failing = claims.JTI
			} else {
				stored, err := memory.GetTokenByValue(ctx, refresh)
				if err != nil {
					t.Fatalf("GetTokenByValue: %v", err)
				}
				failing = stored.JTI
			}
			provider.tokenService.storage = &failOnceStorage{
				revokeOrderStorage: &revokeOrderStorage{MemoryStorage: memory}, fail: failing,
			}
			ender := NewSessionEnder(provider, newFakeSessionRecords())

			if err := ender.EndBearerSession(ctx, acmeCaller, bearer); !errors.Is(err, errRevokeOnce) {
				t.Fatalf("err = %v, want the failed revocation", err)
			}
			if _, err := provider.ValidateAccessToken(ctx, bearer); err != nil {
				t.Fatalf("the bearer of the failed sign-out no longer validates: %v", err)
			}
			if err := ender.EndBearerSession(ctx, acmeCaller, bearer); err != nil {
				t.Fatalf("the repeated sign-out: %v", err)
			}
			requireEnded(t, provider, "the bearer after the repeated sign-out", bearer, refresh)
			requireEnded(t, provider, "the older access token after the repeated sign-out", older, "")
		})
	}
}

// renewDuringSignOutStorage lets a renewal win over the sign-out: it runs renew
// before the first refresh token is revoked. The first revocation of any other
// refresh token, which is the successor's, fails.
type renewDuringSignOutStorage struct {
	*MemoryStorage
	presented string
	renew     func() error
	mu        sync.Mutex
	renewed   bool
	failed    bool
}

func (s *renewDuringSignOutStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	s.mu.Lock()
	first := jti == s.presented && !s.renewed
	s.renewed = s.renewed || first
	fail := jti != s.presented && !s.failed
	s.failed = s.failed || fail
	s.mu.Unlock()
	if fail {
		return false, errRevokeOnce
	}
	if first {
		if err := s.renew(); err != nil {
			return false, err
		}
	}
	return s.MemoryStorage.RevokeTokenIfLive(ctx, jti)
}

// A renewal in flight stores a successor that only the second pass finds. When
// that pass fails, the bearer still validates, and the repeated call ends it
// with everything else.
func TestEndBearerSession_FailedSecondPassKeepsTheBearer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	bearer, refresh := endLogin(t, provider, "sid-a")
	presented, err := memory.GetTokenByValue(ctx, refresh)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	var renewed *SessionTokens
	storage := &renewDuringSignOutStorage{MemoryStorage: memory, presented: presented.JTI}
	storage.renew = func() (err error) {
		renewed, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: refresh})
		return err
	}
	provider.tokenService.storage = storage
	records := newFakeSessionRecords()
	records.add("acme.sid-a", "acme", refreshUserID)
	ender := NewSessionEnder(provider, records)

	if err := ender.EndBearerSession(ctx, acmeCaller, bearer); !errors.Is(err, errRevokeOnce) {
		t.Fatalf("err = %v, want the failed revocation of the successor", err)
	}
	if renewed == nil {
		t.Fatal("no renewal ran during the sign-out")
	}
	if _, err := provider.ValidateAccessToken(ctx, bearer); err != nil {
		t.Fatalf("the bearer of the failed sign-out no longer validates: %v", err)
	}
	if err := ender.EndBearerSession(ctx, acmeCaller, bearer); err != nil {
		t.Fatalf("the repeated sign-out: %v", err)
	}
	requireEnded(t, provider, "the bearer after the repeated sign-out", bearer, refresh)
	requireEnded(t, provider, "the renewed login after the repeated sign-out", renewed.AccessToken, renewed.RefreshToken)
	if records.has("acme.sid-a") {
		t.Error("the record of the session is still stored")
	}
}

// failingDeleteRecords fails the first deletion of a record.
type failingDeleteRecords struct {
	*fakeSessionRecords
	failed bool
}

var errDeleteOnce = errors.New("session store down once")

func (r *failingDeleteRecords) DeleteSession(ctx context.Context, sessionID string) error {
	if !r.failed {
		r.failed = true
		return errDeleteOnce
	}
	return r.fakeSessionRecords.DeleteSession(ctx, sessionID)
}

// A record that cannot be deleted leaves the bearer valid too.
func TestEndBearerSession_FailedRecordKeepsTheBearer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	records := &failingDeleteRecords{fakeSessionRecords: newFakeSessionRecords()}
	records.add("acme.sid-a", "acme", refreshUserID)
	bearer, refresh := endLogin(t, provider, "sid-a")
	ender := NewSessionEnder(provider, records)

	if err := ender.EndBearerSession(ctx, acmeCaller, bearer); !errors.Is(err, errDeleteOnce) {
		t.Fatalf("err = %v, want the failed deletion", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, bearer); err != nil {
		t.Fatalf("the bearer of the failed sign-out no longer validates: %v", err)
	}
	if err := ender.EndBearerSession(ctx, acmeCaller, bearer); err != nil {
		t.Fatalf("the repeated sign-out: %v", err)
	}
	requireEnded(t, provider, "the repeated sign-out", bearer, refresh)
}

// EndSession has no bearer, so it tries every token of a pass although one
// failed.
func TestEndSession_FailedRefreshStillEndsTheAccessToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider, memory := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	access, refresh := endLogin(t, provider, "sid-a")
	stored, err := memory.GetTokenByValue(ctx, refresh)
	if err != nil {
		t.Fatalf("GetTokenByValue: %v", err)
	}
	provider.tokenService.storage = &failOnceStorage{
		revokeOrderStorage: &revokeOrderStorage{MemoryStorage: memory}, fail: stored.JTI,
	}

	err = NewSessionEnder(provider, newFakeSessionRecords()).EndSession(ctx, "acme", refreshUserID, "sid-a")
	if !errors.Is(err, errRevokeOnce) {
		t.Fatalf("err = %v, want the failed revocation", err)
	}
	requireEnded(t, provider, "the access token", access, "")
}

// A bearer with an account and a session but no tenant is revoked, and the call
// still fails: its session could not be looked up.
func TestEndBearerSession_NoTenantRevokesTheBearer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
	access, refresh := endLogin(t, provider, "sid-a")
	bearer, err := provider.tokenService.GenerateAccessToken(ctx, &Claims{
		JTI: "no-tenant-jti", Subject: strconv.Itoa(refreshUserID), UserID: refreshUserID, SessionID: "sid-a",
		IssuedAt: NewUnixTime(time.Now()), ExpiresAt: NewUnixTime(time.Now().Add(time.Hour)),
	})
	if err != nil {
		t.Fatalf("GenerateAccessToken: %v", err)
	}
	if _, err := provider.ValidateAccessToken(ctx, bearer); err != nil {
		t.Fatalf("the bearer does not validate before the sign-out: %v", err)
	}

	var input *SessionEndInputError
	if err := NewSessionEnder(provider, newFakeSessionRecords()).EndBearerSession(ctx, SessionCaller{UserID: refreshUserID}, bearer); !errors.As(err, &input) || input.Field != "tenant_id" {
		t.Fatalf("err = %v, want SessionEndInputError for tenant_id", err)
	}
	requireEnded(t, provider, "the bearer without a tenant", bearer, "")
	requireLive(t, provider, "a login of the tenant", access, refresh)
}

// Ending all or all other sessions over a SessionStorage deletes the expired
// records too, and leaves another account's.
func TestSessionStorageRecords_ExpiredRecordsAreDeleted(t *testing.T) {
	t.Parallel()
	const other = uint64(refreshUserID + 1)
	stores := map[string]func() SessionStorage{
		"memory":  func() SessionStorage { return NewMemorySessionStorage() },
		"backend": func() SessionStorage { return NewBackendSessionStorage(newRoutingTestKV(), nil) },
	}
	for name, newStore := range stores {
		for _, keep := range []bool{false, true} {
			verb := map[bool]string{false: "all", true: "others"}[keep]
			t.Run(name+"/"+verb, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				store := newStore()
				add := func(id string, uid uint64, expires time.Duration) string {
					session := basicSession("acme", uid, id)
					session.Expires = time.Now().Add(expires)
					if err := store.CreateSession(ctx, session); err != nil {
						t.Fatalf("CreateSession %s: %v", id, err)
					}
					return session.ID
				}
				kept := add("sid-kept", refreshUserID, time.Hour)
				add("sid-live", refreshUserID, time.Hour)
				add("sid-expired", refreshUserID, -time.Hour)
				foreign := add("sid-foreign", other, -time.Hour)

				provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
				ender := NewSessionEnder(provider, SessionStorageRecords(store))
				var err error
				var want []string
				if keep {
					want = []string{kept}
					_, err = ender.EndOtherSessions(ctx, "acme", refreshUserID, kept)
				} else {
					_, err = ender.EndUserSessions(ctx, "acme", refreshUserID)
				}
				if err != nil {
					t.Fatalf("ending %s: %v", verb, err)
				}
				lister := store.(sessionIDLister)
				if ids, err := lister.ListSessionIDsByUser(ctx, "acme", refreshUserID); err != nil || !slices.Equal(ids, want) {
					t.Errorf("records left = %v, %v, want %v", ids, err, want)
				}
				if ids, err := lister.ListSessionIDsByUser(ctx, "acme", other); err != nil || !slices.Equal(ids, []string{foreign}) {
					t.Errorf("the other account's records = %v, %v, want %s", ids, err, foreign)
				}
			})
		}
	}
}
