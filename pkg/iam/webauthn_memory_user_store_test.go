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
	"sync"
	"testing"

	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// memoryUserStore is an in-memory xkmswebauthn.UserStore for the WebAuthn
// tests, keyed by the user's WebAuthn handle. go-xkms no longer ships one;
// the tests need a store whose Save keys by the handle so a seeded qrdb user
// id resolves.
type memoryUserStore struct {
	mu    sync.RWMutex
	users map[string]xkmswebauthn.User
}

var _ xkmswebauthn.UserStore = (*memoryUserStore)(nil)

// newMemoryCredentialStore builds go-xkms's DAO-entity WebAuthn credential
// store over an in-memory go-qrdb DAO factory, the store go-xkms now ships in
// place of its in-memory one.
func newMemoryCredentialStore(t *testing.T) xkmswebauthn.CredentialStore {
	t.Helper()
	daos, err := xkmssdk.NewBackendDAOFactory(xkmssdk.NewStorageMemory())
	if err != nil {
		t.Fatalf("credential store DAO factory: %v", err)
	}
	_, creds, err := xkmswebauthn.NewQRDBUserStoreAdapter(xkmswebauthn.QRDBUserStoreOptions{
		Users:      newRenameTestUserClient(),
		DAOFactory: daos,
		TenantID:   testWriteThroughTenant,
	})
	if err != nil {
		t.Fatalf("credential store: %v", err)
	}
	return creds
}

func newMemoryUserStore() *memoryUserStore {
	return &memoryUserStore{users: make(map[string]xkmswebauthn.User)}
}

func (s *memoryUserStore) GetByID(_ context.Context, userID []byte) (xkmswebauthn.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	user, ok := s.users[string(userID)]
	if !ok {
		return nil, xkmswebauthn.ErrUserNotFound
	}
	return user, nil
}

func (s *memoryUserStore) GetByEmail(_ context.Context, email string) (xkmswebauthn.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, user := range s.users {
		if user.Email() == email {
			return user, nil
		}
	}
	return nil, xkmswebauthn.ErrUserNotFound
}

func (s *memoryUserStore) GetByUsername(_ context.Context, username string) (xkmswebauthn.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, user := range s.users {
		if user.WebAuthnName() == username {
			return user, nil
		}
	}
	return nil, xkmswebauthn.ErrUserNotFound
}

func (s *memoryUserStore) Create(_ context.Context, email, displayName string) (xkmswebauthn.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, user := range s.users {
		if user.Email() == email {
			return nil, xkmswebauthn.ErrUserAlreadyExists
		}
	}
	user := xkmswebauthn.NewDefaultUserFromEmail(email, displayName)
	s.users[string(user.WebAuthnID())] = user
	return user, nil
}

func (s *memoryUserStore) Save(_ context.Context, user xkmswebauthn.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[string(user.WebAuthnID())] = user
	return nil
}

func (s *memoryUserStore) Delete(_ context.Context, userID []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[string(userID)]; !ok {
		return xkmswebauthn.ErrUserNotFound
	}
	delete(s.users, string(userID))
	return nil
}
