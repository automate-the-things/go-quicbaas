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
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

// challengeNonceSize is the size in bytes of a server-issued attestation
// challenge. A TPM quote carries it as its qualifying data.
const challengeNonceSize = 32

// challenge is one issued, not yet consumed attestation nonce.
type challenge struct {
	clientID string
	expires  time.Time
}

// challengeStore issues single-use attestation nonces and consumes them.
// A quote is fresh only when it carries a nonce this store issued to the
// same client, before the nonce expired, and that nobody has presented
// before: a captured quote cannot be replayed, because its nonce is gone
// after its first use. The zero value is ready to use.
type challengeStore struct {
	mu      sync.Mutex
	pending map[string]challenge
	// perClient counts each client's pending challenges.
	perClient map[string]int
}

// maxPendingChallengesPerClient caps the challenges one client may hold
// at once, and maxPendingChallenges the store as a whole, so an identity
// that passes the identity gate cannot grow the store without bound.
const (
	maxPendingChallengesPerClient = 16
	maxPendingChallenges          = 65536
)

// remove deletes the pending challenge under key; the caller holds mu.
func (s *challengeStore) remove(key string, c challenge) {
	delete(s.pending, key)
	if n := s.perClient[c.clientID] - 1; n > 0 {
		s.perClient[c.clientID] = n
	} else {
		delete(s.perClient, c.clientID)
	}
}

// issue returns a fresh nonce for clientID that is valid for ttl.
// crypto/rand.Read never returns an error (since Go 1.24 it crashes the
// program instead).
func (s *challengeStore) issue(clientID string, now time.Time, ttl time.Duration) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]challenge)
	}
	if s.perClient == nil {
		s.perClient = make(map[string]int)
	}
	for k, c := range s.pending {
		if now.After(c.expires) {
			s.remove(k, c)
		}
	}
	if s.perClient[clientID] >= maxPendingChallengesPerClient || len(s.pending) >= maxPendingChallenges {
		return nil, ChallengesSaturatedError{}
	}
	nonce := make([]byte, challengeNonceSize)
	rand.Read(nonce)
	s.pending[hex.EncodeToString(nonce)] = challenge{clientID: clientID, expires: now.Add(ttl)}
	s.perClient[clientID]++
	return nonce, nil
}

// consume removes nonce and reports why it is not a valid challenge for
// clientID, or "" when it is. The nonce is removed whatever the outcome,
// so each one is presented at most once.
func (s *challengeStore) consume(clientID string, nonce []byte, now time.Time) string {
	if len(nonce) == 0 {
		return "missing challenge nonce"
	}
	key := hex.EncodeToString(nonce)
	s.mu.Lock()
	c, ok := s.pending[key]
	if ok {
		s.remove(key, c)
	}
	s.mu.Unlock()
	switch {
	case !ok:
		return "challenge nonce was not issued or was already used"
	case now.After(c.expires):
		return "challenge nonce has expired"
	case subtle.ConstantTimeCompare([]byte(c.clientID), []byte(clientID)) != 1:
		return "challenge nonce was issued to another client"
	}
	return ""
}
