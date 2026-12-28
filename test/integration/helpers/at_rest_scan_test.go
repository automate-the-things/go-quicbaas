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

//go:build integration

package helpers

import (
	"bytes"
	"context"
	"encoding/base64"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
)

// atRestMapStore is an in-memory store that keeps every value as written.
type atRestMapStore map[string][]byte

func (s atRestMapStore) Put(_ context.Context, key string, value []byte) error {
	s[key] = bytes.Clone(value)
	return nil
}

func (s atRestMapStore) Get(_ context.Context, key string) ([]byte, error) {
	value, ok := s[key]
	if !ok {
		return nil, &errors.QBError{Code: errors.ErrNotFound, Op: "atRestMapStore.Get", Err: interfaces.ErrKeyNotFound}
	}
	return value, nil
}

func (s atRestMapStore) Delete(_ context.Context, key string) error {
	delete(s, key)
	return nil
}

func (s atRestMapStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	keys, err := s.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := fn(key, s[key]); err != nil {
			return err
		}
	}
	return nil
}

func (s atRestMapStore) List(_ context.Context, prefix string) ([]string, error) {
	var keys []string
	for key := range s {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// storedSecretRecords stores payload as a secret through the real backend and
// returns everything it wrote.
func storedSecretRecords(t *testing.T, payload string) []byte {
	t.Helper()
	store := atRestMapStore{}
	err := secrets.NewKVBackend(store).Store(context.Background(), "app/canary", map[string][]byte{"data": []byte(payload)}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, store)
	var all [][]byte
	for _, value := range store {
		all = append(all, value)
	}
	return bytes.Join(all, []byte("\n"))
}

func holdsNeedle(data []byte, needles [][]byte) bool {
	for _, needle := range needles {
		if bytes.Contains(data, needle) {
			return true
		}
	}
	return false
}

// atRestCanaries have lengths that leave every remainder modulo 3.
var atRestCanaries = []string{
	"plaintext-canary-v-1",
	"plaintext-canary-v-12",
	"plaintext-canary-v-123",
	"plaintext-canary-v-1234567890123",
}

// atRestFields put the value at every position modulo 3 of the payload.
var atRestFields = []string{"value", "secret", "api_key"}

func TestAtRestNeedles_FindTheStoredRecord(t *testing.T) {
	positions := map[int]bool{}
	for _, field := range atRestFields {
		prefix := `{"` + field + `":"`
		positions[len(prefix)%3] = true
		for _, canary := range atRestCanaries {
			record := storedSecretRecords(t, prefix+canary+`"}`)
			require.True(t, holdsNeedle(record, AtRestNeedles(canary)), "field %q, canary %q: no needle is in the record %s", field, canary, record)
		}
	}
	require.Len(t, positions, 3, "the fields must cover every position modulo 3")

	// The CLI stores {"value":"<canary>"}. The base64 text of the canary alone
	// is not part of that record, because 10 bytes precede the canary.
	for _, canary := range atRestCanaries {
		record := storedSecretRecords(t, `{"value":"`+canary+`"}`)
		require.NotContains(t, string(record), canary)
		require.NotContains(t, string(record), base64.StdEncoding.EncodeToString([]byte(canary)))
	}
}

func TestAtRestNeedles_NoFalseHit(t *testing.T) {
	for _, field := range atRestFields {
		for _, canary := range atRestCanaries {
			other := strings.Repeat("x", len(canary))
			record := storedSecretRecords(t, `{"`+field+`":"`+other+`"}`)
			require.False(t, holdsNeedle(record, AtRestNeedles(canary)), "field %q, canary %q: a needle is in the record %s", field, canary, record)
		}
	}
}
