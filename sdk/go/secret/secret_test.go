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

package secret_test

import (
	"bytes"
	"context"
	"testing"

	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/secret"
)

// Compile-time proof SecretValue, ResolvedStrategy and NewSecretValue are the
// go-qrdb ones, so a value built through this SDK is what a qrdb
// ConfigProcessor fills and a qrdb resolver returns.
var (
	_ qrdbsecret.SecretValue      = secret.SecretValue{}
	_ secret.SecretValue          = qrdbsecret.SecretValue{}
	_ qrdbsecret.ResolvedStrategy = secret.StrategyLiteral
	_ secret.ResolvedStrategy     = qrdbsecret.StrategyLiteral

	_ func(context.Context, string, []byte, qrdbsecret.ResolvedStrategy) (*qrdbsecret.SecretValue, error) = secret.NewSecretValue
)

// TestStrategyConstants_AreTheGoQRDBValues pins every resolved strategy to the
// go-qrdb value, so a consumer branching on SecretValue.Strategy sees the
// strategy the resolver recorded.
func TestStrategyConstants_AreTheGoQRDBValues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		local, up secret.ResolvedStrategy
	}{
		{"StrategyLiteral", secret.StrategyLiteral, qrdbsecret.StrategyLiteral},
		{"StrategyCredential", secret.StrategyCredential, qrdbsecret.StrategyCredential},
		{"StrategyLocalKMS", secret.StrategyLocalKMS, qrdbsecret.StrategyLocalKMS},
		{"StrategyRemoteKMS", secret.StrategyRemoteKMS, qrdbsecret.StrategyRemoteKMS},
		{"StrategyAutoGen", secret.StrategyAutoGen, qrdbsecret.StrategyAutoGen},
	} {
		if tc.local != tc.up {
			t.Errorf("%s = %q, want go-qrdb %q", tc.name, tc.local, tc.up)
		}
	}
}

// TestNewSecretValue_SealsAndKeepsMetadata proves the re-exported constructor
// seals the plaintext, leaves the caller's slice intact and records the
// reference and strategy it was given.
func TestNewSecretValue_SealsAndKeepsMetadata(t *testing.T) {
	plaintext := []byte("db-password")
	value, err := secret.NewSecretValue(context.Background(), "credential://db-password", plaintext, secret.StrategyCredential)
	if err != nil {
		t.Fatalf("NewSecretValue: %v", err)
	}
	defer value.Clear()

	if err := value.WithBytes(context.Background(), func(got []byte) error {
		if !bytes.Equal(got, []byte("db-password")) {
			t.Fatal("WithBytes did not hand out the sealed plaintext")
		}
		return nil
	}); err != nil {
		t.Fatalf("WithBytes: %v", err)
	}
	if !bytes.Equal(plaintext, []byte("db-password")) {
		t.Fatal("NewSecretValue modified the caller's slice")
	}
	if value.Raw != "credential://db-password" || value.Strategy != secret.StrategyCredential {
		t.Fatalf("metadata = (%q, %q), want the reference and strategy given", value.Raw, value.Strategy)
	}
}

// openedLen reports the length of the plaintext v's accessor hands out.
func openedLen(t *testing.T, v *secret.SecretValue) int {
	t.Helper()
	n := -1
	if err := v.WithBytes(context.Background(), func(b []byte) error {
		n = len(b)
		return nil
	}); err != nil {
		t.Fatalf("WithBytes: %v", err)
	}
	return n
}

// TestNewSecretValue_EmptyValueHoldsNothing proves an empty plaintext yields a
// value whose accessor reports empty, and that Clear leaves nothing behind.
func TestNewSecretValue_EmptyValueHoldsNothing(t *testing.T) {
	ctx := context.Background()
	value, err := secret.NewSecretValue(ctx, "literal://", nil, secret.StrategyLiteral)
	if err != nil {
		t.Fatalf("NewSecretValue(empty): %v", err)
	}
	if n := openedLen(t, value); n != 0 {
		t.Fatal("an empty value must report empty")
	}

	sealed, err := secret.NewSecretValue(ctx, "literal://x", []byte("x"), secret.StrategyLiteral)
	if err != nil {
		t.Fatalf("NewSecretValue: %v", err)
	}
	sealed.Clear()
	if n := openedLen(t, sealed); n != 0 {
		t.Fatal("a cleared value must report empty")
	}
}
