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
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// generationRaceKVStore runs a competing bump of the same account between the
// first read of its generation key and the write that follows it, the window
// in which two concurrent logout-alls race.
type generationRaceKVStore struct {
	qrdbsdk.KVStore
	key   string
	other func()
	fired bool // set before other runs, so its own reads do not fire again
}

func (s *generationRaceKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := s.KVStore.Get(ctx, key)
	if key == s.key && !s.fired && s.other != nil {
		s.fired = true
		s.other()
	}
	return v, err
}

func (s *generationRaceKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.KVStore.(tenantCreator).PutIfAbsent(ctx, key, value)
}

func (s *generationRaceKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return s.KVStore.(compareAndSwapKV).CompareAndSwap(ctx, key, expected, next)
}

// TestBumpAccountRevocationGeneration_CompetingBumpsLandOnTheirOwnValues
// pins that a bump which loses its write to a competing bump reads again: the
// two bumps return different generations, and the stored one is the higher.
func TestBumpAccountRevocationGeneration_CompetingBumpsLandOnTheirOwnValues(t *testing.T) {
	ctx := context.Background()
	for _, start := range []string{"absent", "existing"} {
		t.Run(start, func(t *testing.T) {
			kv := &generationRaceKVStore{KVStore: qrdbsdk.NewMemoryKVStore(), key: revocationGenerationKey("acme", refreshUserID)}
			s := NewBackendStorage(kv)
			var base uint64
			if start == "existing" {
				var err error // other is unset, so seeding does not interleave
				if base, err = s.BumpAccountRevocationGeneration(ctx, "acme", refreshUserID); err != nil {
					t.Fatalf("seed bump: %v", err)
				}
			}
			var competing uint64
			var competingErr error
			kv.other = func() {
				competing, competingErr = s.BumpAccountRevocationGeneration(ctx, "acme", refreshUserID)
			}

			outer, err := s.BumpAccountRevocationGeneration(ctx, "acme", refreshUserID)
			if err != nil {
				t.Fatalf("bump: %v", err)
			}
			if competingErr != nil {
				t.Fatalf("competing bump: %v", competingErr)
			}
			if competing != base+1 || outer != base+2 {
				t.Fatalf("bumps returned %d and %d, want %d and %d", competing, outer, base+1, base+2)
			}
			stored, err := s.AccountRevocationGeneration(ctx, "acme", refreshUserID)
			if err != nil {
				t.Fatalf("AccountRevocationGeneration: %v", err)
			}
			if stored != base+2 {
				t.Fatalf("stored generation %d, want %d", stored, base+2)
			}
		})
	}
}

// TestBumpAccountRevocationGeneration_ConcurrentBumpsAreDistinct pins that n
// concurrent bumps return n distinct generations and leave the nth stored.
func TestBumpAccountRevocationGeneration_ConcurrentBumpsAreDistinct(t *testing.T) {
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	const n = 16
	results := make([]uint64, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = s.BumpAccountRevocationGeneration(ctx, "acme", refreshUserID)
		}()
	}
	wg.Wait()
	seen := make(map[uint64]bool, n)
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("bump %d: %v", i, errs[i])
		}
		if seen[results[i]] {
			t.Fatalf("two bumps returned generation %d", results[i])
		}
		seen[results[i]] = true
	}
	stored, err := s.AccountRevocationGeneration(ctx, "acme", refreshUserID)
	if err != nil {
		t.Fatalf("AccountRevocationGeneration: %v", err)
	}
	if stored != n {
		t.Fatalf("stored generation %d after %d bumps", stored, n)
	}
}

// TestBumpAccountRevocationGeneration_RefusesAStoreWithoutConditionalWrites
// pins that a kv without compare-and-swap is refused and nothing is written.
func TestBumpAccountRevocationGeneration_RefusesAStoreWithoutConditionalWrites(t *testing.T) {
	ctx := context.Background()
	inner := qrdbsdk.NewMemoryKVStore()
	s := NewBackendStorage(casLessKVStore{KVStore: inner})
	_, err := s.BumpAccountRevocationGeneration(ctx, "acme", refreshUserID)
	if !errors.Is(err, errRevocationGenerationUnsupported) {
		t.Fatalf("bump on a store without compare-and-swap: %v, want the unsupported refusal", err)
	}
	stored, err := s.AccountRevocationGeneration(ctx, "acme", refreshUserID)
	if err != nil {
		t.Fatalf("AccountRevocationGeneration: %v", err)
	}
	if stored != 0 {
		t.Fatalf("a refused bump stored generation %d", stored)
	}
}
