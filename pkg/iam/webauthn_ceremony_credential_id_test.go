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
	"context"
	"testing"
)

// TestWriteThroughSave_RecordsVerifiedCredentialID proves the ceremony hands
// back the ID of the credential it verified, in the form ListCredentials
// reports, alongside the proven level.
func TestWriteThroughSave_RecordsVerifiedCredentialID(t *testing.T) {
	factors := &fakeUserAuthFactorClient{}
	gate := NewWebAuthnAttestationGate(
		WebAuthnAssuranceAny,
		hardwareAllowlist(),
		&stubAdminResolver{admins: map[string]bool{}},
	)
	wt, users, _ := newGatedWriteThrough(t, gate, factors)
	seedUser(t, users, 7, "tenant@example.com", "tenant laptop")

	ctx, recorder := contextWithAttestationRecorder(context.Background())
	cred := attestedCredential(7, []byte{8, 8, 8, 8}, "basic_full", yubiKey5AAGUID)
	if err := wt.Save(ctx, cred); err != nil {
		t.Fatalf("Save: %v", err)
	}

	want := webAuthnCredentialLookupKey([]byte{8, 8, 8, 8})
	if got := recorder.get().CredentialID(); got != want {
		t.Errorf("CredentialID = %q, want %q", got, want)
	}
	if got := recorder.get().Level(); got != AttestLevelSoftware {
		t.Errorf("Level = %q, want %q", got, AttestLevelSoftware)
	}
}

// TestAttestationResult_WithCredentialID covers both receivers: a nil result
// gains only the ID, and a populated one keeps its proof without being
// modified in place.
func TestAttestationResult_WithCredentialID(t *testing.T) {
	var none *AttestationResult
	if got := none.CredentialID(); got != "" {
		t.Errorf("nil CredentialID() = %q, want empty", got)
	}
	onlyID := none.WithCredentialID("abc")
	if got := onlyID.CredentialID(); got != "abc" {
		t.Errorf("CredentialID() = %q, want abc", got)
	}
	if got := onlyID.Level(); got != "" {
		t.Errorf("Level() = %q, want empty", got)
	}
	if onlyID.IsHardware() {
		t.Error("an ID-only result reported hardware")
	}

	original := testHardwareAttestation("x")
	withID := original.WithCredentialID("abc")
	if withID.CredentialID() != "abc" {
		t.Errorf("CredentialID() = %q, want abc", withID.CredentialID())
	}
	if withID.Level() != AttestLevelHardware || withID.AAGUID() != "x" {
		t.Errorf("the copy lost its proof: level %q, aaguid %q", withID.Level(), withID.AAGUID())
	}
	if original.CredentialID() != "" {
		t.Errorf("the original was modified: CredentialID() = %q", original.CredentialID())
	}
}
