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

package testutil

import (
	"context"
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

func mtlsFactor(cred string) *qrdbsdk.AuthFactor {
	return &qrdbsdk.AuthFactor{Type: qrdbsdk.AuthFactorMTLS, Credential: []byte(cred)}
}

func TestMemoryUserAuthFactors_AddRefusesInvalidAndInjectedErrors(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	for name, tc := range map[string]struct {
		user   uint64
		factor *qrdbsdk.AuthFactor
	}{
		"nil factor":       {1, nil},
		"empty credential": {1, &qrdbsdk.AuthFactor{Type: qrdbsdk.AuthFactorMTLS}},
		"zero user":        {0, mtlsFactor("c")},
	} {
		if err := m.Add(ctx, tc.user, tc.factor); !errors.Is(err, qrdbsdk.ErrInvalidFactor) {
			t.Errorf("%s: Add = %v, want ErrInvalidFactor", name, err)
		}
	}

	injected := errors.New("injected")
	m.AddErr = injected
	if err := m.Add(ctx, 1, mtlsFactor("c")); !errors.Is(err, injected) {
		t.Fatalf("Add with AddErr = %v, want the injected error", err)
	}
	if v, _ := m.FactorSetVersion(ctx, 1); v != 0 {
		t.Fatalf("a refused add moved the version to %d", v)
	}
}

func TestMemoryUserAuthFactors_AddIndexesCredentialAndSPKI(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	f := mtlsFactor("cert")
	f.SPKICredential = []byte("spki")
	if err := m.Add(ctx, 7, f); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if f.ID != "factor-1" || f.RegisteredAt.IsZero() {
		t.Fatalf("Add did not stamp the caller's factor: id=%q registered=%v", f.ID, f.RegisteredAt)
	}

	for _, key := range []string{"cert", "spki"} {
		got, err := m.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, []byte(key))
		if err != nil || got.ID != f.ID || got.UserID != 7 {
			t.Fatalf("lookup by %q = %+v, %v", key, got, err)
		}
	}
	// The index key is the credential hash, so a near-miss credential is not found.
	if _, err := m.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, []byte("cert ")); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("lookup of a different credential = %v, want ErrFactorNotFound", err)
	}
	// The type is part of the index key.
	if _, err := m.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorPIV, []byte("cert")); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("lookup under another type = %v, want ErrFactorNotFound", err)
	}

	// A duplicate credential or a duplicate SPKI credential is refused.
	dupSPKI := mtlsFactor("other-cert")
	dupSPKI.SPKICredential = []byte("spki")
	for _, dup := range []*qrdbsdk.AuthFactor{mtlsFactor("cert"), dupSPKI} {
		err := m.Add(ctx, 8, dup)
		var exists *FactorAlreadyExistsError
		if !errors.As(err, &exists) || exists.FactorID != f.ID || !errors.Is(err, qrdbsdk.ErrFactorAlreadyExists) {
			t.Fatalf("duplicate add = %v, want FactorAlreadyExistsError for %s", err, f.ID)
		}
		if exists.Error() == "" {
			t.Fatal("FactorAlreadyExistsError has an empty message")
		}
	}

	// A caller-supplied id and registration time are kept.
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	own := &qrdbsdk.AuthFactor{ID: "mine", Type: qrdbsdk.AuthFactorPIV, Credential: []byte("piv"), RegisteredAt: at}
	if err := m.Add(ctx, 7, own); err != nil {
		t.Fatalf("Add with id: %v", err)
	}
	got, err := m.Get(ctx, "mine")
	if err != nil || !got.RegisteredAt.Equal(at) {
		t.Fatalf("Get(mine) = %+v, %v", got, err)
	}
}

