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

package ociregistry

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChallengeStore_PerClientCap(t *testing.T) {
	var s challengeStore
	now := time.Now()
	for i := 0; i < maxPendingChallengesPerClient; i++ {
		nonce, err := s.issue("client-a", now, time.Minute)
		require.NoError(t, err, "issue %d", i)
		require.Len(t, nonce, challengeNonceSize)
	}

	_, err := s.issue("client-a", now, time.Minute)
	require.ErrorAs(t, err, &ChallengesSaturatedError{})

	nonce, err := s.issue("client-b", now, time.Minute)
	require.NoError(t, err, "another client still gets a challenge")
	require.NotEmpty(t, nonce)
}

func TestChallengeStore_ConsumedNonceFreesItsSlot(t *testing.T) {
	var s challengeStore
	now := time.Now()
	var first []byte
	for i := 0; i < maxPendingChallengesPerClient; i++ {
		nonce, err := s.issue("client-a", now, time.Minute)
		require.NoError(t, err)
		if i == 0 {
			first = nonce
		}
	}
	_, err := s.issue("client-a", now, time.Minute)
	require.ErrorAs(t, err, &ChallengesSaturatedError{})

	require.Empty(t, s.consume("client-a", first, now))
	_, err = s.issue("client-a", now, time.Minute)
	require.NoError(t, err, "a consumed nonce frees its slot")

	// A consumed nonce cannot be consumed again.
	require.NotEmpty(t, s.consume("client-a", first, now))
}

func TestChallengeStore_GlobalCapAndExpiry(t *testing.T) {
	var s challengeStore
	now := time.Now()
	// Fill the store directly: issuing 65536 challenges one by one scans
	// the whole store on every call. Each client holds one challenge, so
	// no per-client cap is involved.
	s.pending = make(map[string]challenge, maxPendingChallenges)
	s.perClient = make(map[string]int, maxPendingChallenges)
	expiringKey := ""
	for i := 0; i < maxPendingChallenges; i++ {
		id := fmt.Sprintf("client-%d", i)
		key := hex.EncodeToString([]byte(id))
		expires := now.Add(time.Minute)
		if i == 0 {
			expiringKey = key
			expires = now.Add(time.Second)
		}
		s.pending[key] = challenge{clientID: id, expires: expires}
		s.perClient[id]++
	}

	_, err := s.issue("newcomer", now, time.Minute)
	require.ErrorAs(t, err, &ChallengesSaturatedError{}, "the store is full")

	later := now.Add(2 * time.Second)
	nonce, err := s.issue("newcomer", later, time.Minute)
	require.NoError(t, err, "the expired entry frees a slot")
	require.NotEmpty(t, nonce)
	require.Len(t, s.pending, maxPendingChallenges)
	require.NotContains(t, s.pending, expiringKey)
	require.NotContains(t, s.perClient, "client-0")

	_, err = s.issue("another", later, time.Minute)
	require.ErrorAs(t, err, &ChallengesSaturatedError{}, "the store is full again")
}
