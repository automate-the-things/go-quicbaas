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
	"errors"
	"testing"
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