func TestMemoryUserAuthFactors_ListGetAndActiveChecks(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	if ok, err := m.HasActiveFactor(ctx, 1); err != nil || ok {
		t.Fatalf("HasActiveFactor on an empty store = %v, %v", ok, err)
	}
	a, b, other := mtlsFactor("a"), mtlsFactor("b"), mtlsFactor("x")
	for _, add := range []struct {
		user uint64
		f    *qrdbsdk.AuthFactor
	}{{1, a}, {1, b}, {2, other}} {
		if err := m.Add(ctx, add.user, add.f); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}

	list, err := m.List(ctx, 1)
	if err != nil || len(list) != 2 {
		t.Fatalf("List(1) = %d factors, %v; want 2", len(list), err)
	}
	for _, f := range list {
		if f.UserID != 1 {
			t.Fatalf("List(1) returned user %d's factor", f.UserID)
		}
	}
	// List returns copies: changing one leaves the store unchanged.
	list[0].Label = "changed"
	again, _ := m.Get(ctx, list[0].ID)
	if again.Label == "changed" {
		t.Fatal("List returned the stored record, not a copy")
	}

	if ok, _ := m.HasActiveFactor(ctx, 1); !ok {
		t.Fatal("HasActiveFactor(1) = false with two active factors")
	}

	_, err = m.Get(ctx, "missing")
	var nf *FactorNotFoundError
	if !errors.As(err, &nf) || nf.FactorID != "missing" || !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Get(missing) = %v", err)
	}
	if nf.Error() != "testutil: factor not found: missing" {
		t.Fatalf("FactorNotFoundError message = %q", nf.Error())
	}
	if (&FactorNotFoundError{}).Error() != "testutil: factor not found" {
		t.Fatal("FactorNotFoundError without an id has the wrong message")
	}
	var nilErr *FactorNotFoundError
	if nilErr.Error() != "testutil: factor not found" {
		t.Fatal("a nil FactorNotFoundError has the wrong message")
	}
}

func TestMemoryUserAuthFactors_RemoveAndLookupRevoked(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	if err := m.Remove(ctx, "missing", false); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Remove(missing) = %v", err)
	}
	a, b := mtlsFactor("a"), mtlsFactor("b")
	_ = m.Add(ctx, 1, a)
	_ = m.Add(ctx, 1, b)
	v0, _ := m.FactorSetVersion(ctx, 1)

	if err := m.Remove(ctx, a.ID, false); err != nil {
		t.Fatalf("Remove of a non-last factor: %v", err)
	}
	if v, _ := m.FactorSetVersion(ctx, 1); v != v0+1 {
		t.Fatalf("Remove moved the version to %d, want %d", v, v0+1)
	}
	_, err := m.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, []byte("a"))
	var revoked *qrdbsdk.FactorRevokedError
	if !errors.As(err, &revoked) || revoked.FactorID != a.ID {
		t.Fatalf("lookup of a revoked factor = %v, want FactorRevokedError", err)
	}

	// The last active factor is refused without force, and stays active.
	err = m.Remove(ctx, b.ID, false)
	var last *qrdbsdk.LastFactorError
	if !errors.As(err, &last) || last.FactorID != b.ID || last.UserID != 1 {
		t.Fatalf("Remove of the last factor = %v, want LastFactorError", err)
	}
	if ok, _ := m.HasActiveFactor(ctx, 1); !ok {
		t.Fatal("a refused removal revoked the last factor")
	}
	if err := m.Remove(ctx, b.ID, true); err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if ok, _ := m.HasActiveFactor(ctx, 1); ok {
		t.Fatal("HasActiveFactor = true after every factor was revoked")
	}
}

