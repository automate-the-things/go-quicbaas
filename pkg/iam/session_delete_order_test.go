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
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

var errSessionKVDown = errors.New("session kv down")

// failingSessionDeleteKV fails the deletes of keys under prefix, left times.
type failingSessionDeleteKV struct {
	interfaces.KVStore
	prefix string
	left   int
}

func (s *failingSessionDeleteKV) Delete(ctx context.Context, key string) error {
	if s.left > 0 && strings.HasPrefix(key, s.prefix) {
		s.left--
		return errSessionKVDown
	}
	return s.KVStore.Delete(ctx, key)
}

// sessionStoreUnderTest is one of the two session stores over a KV store, with
// its record "acme.sid-a" stored.
type sessionStoreUnderTest struct {
	records SessionRecords
	list    SessionListRecords
	// absent fails the test when a reader of the store finds the session.
	absent func(t *testing.T)
}

func sessionStoresOver(t *testing.T, kv interfaces.KVStore) map[string]func() sessionStoreUnderTest {
	t.Helper()
	ctx := withTokenTenant(context.Background(), "acme")
	return map[string]func() sessionStoreUnderTest{
		"session storage": func() sessionStoreUnderTest {
			store := NewBackendSessionStorage(kv, nil)
			if err := store.CreateSession(ctx, basicSession("acme", refreshUserID, "acme.sid-a")); err != nil {
				t.Fatalf("CreateSession: %v", err)
			}
			return sessionStoreUnderTest{records: SessionStorageRecords(store), list: SessionStorageListRecords(store), absent: func(t *testing.T) {
				t.Helper()
				if _, err := store.GetSession(ctx, "acme.sid-a"); err == nil {
					t.Error("GetSession finds the session")
				}
				if got, err := store.GetSessionsByUser(ctx, "acme", refreshUserID); err != nil || len(got) != 0 {
					t.Errorf("GetSessionsByUser = %v, %v, want none", got, err)
				}
				if got, err := store.ListSessionIDsByUser(ctx, "acme", refreshUserID); err != nil || len(got) != 0 {
					t.Errorf("ListSessionIDsByUser = %v, %v, want none", got, err)
				}
			}}
		},
		"session manager": func() sessionStoreUnderTest {
			store := NewBackendSessionExtStorage(kv, nil)
			manager, err := NewSessionManager(WithSessionStorage(store))
			if err != nil {
				t.Fatalf("NewSessionManager: %v", err)
			}
			session := extSession("acme", refreshUserID, "acme.sid-a", "access-hash")
			session.RefreshHash = "refresh-hash"
			if err := store.Create(ctx, session); err != nil {
				t.Fatalf("Create: %v", err)
			}
			return sessionStoreUnderTest{records: SessionManagerRecords(manager), list: SessionManagerListRecords(manager), absent: func(t *testing.T) {
				t.Helper()
				if _, err := store.Get(ctx, "acme.sid-a"); !errors.Is(err, ErrSessionNotFound) {
					t.Errorf("Get: err = %v, want ErrSessionNotFound", err)
				}
				for _, hash := range []string{"access-hash", "refresh-hash"} {
					if _, err := store.GetByToken(ctx, hash); !errors.Is(err, ErrSessionNotFound) {
						t.Errorf("GetByToken(%s): err = %v, want ErrSessionNotFound", hash, err)
					}
				}
				if got, err := store.ListByUser(ctx, refreshUserID, "acme"); err != nil || len(got) != 0 {
					t.Errorf("ListByUser = %v, %v, want none", got, err)
				}
				if got, err := store.ListByUserActive(ctx, refreshUserID, "acme"); err != nil || len(got) != 0 {
					t.Errorf("ListByUserActive = %v, %v, want none", got, err)
				}
			}}
		},
	}
}

