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
	"bytes"
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// hrdTestStore is the in-memory mock store with the guarded swap the
// home-realm directory requires next to its guarded create. It is kept apart
// from mockKVStore so the stores that discover a CompareAndSwap capability by
// type assertion keep their unguarded test path.
type hrdTestStore struct {
	*mockKVStore
}

// newHRDStore returns an empty store a home-realm directory accepts.
func newHRDStore() interfaces.KVStore {
	return &hrdTestStore{mockKVStore: newMockKVStore().(*mockKVStore)}
}

// CompareAndSwap replaces key's value with next only while it holds
// expected; an absent key is left absent.
func (s *hrdTestStore) CompareAndSwap(_ context.Context, key string, expected, next []byte) (bool, error) {
	held, ok := s.data[key]
	if !ok || !bytes.Equal(held, expected) {
		return false, nil
	}
	s.data[key] = append([]byte(nil), next...)
	return true, nil
}
