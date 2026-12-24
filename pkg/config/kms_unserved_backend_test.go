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

package config

import (
	"errors"
	"strings"
	"testing"
)

var unservedBackends = []BackendType{BackendTypeSymmetric, BackendTypePhone}

const unservedReason = "no factory in this server builds it"

func assertUnservedRefusal(t *testing.T, err error, field string, bt BackendType) {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("Validate() error = %v, want *ValidationError", err)
	}
	if ve.Field != field {
		t.Fatalf("ValidationError.Field = %q, want %q", ve.Field, field)
	}
	if !strings.Contains(ve.Message, string(bt)) || !strings.Contains(ve.Message, unservedReason) {
		t.Fatalf("ValidationError.Message = %q, want it to name %q and say %q", ve.Message, bt, unservedReason)
	}
}

// TestKMSConfig_UnservedBackendRefused proves kms.backend refuses the go-xkms
// names no factory in this server builds, and says why.
func TestKMSConfig_UnservedBackendRefused(t *testing.T) {
	for _, bt := range unservedBackends {
		t.Run(string(bt), func(t *testing.T) {
			if IsValidBackendType(bt) {
				t.Fatalf("IsValidBackendType(%q) = true, want false", bt)
			}
			c := KMSConfig{Enabled: true, Backend: bt}
			assertUnservedRefusal(t, c.Validate(), "kms.backend", bt)
		})
	}
}

// TestCryptoConfig_UnservedBackendRefused proves every crypto backend field
// refuses the unserved names under its own field name.
func TestCryptoConfig_UnservedBackendRefused(t *testing.T) {
	for _, bt := range unservedBackends {
		cases := []struct {
			name  string
			cfg   CryptoConfig
			field string
		}{
			{"backend", CryptoConfig{Backend: bt}, "crypto.backend"},
			{"kms", CryptoConfig{Subsystems: CryptoSubsystemsConfig{KMS: BackendSpec{Backend: bt}}}, "crypto.subsystems.kms.backend"},
			{"ca", CryptoConfig{Subsystems: CryptoSubsystemsConfig{CA: BackendSpec{Backend: bt}}}, "crypto.subsystems.ca.backend"},
			{"pin", CryptoConfig{Subsystems: CryptoSubsystemsConfig{PIN: BackendSpec{Backend: bt}}}, "crypto.subsystems.pin.backend"},
			{"barrier_aead", CryptoConfig{Subsystems: CryptoSubsystemsConfig{BarrierAEAD: BackendSpec{Backend: bt}}}, "crypto.subsystems.barrier_aead.backend"},
		}
		for _, tc := range cases {
			t.Run(string(bt)+"/"+tc.name, func(t *testing.T) {
				assertUnservedRefusal(t, tc.cfg.Validate(), tc.field, bt)
			})
		}
	}
}

// TestKMSConfig_MadeUpBackendMessageUnchanged proves a name go-xkms does not
// define keeps today's message.
func TestKMSConfig_MadeUpBackendMessageUnchanged(t *testing.T) {
	c := KMSConfig{Enabled: true, Backend: "nope"}
	var ve *ValidationError
	if err := c.Validate(); !errors.As(err, &ve) {
		t.Fatalf("Validate() error = %v, want *ValidationError", err)
	}
	if ve.Message != "invalid backend type: nope" {
		t.Fatalf("ValidationError.Message = %q, want %q", ve.Message, "invalid backend type: nope")
	}
}