// An ending whose record delete fails reports it, and the same ending again
// finds the session by its user and ends it.
func TestEndUserSessions_FailedRecordDeleteIsRepeated(t *testing.T) {
	t.Parallel()
	for name := range sessionStoresOver(t, nil) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			store := sessionStoresOver(t, &failingSessionDeleteKV{
				KVStore: newRoutingTestKV(), prefix: keyPrefixSessionRec, left: 1,
			})[name]()
			ender := NewSessionEnder(provider, store.records)

			if _, err := ender.EndUserSessions(ctx, "acme", refreshUserID); !errors.Is(err, errSessionKVDown) {
				t.Fatalf("err = %v, want the failed record delete", err)
			}
			if ids, err := store.records.ListSessionIDs(ctx, "acme", refreshUserID); err != nil || len(ids) != 1 {
				t.Fatalf("sessions of the user after the failure = %v, %v, want the session", ids, err)
			}
			if _, err := ender.EndUserSessions(ctx, "acme", refreshUserID); err != nil {
				t.Fatalf("the repeated ending: %v", err)
			}
			store.absent(t)
		})
	}
}

// An ending whose index entries stay behind is a success, and no reader takes
// an entry for a session.
func TestEndSession_LeftoverIndexIsNoSession(t *testing.T) {
	t.Parallel()
	for name := range sessionStoresOver(t, nil) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			provider, _ := newSessionRefreshProvider(t, 15*time.Minute, 7*24*time.Hour)
			kv := &failingSessionDeleteKV{KVStore: newRoutingTestKV(), prefix: KeyPrefixIAM + "session_idx/", left: 100}
			store := sessionStoresOver(t, kv)[name]()
			ender := NewSessionEnder(provider, store.records)

			if err := ender.EndSession(ctx, "acme", refreshUserID, "acme.sid-a"); err != nil {
				t.Fatalf("EndSession: %v", err)
			}
			if kv.left == 100 {
				t.Fatal("no index delete was tried")
			}
			store.absent(t)
			sessions, err := NewSessionLister(provider, store.list).ListSessions(ctx, "acme", refreshUserID)
			if err != nil || len(sessions) != 0 {
				t.Errorf("ListSessions = %v, %v, want none", sessions, err)
			}
			if _, err := ender.EndUserSessions(ctx, "acme", refreshUserID); err != nil {
				t.Errorf("EndUserSessions with a leftover entry: %v", err)
			}
		})
	}
}

// Every other delete of the session manager's store keeps the same order: a
// failed record delete leaves the session to the next call by user.
func TestBackendSessionExtStorage_FailedRecordDeleteKeepsTheIndex(t *testing.T) {
	t.Parallel()
	for name, remove := range map[string]func(context.Context, *BackendSessionExtStorage) error{
		"DeleteByUser": func(ctx context.Context, s *BackendSessionExtStorage) error {
			return s.DeleteByUser(ctx, refreshUserID, "acme")
		},
		"DeleteAllExcept": func(ctx context.Context, s *BackendSessionExtStorage) error {
			return s.DeleteAllExcept(ctx, refreshUserID, "acme", "acme.sid-kept")
		},
		"CleanupExpired": func(ctx context.Context, s *BackendSessionExtStorage) error {
			_, err := s.CleanupExpired(ctx)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := withTokenTenant(context.Background(), "acme")
			store := NewBackendSessionExtStorage(&failingSessionDeleteKV{
				KVStore: newRoutingTestKV(), prefix: keyPrefixSessionRec, left: 1,
			}, staticTenantLister{ids: []string{"acme"}})
			session := extSession("acme", refreshUserID, "acme.sid-a", "access-hash")
			session.Created = time.Now().Add(-2 * time.Hour)
			session.ExpiresAt = time.Now().Add(-time.Hour)
			if err := store.Create(ctx, session); err != nil {
				t.Fatalf("Create: %v", err)
			}

			if err := remove(ctx, store); !errors.Is(err, errSessionKVDown) {
				t.Fatalf("err = %v, want the failed record delete", err)
			}
			if got, err := store.ListByUser(ctx, refreshUserID, "acme"); err != nil || len(got) != 1 {
				t.Fatalf("ListByUser after the failure = %v, %v, want the session", got, err)
			}
			if err := remove(ctx, store); err != nil {
				t.Fatalf("the repeated call: %v", err)
			}
			if _, err := store.Get(ctx, "acme.sid-a"); !errors.Is(err, ErrSessionNotFound) {
				t.Errorf("Get: err = %v, want ErrSessionNotFound", err)
			}
		})
	}
}
