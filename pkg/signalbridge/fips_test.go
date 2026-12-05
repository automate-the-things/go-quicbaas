// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"crypto/fips140"
	"errors"
	"testing"
)

// requireFIPSOnlyRefusal fails the test unless err is the typed
// ErrKindUnavailableInFIPSOnlyMode refusal.
func requireFIPSOnlyRefusal(t *testing.T, err error) {
	t.Helper()
	if !IsKind(err, ErrKindUnavailableInFIPSOnlyMode) {
		t.Fatalf("want %s under FIPS 140-only mode, got %v", ErrKindUnavailableInFIPSOnlyMode, err)
	}
}

// fipsOnlyRefused reports whether the process runs in FIPS 140-only mode,
// where the Signal protocol (X25519/XEdDSA) and the RFC 6455 handshake
// (SHA-1) are refused. In that mode it asserts err is the typed refusal, and
// the caller returns; otherwise it returns false and the test runs in full.
func fipsOnlyRefused(t *testing.T, err error) bool {
	t.Helper()
	if !fips140.Enforced() {
		return false
	}
	requireFIPSOnlyRefusal(t, err)
	return true
}

// TestFIPSOnlyRefusal_Gate proves the gate both ways: under FIPS 140-only
// mode it returns the typed refusal naming the op and the primitive, and
// otherwise it returns nil so the operation proceeds.
func TestFIPSOnlyRefusal_Gate(t *testing.T) {
	err := fipsOnlyRefusal("signalbridge.Test.Op", "X25519")
	if fips140.Enforced() {
		requireFIPSOnlyRefusal(t, err)
		var e *Error
		if !errors.As(err, &e) || e.Op != "signalbridge.Test.Op" {
			t.Fatalf("want *Error with op signalbridge.Test.Op, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("want nil outside FIPS 140-only mode, got %v", err)
	}
	// Outside FIPS 140-only mode the gated entry point really runs.
	a := NewLibSignalAdapter()
	if _, err := a.GenerateIdentityKeyPair(); err != nil {
		t.Fatalf("GenerateIdentityKeyPair outside FIPS 140-only mode: %v", err)
	}
}
