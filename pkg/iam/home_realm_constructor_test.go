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
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// kvOnlyStore exposes nothing beyond interfaces.KVStore.
type kvOnlyStore struct{ interfaces.KVStore }

// createOnlyStore adds the guarded create but not the guarded swap.
type createOnlyStore struct{ interfaces.KVStore }

func (s createOnlyStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return s.KVStore.(tenantCreator).PutIfAbsent(ctx, key, value)
}

// The constructor refuses a non-nil store that lacks the guarded verbs with a
// typed error and no directory, so registration never runs without them.
func TestNewHomeRealmDirectory_RejectsUnguardedStore(t *testing.T) {
	mock := newMockKVStore().(*mockKVStore)
	for name, store := range map[string]interfaces.KVStore{
		"KVStore only":          kvOnlyStore{KVStore: newHRDStore()},
		"PutIfAbsent, no swap":  createOnlyStore{KVStore: newHRDStore()},
		"mock without the swap": swaplessKV{mock, mock, mock},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := NewHomeRealmDirectory(store)
			if dir != nil {
				t.Fatalf("NewHomeRealmDirectory returned a directory for an unguarded store")
			}
			var invalid *HRDInvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("NewHomeRealmDirectory err = %v, want *HRDInvalidError", err)
			}
		})
	}
}
