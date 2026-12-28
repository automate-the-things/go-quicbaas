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

package xkms_test

import (
	"bytes"
	"context"
	"reflect"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms"
)

// Compile-time proof the peer aliases are the go-xkms types, not lookalikes:
// a value of the upstream type must be assignable to the alias and back.
var (
	_ xkms.PeerAttestationVerifier     = xkmssdk.PeerAttestationVerifier(nil)
	_ xkmssdk.PeerEvidence             = xkms.PeerEvidence{}
	_ xkmssdk.PeerPolicy               = xkms.PeerPolicy{}
	_ xkmssdk.PeerVerdict              = xkms.PeerVerdict{}
	_ xkmssdk.PeerChecks               = xkms.PeerChecks{}
	_ xkmssdk.PeerClockInfo            = xkms.PeerClockInfo{}
	_ xkmssdk.PeerFailureClass         = xkms.PeerFailureNone
	_ *xkmssdk.PeerPolicyError         = (*xkms.PeerPolicyError)(nil)
	_ *xkmssdk.PeerContextError        = (*xkms.PeerContextError)(nil)
	_ *xkmssdk.PeerChannelBindingError = (*xkms.PeerChannelBindingError)(nil)
)

// TestPeerAliases_CarryTheUpstreamValues pins the constants and functions to
// their go-xkms values. The failure classes and the channel-binding label are
// wire-visible: a verifier and an attester disagreeing on either would fail
// every attestation while both still "spoke" the primitive.
func TestPeerAliases_CarryTheUpstreamValues(t *testing.T) {
	if xkms.PeerFailureNone != xkmssdk.PeerFailureNone ||
		xkms.PeerFailureAbsence != xkmssdk.PeerFailureAbsence ||
		xkms.PeerFailureCryptographic != xkmssdk.PeerFailureCryptographic {
		t.Fatal("failure classes differ from upstream")
	}
	if xkms.PeerFailureAbsence == xkms.PeerFailureCryptographic {
		t.Fatal("absence and cryptographic failure must be distinct classes")
	}
	if xkms.PeerChannelBindingExporterLabel != xkmssdk.PeerChannelBindingExporterLabel ||
		xkms.PeerChannelBindingLength != xkmssdk.PeerChannelBindingLength {
		t.Fatal("channel-binding constants differ from upstream")
	}
	if xkms.PeerChannelBindingLength != 32 {
		t.Fatalf("PeerChannelBindingLength = %d, want 32 (SHA-256 exporter output)", xkms.PeerChannelBindingLength)
	}

	nonce := []byte("nonce-0123456789abcdef")
	binding := bytes.Repeat([]byte{0xab}, xkms.PeerChannelBindingLength)
	if got, want := xkms.PeerQualifyingData(nonce, binding), xkmssdk.PeerQualifyingData(nonce, binding); !bytes.Equal(got, want) {
		t.Fatalf("PeerQualifyingData diverged from upstream: %x vs %x", got, want)
	}
	if xkms.NewPeerAttestationVerifier(xkms.WithPeerVerifierClock(nil)) == nil {
		t.Fatal("NewPeerAttestationVerifier returned nil")
	}
}

// TestPeerChannelBinding_RefusesNilState proves the aliased function is the
// real one: a nil TLS state is a typed refusal, never a derived binding.
func TestPeerChannelBinding_RefusesNilState(t *testing.T) {
	if _, err := xkms.PeerChannelBinding(nil); err == nil {
		t.Fatal("PeerChannelBinding(nil) must fail")
	}
}

// TestPeerVerifierClock_IsUpstreamOption holds the clock option to go-xkms:
// the option type is the upstream one in both directions, and a verifier built
// through this package reads the clock it was given, so its verdict is the
// upstream verifier's. The evidence carries no quote and is refused; the
// verdict still records the clock in VerifiedAt and in the freshness check.
func TestPeerVerifierClock_IsUpstreamOption(t *testing.T) {
	fixed := time.Date(2001, time.February, 3, 4, 5, 6, 0, time.UTC)
	clock := func() time.Time { return fixed }

	var local xkms.PeerVerifierOption = xkmssdk.WithPeerVerifierClock(clock)
	var upstream xkmssdk.PeerVerifierOption = xkms.WithPeerVerifierClock(clock)
	if got, want := reflect.TypeOf(local), reflect.TypeOf(upstream); got != want {
		t.Fatalf("PeerVerifierOption is %v, want the go-xkms type %v", got, want)
	}

	policy := xkms.PeerPolicy{MaxEvidenceAge: time.Hour}
	for _, tt := range []struct {
		name  string
		age   time.Duration
		fresh bool
	}{
		{"evidence inside the maximum age", 30 * time.Minute, true},
		{"evidence past the maximum age", 2 * time.Hour, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			evidence := xkms.PeerEvidence{CollectedAt: fixed.Add(-tt.age)}
			want, err := xkmssdk.NewPeerAttestationVerifier(xkmssdk.WithPeerVerifierClock(clock)).
				Verify(context.Background(), evidence, policy)
			if err != nil {
				t.Fatalf("upstream Verify: %v", err)
			}
			got, err := xkms.NewPeerAttestationVerifier(upstream).
				Verify(context.Background(), evidence, policy)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !got.VerifiedAt.Equal(fixed) {
				t.Errorf("VerifiedAt = %v, want the given clock %v", got.VerifiedAt, fixed)
			}
			if got.EvidenceAge != tt.age || got.Checks.Freshness != tt.fresh {
				t.Errorf("EvidenceAge = %v, Freshness = %v, want %v, %v",
					got.EvidenceAge, got.Checks.Freshness, tt.age, tt.fresh)
			}
			if got.Passed {
				t.Error("evidence without a quote must not pass")
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("verdict differs from upstream:\n got %+v\nwant %+v", got, want)
			}
		})
	}
}

// TestPeerAttestationVerifier_IsUpstreamType proves the verifier interface is
// the go-xkms type itself. Assignability cannot show it: an interface accepts
// any other interface with the same methods.
func TestPeerAttestationVerifier_IsUpstreamType(t *testing.T) {
	got := reflect.TypeOf((*xkms.PeerAttestationVerifier)(nil)).Elem()
	want := reflect.TypeOf((*xkmssdk.PeerAttestationVerifier)(nil)).Elem()
	if got != want {
		t.Fatalf("PeerAttestationVerifier is %v from %s, want the go-xkms type %v from %s",
			got, got.PkgPath(), want, want.PkgPath())
	}
}
