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
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestCheckAttestationRestrictions(t *testing.T) {
	zeros := make([]byte, 32)
	ones := bytes.Repeat([]byte{0x01}, 32)

	tests := []struct {
		name        string
		opts        []AuthHandlerOption
		cfg         RegistryAttestationConfig
		restriction string
	}{
		{
			name: "equal restrictions",
			opts: []AuthHandlerOption{WithRequiredPCRs(map[int][]byte{0: zeros}), WithAllowedAIKs([]string{"a"})},
			cfg:  RegistryAttestationConfig{RequiredPCRs: map[int][]byte{0: zeros}, AllowedAIKs: []string{"a", "b"}},
		},
		{
			name:        "missing PCR",
			opts:        []AuthHandlerOption{WithRequiredPCRs(map[int][]byte{0: zeros})},
			cfg:         RegistryAttestationConfig{RequiredPCRs: map[int][]byte{0: zeros, 7: zeros}},
			restriction: "required_pcrs",
		},
		{
			name:        "different PCR bytes",
			opts:        []AuthHandlerOption{WithRequiredPCRs(map[int][]byte{0: zeros})},
			cfg:         RegistryAttestationConfig{RequiredPCRs: map[int][]byte{0: ones}},
			restriction: "required_pcrs",
		},
		{
			name:        "AIK allowlist absent",
			cfg:         RegistryAttestationConfig{AllowedAIKs: []string{"a"}},
			restriction: "allowed_aiks",
		},
		{
			name:        "AIK allowlist wider than cfg",
			opts:        []AuthHandlerOption{WithAllowedAIKs([]string{"a", "b"})},
			cfg:         RegistryAttestationConfig{AllowedAIKs: []string{"a"}},
			restriction: "allowed_aiks",
		},
		{
			name:        "challenge outlives a shorter quote max age",
			opts:        []AuthHandlerOption{WithChallengeTTL(5 * time.Minute)},
			cfg:         RegistryAttestationConfig{NonceValidityDuration: 5 * time.Minute, QuoteMaxAge: time.Minute},
			restriction: "quote_max_age",
		},
		{
			name: "challenge within a shorter quote max age",
			opts: []AuthHandlerOption{WithChallengeTTL(time.Minute)},
			cfg:  RegistryAttestationConfig{NonceValidityDuration: 5 * time.Minute, QuoteMaxAge: time.Minute},
		},
		{
			name:        "longer quote max age keeps the nonce match",
			opts:        []AuthHandlerOption{WithChallengeTTL(time.Minute)},
			cfg:         RegistryAttestationConfig{NonceValidityDuration: 5 * time.Minute, QuoteMaxAge: 10 * time.Minute},
			restriction: "nonce_validity_duration",
		},
		{
			name: "empty cfg",
			opts: []AuthHandlerOption{WithRequiredPCRs(map[int][]byte{0: zeros}), WithAllowedAIKs([]string{"a"})},
			cfg:  RegistryAttestationConfig{RequiredPCRs: map[int][]byte{}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &RegistryAuthHandler{}
			for _, opt := range tt.opts {
				opt(h)
			}
			err := h.CheckAttestationRestrictions(tt.cfg)
			if tt.restriction == "" {
				if err != nil {
					t.Fatalf("CheckAttestationRestrictions() = %v, want nil", err)
				}
				return
			}
			var mismatch *AttestationRestrictionMismatchError
			if !errors.As(err, &mismatch) {
				t.Fatalf("CheckAttestationRestrictions() = %v, want *AttestationRestrictionMismatchError", err)
			}
			if mismatch.Restriction != tt.restriction {
				t.Fatalf("Restriction = %q, want %q", mismatch.Restriction, tt.restriction)
			}
			if mismatch.Error() == "" {
				t.Fatal("Error() is empty")
			}
		})
	}
}

// TestLookupSession_EnforcesCurrentRestrictions checks that a session stored
// by a handler with no restrictions is refused by a handler sharing the same
// store whose PCR baseline or AIK allowlist the session does not meet.
func TestLookupSession_EnforcesCurrentRestrictions(t *testing.T) {
	db := newMockQuicBaaSClient()
	ctx := context.Background()
	session := &RegistrySession{
		SessionID:  "shared-session",
		ClientID:   "client-1",
		AIK:        []byte("aik-1"),
		PCRs:       map[int][]byte{0: make([]byte, 32)},
		ValidFrom:  time.Now(),
		ValidUntil: time.Now().Add(time.Hour),
	}
	issuer := &RegistryAuthHandler{sessionManager: NewSessionManager(db, time.Hour)}
	if err := issuer.sessionManager.Store(ctx, session); err != nil {
		t.Fatalf("Store() = %v", err)
	}
	if _, err := issuer.LookupSession(ctx, session.SessionID); err != nil {
		t.Fatalf("unrestricted LookupSession() = %v, want nil", err)
	}

	pcrHandler := &RegistryAuthHandler{sessionManager: NewSessionManager(db, time.Hour)}
	WithRequiredPCRs(map[int][]byte{0: bytes.Repeat([]byte{0x01}, 32)})(pcrHandler)
	var pcrErr PCRMismatchError
	if _, err := pcrHandler.LookupSession(ctx, session.SessionID); !errors.As(err, &pcrErr) {
		t.Fatalf("PCR-restricted LookupSession() = %v, want PCRMismatchError", err)
	}

	aikHandler := &RegistryAuthHandler{sessionManager: NewSessionManager(db, time.Hour)}
	WithAllowedAIKs([]string{"other-fingerprint"})(aikHandler)
	var aikErr AIKNotAllowedError
	if _, err := aikHandler.LookupSession(ctx, session.SessionID); !errors.As(err, &aikErr) {
		t.Fatalf("AIK-restricted LookupSession() = %v, want AIKNotAllowedError", err)
	}
}
