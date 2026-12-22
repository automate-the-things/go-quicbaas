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

package iam

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// racingCredentialStore is an upsert credential store safe for concurrent
// use. Its absence reads wait, up to a bound, until a second absence read
// arrives, so two registrations that are not serialised both read the
// credential ID as absent before either writes.
type racingCredentialStore struct {
	mu      sync.Mutex
	creds   map[string]*xkmssdk.WebAuthnCredential
	absent  int
	arrived chan struct{}
}

func newRacingCredentialStore() *racingCredentialStore {
	return &racingCredentialStore{
		creds:   make(map[string]*xkmssdk.WebAuthnCredential),
		arrived: make(chan struct{}),
	}
}

func (s *racingCredentialStore) key(credID []byte) string {
	return base64.RawURLEncoding.EncodeToString(credID)
}

func (s *racingCredentialStore) Save(_ context.Context, cred *xkmssdk.WebAuthnCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creds[s.key(cred.ID)] = cred
	return nil
}

func (s *racingCredentialStore) GetByCredentialID(_ context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, error) {
	s.mu.Lock()
	cred, ok := s.creds[s.key(credID)]
	if ok {
		s.mu.Unlock()
		return cred, nil
	}
	s.absent++
	if s.absent == 2 {
		close(s.arrived)
	}
	first := s.absent == 1
	s.mu.Unlock()
	if first {
		select {
		case <-s.arrived:
		case <-time.After(300 * time.Millisecond):
		}
	}
	return nil, errTestCredentialNotFound
}

func (s *racingCredentialStore) Delete(_ context.Context, credID []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.creds, s.key(credID))
	return nil
}

func (s *racingCredentialStore) GetByUserID(context.Context, []byte) ([]*xkmssdk.WebAuthnCredential, error) {
	return nil, errors.New("GetByUserID not expected")
}

func (s *racingCredentialStore) Update(context.Context, *xkmssdk.WebAuthnCredential) error {
	return errors.New("Update not expected")
}

func (s *racingCredentialStore) DeleteByUserID(context.Context, []byte) error {
	return errors.New("DeleteByUserID not expected")
}

func (s *racingCredentialStore) UpdateSignCount(context.Context, *xkmssdk.WebAuthnCredential, uint32) error {
	return errors.New("UpdateSignCount not expected")
}

// TestPasskeyRegistration_ConcurrentSameCredentialID: two accounts register
// the same credential ID at once. Exactly one registration may succeed, the
// other is refused as held by another account, and the stored record is the
// winner's.
func TestPasskeyRegistration_ConcurrentSameCredentialID(t *testing.T) {
	t.Parallel()
	credID := []byte{9, 8, 7, 6}
	inner := newRacingCredentialStore()
	factors := &listingAuthFactorClient{}
	wt := newHeldTestWriteThrough(t, inner, factors)

	creds := map[uint64]*xkmssdk.WebAuthnCredential{
		7:  testCredential(7, credID),
		42: testCredential(42, credID),
	}
	creds[7].PublicKey = []byte("bob's public key")
	creds[42].PublicKey = []byte("alice's public key")

	var wg sync.WaitGroup
	errs := make(map[uint64]error)
	var mu sync.Mutex
	for uid, cred := range creds {
		wg.Add(1)
		go func(uid uint64, cred *xkmssdk.WebAuthnCredential) {
			defer wg.Done()
			err := wt.Save(context.Background(), cred)
			mu.Lock()
			errs[uid] = err
			mu.Unlock()
		}(uid, cred)
	}
	wg.Wait()

	var winner uint64
	refused := 0
	for uid, err := range errs {
		var held *WebAuthnCredentialOwnedElsewhereError
		switch {
		case err == nil:
			if winner != 0 {
				t.Fatalf("both registrations of one credential ID succeeded")
			}
			winner = uid
		case errors.As(err, &held):
			refused++
		default:
			t.Fatalf("registration of user %d: unexpected error %v", uid, err)
		}
	}
	if winner == 0 || refused != 1 {
		t.Fatalf("want one success and one refusal, got errors %v", errs)
	}
	stored, err := inner.GetByCredentialID(context.Background(), credID)
	if err != nil {
		t.Fatalf("the winner's credential is gone: %v", err)
	}
	if !bytes.Equal(stored.UserID, testUserHandle(winner)) || !bytes.Equal(stored.PublicKey, creds[winner].PublicKey) {
		t.Fatalf("stored record is not the winning registration's (winner user %d)", winner)
	}
}

// replacingCredentialStore lets another registration's write of the same
// credential ID land after this one's write has been read back as its own
// and before its rollback reads the record again, the way a registration of
// that ID on another node lands between this one's write and its rollback.
type replacingCredentialStore struct {
	*stubCredentialStore
	other          *xkmssdk.WebAuthnCredential
	saved          bool
	readsAfterSave int
}

func (s *replacingCredentialStore) Save(ctx context.Context, cred *xkmssdk.WebAuthnCredential) error {
	if err := s.stubCredentialStore.Save(ctx, cred); err != nil {
		return err
	}
	s.saved = true
	return nil
}

func (s *replacingCredentialStore) GetByCredentialID(ctx context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, error) {
	if s.saved && s.other != nil {
		if s.readsAfterSave == 1 {
			other := s.other
			s.other = nil
			if err := s.stubCredentialStore.Save(ctx, other); err != nil {
				return nil, err
			}
		}
		s.readsAfterSave++
	}
	return s.stubCredentialStore.GetByCredentialID(ctx, credID)
}

// TestPasskeyRollback_KeepsOtherRegistrationsRecord: a registration whose
// enrollment fails rolls back only the record it wrote. When the credential
// ID now holds another registration's record, that record survives.
func TestPasskeyRollback_KeepsOtherRegistrationsRecord(t *testing.T) {
	t.Parallel()
	credID := []byte{5, 4, 3}
	other := testCredential(7, credID)
	other.PublicKey = []byte("bob's public key")
	inner := &replacingCredentialStore{stubCredentialStore: newStubCredentialStore(), other: other}
	factors := &listingAuthFactorClient{}
	factors.addErr = errors.New("factor store unavailable")
	wt := newHeldTestWriteThrough(t, inner, factors)

	mine := testCredential(42, credID)
	mine.PublicKey = []byte("alice's public key")
	err := wt.Save(context.Background(), mine)
	var enroll *WebAuthnFactorEnrollError
	if !errors.As(err, &enroll) {
		t.Fatalf("error = %v, want *WebAuthnFactorEnrollError", err)
	}
	if enroll.Compensated {
		t.Error("a rollback that left another registration's record must not report it was rolled back")
	}
	stored, gerr := inner.GetByCredentialID(context.Background(), credID)
	if gerr != nil {
		t.Fatalf("the other registration's record was deleted by this one's rollback: %v", gerr)
	}
	if !bytes.Equal(stored.UserID, testUserHandle(7)) {
		t.Fatalf("stored user handle = %x, want user 7's", stored.UserID)
	}
}