func TestMemoryUserAuthFactors_RotateRelabelMarkUsed(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	if err := m.Rotate(ctx, "missing", mtlsFactor("n")); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Rotate(missing) = %v", err)
	}
	old := mtlsFactor("old")
	_ = m.Add(ctx, 3, old)

	// A new factor colliding with an enrolled credential fails the rotation
	// and leaves the old factor active.
	if err := m.Rotate(ctx, old.ID, mtlsFactor("old")); !errors.Is(err, qrdbsdk.ErrFactorAlreadyExists) {
		t.Fatalf("Rotate onto a duplicate = %v", err)
	}
	if got, _ := m.Get(ctx, old.ID); !got.IsActive() {
		t.Fatal("a failed rotation revoked the old factor")
	}

	next := mtlsFactor("new")
	if err := m.Rotate(ctx, old.ID, next); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if next.UserID != 3 {
		t.Fatalf("Rotate did not give the new factor the old owner: %d", next.UserID)
	}
	if got, _ := m.Get(ctx, old.ID); got.IsActive() {
		t.Fatal("Rotate left the old factor active")
	}

	if err := m.Relabel(ctx, "missing", "x"); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Relabel(missing) = %v", err)
	}
	if err := m.Relabel(ctx, next.ID, "work key"); err != nil {
		t.Fatalf("Relabel: %v", err)
	}
	ts := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := m.MarkUsed(ctx, "missing", ts); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("MarkUsed(missing) = %v", err)
	}
	if err := m.MarkUsed(ctx, next.ID, ts); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	got, _ := m.Get(ctx, next.ID)
	if got.Label != "work key" || got.LastUsedAt == nil || !got.LastUsedAt.Equal(ts) {
		t.Fatalf("after Relabel and MarkUsed: label=%q lastUsed=%v", got.Label, got.LastUsedAt)
	}
}

func TestMemoryUserAuthFactors_AttestedWrites(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	bad := qrdbsdk.VerifiedAttestation{Level: "bogus"}
	if err := m.AddAttested(ctx, 1, mtlsFactor("a"), bad); !errors.Is(err, qrdbsdk.ErrInvalidAttestation) {
		t.Fatalf("AddAttested with an invalid level = %v", err)
	}
	if err := m.RotateAttested(ctx, "x", mtlsFactor("a"), bad); !errors.Is(err, qrdbsdk.ErrInvalidAttestation) {
		t.Fatalf("RotateAttested with an invalid level = %v", err)
	}
	if list, _ := m.List(ctx, 1); len(list) != 0 {
		t.Fatal("an invalid attestation enrolled a factor")
	}

	f := mtlsFactor("a")
	f.Metadata = map[string]string{"k": "v"}
	hw := qrdbsdk.VerifiedAttestation{Level: qrdbsdk.AttestationLevelHardware, AAGUID: "abcd"}
	if err := m.AddAttested(ctx, 1, f, hw); err != nil {
		t.Fatalf("AddAttested: %v", err)
	}
	got, _ := m.Get(ctx, f.ID)
	if got.Metadata["k"] != "v" ||
		got.Metadata[qrdbsdk.MetadataAttestLevel] != string(qrdbsdk.AttestationLevelHardware) ||
		got.Metadata[qrdbsdk.MetadataAttestAAGUID] != "abcd" {
		t.Fatalf("AddAttested metadata = %v", got.Metadata)
	}

	n := mtlsFactor("b")
	sw := qrdbsdk.VerifiedAttestation{Level: qrdbsdk.AttestationLevelSoftware}
	if err := m.RotateAttested(ctx, f.ID, n, sw); err != nil {
		t.Fatalf("RotateAttested: %v", err)
	}
	got, _ = m.Get(ctx, n.ID)
	if got.Metadata[qrdbsdk.MetadataAttestLevel] != string(qrdbsdk.AttestationLevelSoftware) {
		t.Fatalf("RotateAttested level = %q", got.Metadata[qrdbsdk.MetadataAttestLevel])
	}
	if _, ok := got.Metadata[qrdbsdk.MetadataAttestAAGUID]; ok {
		t.Fatal("RotateAttested recorded an AAGUID the ceremony did not verify")
	}
}

func TestMemoryUserAuthFactors_AddConditional(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	if _, err := m.AddConditional(ctx, 1, mtlsFactor("a"), qrdbsdk.FactorAddCondition{}); err == nil {
		t.Fatal("AddConditional with no condition set succeeded")
	}
	if _, err := m.AddConditional(ctx, 1, nil, qrdbsdk.FactorAddCondition{NoActiveOfType: true}); !errors.Is(err, qrdbsdk.ErrInvalidFactor) {
		t.Fatalf("AddConditional(nil) = %v", err)
	}

	zero := uint64(0)
	v, err := m.AddConditional(ctx, 1, mtlsFactor("a"), qrdbsdk.FactorAddCondition{ExpectedVersion: &zero})
	if err != nil || v != 1 {
		t.Fatalf("AddConditional at version 0 = %d, %v; want 1", v, err)
	}

	// A stale version is refused.
	_, err = m.AddConditional(ctx, 1, mtlsFactor("b"), qrdbsdk.FactorAddCondition{ExpectedVersion: &zero})
	var cf *qrdbsdk.FactorConditionFailedError
	if !errors.As(err, &cf) || cf.Condition != qrdbsdk.FactorConditionExpectedVersion || cf.CurrentVersion != 1 {
		t.Fatalf("AddConditional at a stale version = %v", err)
	}

	// The one-time claim is refused while an active factor of the type exists.
	_, err = m.AddConditional(ctx, 1, mtlsFactor("c"), qrdbsdk.FactorAddCondition{NoActiveOfType: true})
	if !errors.As(err, &cf) || cf.Condition != qrdbsdk.FactorConditionNoActiveOfType || cf.ExistingFactorID == "" {
		t.Fatalf("AddConditional with an active factor of the type = %v", err)
	}
	if !errors.Is(err, qrdbsdk.ErrFactorConditionFailed) {
		t.Fatalf("FactorConditionFailedError does not unwrap to ErrFactorConditionFailed: %v", err)
	}

	// Another user's factor does not count against the claim.
	if _, err := m.AddConditional(ctx, 2, mtlsFactor("d"), qrdbsdk.FactorAddCondition{NoActiveOfType: true}); err != nil {
		t.Fatalf("AddConditional for another user: %v", err)
	}

	// An add the store refuses after the condition holds returns its error.
	one := uint64(1)
	if _, err := m.AddConditional(ctx, 1, mtlsFactor("a"), qrdbsdk.FactorAddCondition{ExpectedVersion: &one}); !errors.Is(err, qrdbsdk.ErrFactorAlreadyExists) {
		t.Fatalf("AddConditional of a duplicate = %v", err)
	}
}

func TestMemoryUserAuthFactors_Delete(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryUserAuthFactors()

	if err := m.Delete(ctx, "missing", false); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Delete(missing) = %v", err)
	}
	a, b := mtlsFactor("a"), mtlsFactor("b")
	a.SPKICredential = []byte("spki-a")
	_ = m.Add(ctx, 1, a)
	_ = m.Add(ctx, 1, b)

	if err := m.Delete(ctx, a.ID, false); err != nil {
		t.Fatalf("Delete of a non-last factor: %v", err)
	}
	if _, err := m.Get(ctx, a.ID); !errors.Is(err, qrdbsdk.ErrFactorNotFound) {
		t.Fatalf("Get after Delete = %v", err)
	}
	// The index entries go with it, so the credentials can be enrolled again.
	again := mtlsFactor("a")
	again.SPKICredential = []byte("spki-a")
	if err := m.Add(ctx, 1, again); err != nil {
		t.Fatalf("re-enrolling a deleted credential: %v", err)
	}

	if err := m.Remove(ctx, again.ID, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	var revoked *qrdbsdk.FactorRevokedError
	if err := m.Delete(ctx, again.ID, true); !errors.As(err, &revoked) {
		t.Fatalf("Delete of a revoked factor = %v, want FactorRevokedError", err)
	}

	var last *qrdbsdk.LastFactorError
	if err := m.Delete(ctx, b.ID, false); !errors.As(err, &last) {
		t.Fatalf("Delete of the last factor = %v, want LastFactorError", err)
	}
	before, _ := m.FactorSetVersion(ctx, 1)
	if err := m.Delete(ctx, b.ID, true); err != nil {
		t.Fatalf("forced Delete: %v", err)
	}
	if v, _ := m.FactorSetVersion(ctx, 1); v != before+1 {
		t.Fatalf("Delete moved the version to %d, want %d", v, before+1)
	}
}
