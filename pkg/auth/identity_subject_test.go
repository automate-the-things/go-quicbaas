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

package auth

import (
	"context"
	"maps"
	"math"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// An identity qrdb built from an mTLS certificate is unmarked, so its subject
// projects as a username, even when the username is all digits or contains
// "@".
func TestSubjectFromIdentity_UnmarkedIsUsername(t *testing.T) {
	for _, name := range []string{"admin", "12345", "operator@example"} {
		subject := SubjectFromIdentity(&qrdbsdk.Identity{
			Subject:  name,
			TenantID: "t1",
			Roles:    []string{"admin"},
		})
		if subject.IDKind != interfaces.SubjectIDUsername || subject.UserID != 0 {
			t.Fatalf("%q: IDKind = %v, UserID = %d, want a username with no user ID", name, subject.IDKind, subject.UserID)
		}
		if subject.ID != name || subject.Username != name || subject.TenantID != "t1" {
			t.Fatalf("%q: projected %+v", name, subject)
		}
		if !subject.Authenticated || len(subject.Roles) != 1 {
			t.Fatalf("%q: projected %+v, want authenticated with roles", name, subject)
		}
	}
}

// A token's sub is the ceremony's email or username; it is classified by what
// it is, never as a user ID, and the verified uid travels separately.
func TestSubjectFromIdentity_TokenSubject(t *testing.T) {
	cases := map[string]struct {
		sub      string
		userID   uint64
		wantKind interfaces.SubjectIDKind
	}{
		"email with uid":            {sub: "alice@example.com", userID: 42, wantKind: interfaces.SubjectIDEmail},
		"numeric username with uid": {sub: "12345", userID: 42, wantKind: interfaces.SubjectIDUsername},
		"uid above 2^53":            {sub: "alice", userID: 1<<53 + 1, wantKind: interfaces.SubjectIDUsername},
		"largest uid":               {sub: "alice", userID: math.MaxUint64, wantKind: interfaces.SubjectIDUsername},
		"username without uid":      {sub: "12345", wantKind: interfaces.SubjectIDUsername},
	}
	for name, tc := range cases {
		subject := SubjectFromIdentity(MarkTokenSubject(&qrdbsdk.Identity{Subject: tc.sub, TenantID: "t1"}, tc.userID))
		if subject.IDKind != tc.wantKind || subject.ID != tc.sub || subject.UserID != tc.userID {
			t.Fatalf("%s: projected %+v, want IDKind %v, ID %q, UserID %d", name, subject, tc.wantKind, tc.sub, tc.userID)
		}
	}
}

// A metadata entry other than the mark must not supply a user ID.
func TestSubjectFromIdentity_ForeignMetadataHasNoUserID(t *testing.T) {
	identity := &qrdbsdk.Identity{
		Subject:  "42",
		Metadata: map[string]string{"quicbaas.subject_kind": "user_id", "factor_type": "webauthn"},
	}
	subject := SubjectFromIdentity(identity)
	if subject.IDKind != interfaces.SubjectIDUsername || subject.UserID != 0 {
		t.Fatalf("projected %+v, want a username with no user ID", subject)
	}
}

// A mark that is not a decimal user id names no account: the subject keeps
// its kind but carries no user ID.
func TestSubjectFromIdentity_MalformedMarkHasNoUserID(t *testing.T) {
	for _, mark := range []string{"", "alice", "-1", "18446744073709551616"} {
		subject := SubjectFromIdentity(&qrdbsdk.Identity{
			Subject:  "alice@example.com",
			Metadata: map[string]string{identityUserIDKey: mark},
		})
		if subject.IDKind != interfaces.SubjectIDEmail || subject.UserID != 0 {
			t.Fatalf("mark %q: projected %+v, want an email with no user ID", mark, subject)
		}
	}
}

// The mark is merged into existing metadata, never replacing it: the login
// session issuer stores the factor type there too.
func TestMarkTokenSubject_KeepsExistingMetadata(t *testing.T) {
	identity := MarkTokenSubject(&qrdbsdk.Identity{
		Subject:  "alice",
		Metadata: map[string]string{"factor_type": "webauthn"},
	}, 42)
	if identity.Metadata["factor_type"] != "webauthn" {
		t.Fatalf("existing metadata lost: %v", identity.Metadata)
	}
	if identity.Metadata[identityUserIDKey] != "42" {
		t.Fatalf("user ID missing: %v", identity.Metadata)
	}
}

func TestMarkTokenSubject_NilIdentity(t *testing.T) {
	if got := MarkTokenSubject(nil, 42); got != nil {
		t.Fatalf("MarkTokenSubject(nil) = %+v, want nil", got)
	}
}

// A verified login claim reaches Metadata, but none can name the account or
// take another entry of the "quicbaas." namespace.
func TestMarkTokenIdentity_ClaimsNeverReplaceTheMark(t *testing.T) {
	claims := map[string]string{
		"auth_method":        "piv",
		identityUserIDKey:    "7",
		"quicbaas.something": "x",
	}
	for _, tc := range []struct {
		userID uint64
		mark   string
	}{{42, "42"}, {0, ""}} {
		identity := MarkTokenIdentity(&qrdbsdk.Identity{
			Subject: "alice", Metadata: map[string]string{"factor_type": "piv"},
		}, tc.userID, claims)
		want := map[string]string{"factor_type": "piv", "auth_method": "piv", identityUserIDKey: tc.mark}
		if !maps.Equal(identity.Metadata, want) {
			t.Errorf("Metadata = %v, want %v", identity.Metadata, want)
		}
		if got := SubjectFromIdentity(identity).UserID; got != tc.userID {
			t.Errorf("UserID = %d, want %d", got, tc.userID)
		}
	}
	if claims[identityUserIDKey] != "7" || len(claims) != 3 {
		t.Errorf("the claims were changed: %v", claims)
	}
	if MarkTokenIdentity(nil, 42, claims) != nil {
		t.Error("a nil identity must stay nil")
	}
}

// The constant entry keeps the attribute map from being empty, wins over an
// entry of the same name, and touches neither input.
func TestWithTokenAttributes(t *testing.T) {
	stored := map[string]string{"department": "eng", identityAuthSourceKey: "forged"}
	identity := &qrdbsdk.Identity{Subject: "alice", Attributes: map[string]string{"department": "old"}}
	got := WithTokenAttributes(identity, stored)
	want := map[string]string{"department": "eng", identityAuthSourceKey: identityAuthSource}
	if got.Subject != "alice" || !maps.Equal(got.Attributes, want) {
		t.Errorf("identity = %+v, want attributes %v", got, want)
	}
	if identity.Attributes["department"] != "old" || stored[identityAuthSourceKey] != "forged" {
		t.Error("an input was changed")
	}
	if got := WithTokenAttributes(identity, nil); len(got.Attributes) != 1 {
		t.Errorf("Attributes = %v, want the constant entry only", got.Attributes)
	}
	if WithTokenAttributes(nil, stored) != nil {
		t.Error("a nil identity must stay nil")
	}
}

func TestIsTokenSubject(t *testing.T) {
	if IsTokenSubject(nil) {
		t.Fatal("IsTokenSubject(nil) = true, want false")
	}
	foreign := &qrdbsdk.Identity{Subject: "admin", Metadata: map[string]string{"tenant_source": "ou"}}
	if IsTokenSubject(foreign) {
		t.Fatal("IsTokenSubject(unmarked) = true, want false")
	}
	for _, uid := range []uint64{0, 42} {
		id := MarkTokenSubject(&qrdbsdk.Identity{Subject: "alice"}, uid)
		if !IsTokenSubject(id) {
			t.Fatalf("IsTokenSubject(MarkTokenSubject(uid %d)) = false, want true", uid)
		}
	}
}

func TestSubjectIDKindOf(t *testing.T) {
	cases := map[string]interfaces.SubjectIDKind{
		"alice@example.com": interfaces.SubjectIDEmail,
		"admin":             interfaces.SubjectIDUsername,
		"12345":             interfaces.SubjectIDUsername,
	}
	for name, want := range cases {
		if got := SubjectIDKindOf(name); got != want {
			t.Fatalf("SubjectIDKindOf(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestIsSystemSubject_OnlySystemTenantID pins #348: only a subject bound to
// the system tenant id is system; an empty tenant is not, although
// qrdbsdk.IsSystemTenant("") is true.
func TestIsSystemSubject_OnlySystemTenantID(t *testing.T) {
	system := interfaces.Subject{ID: "root", TenantID: qrdbsdk.SystemTenantID, Authenticated: true}
	if !IsSystemSubject(system) {
		t.Fatal("IsSystemSubject(system tenant subject) = false, want true")
	}
}

func TestIsSystemSubject_EmptyAndTenantAreNotSystem(t *testing.T) {
	cases := map[string]string{
		"empty tenant": "",
		"tenant":       "acme",
	}
	for name, tenantID := range cases {
		subject := interfaces.Subject{ID: "alice", TenantID: tenantID, Authenticated: true}
		if IsSystemSubject(subject) {
			t.Fatalf("%s: IsSystemSubject(TenantID=%q) = true, want false", name, tenantID)
		}
	}
}

// TestContextWithIdentitySubject_ProjectsSubjectAndTenant proves a verified
// qrdb identity becomes the authenticated Subject and binds its tenant.
func TestContextWithIdentitySubject_ProjectsSubjectAndTenant(t *testing.T) {
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: "tenant-a"})
	ctx = ContextWithIdentitySubject(ctx)

	subject, ok := SubjectFromContext(ctx)
	if !ok || subject.ID != "alice" || !subject.Authenticated || subject.TenantID != "tenant-a" {
		t.Fatalf("subject = %+v, %v", subject, ok)
	}
	if got := PrincipalFromContext(ctx); got != "alice" {
		t.Fatalf("PrincipalFromContext = %q, want alice", got)
	}
	if tenantID, bound := tenantctx.Lookup(ctx); !bound || tenantID != "tenant-a" {
		t.Fatalf("tenant = %q, %v", tenantID, bound)
	}
}

// TestContextWithIdentitySubject_NoIdentityIsUnchanged proves a context
// without a qrdb identity gains no Subject, so a service that needs a
// principal still refuses it.
func TestContextWithIdentitySubject_NoIdentityIsUnchanged(t *testing.T) {
	ctx := context.Background()
	if got := ContextWithIdentitySubject(ctx); got != ctx {
		t.Fatal("a context without an identity must be returned unchanged")
	}
	if got := PrincipalFromContext(ContextWithIdentitySubject(ctx)); got != "" {
		t.Fatalf("PrincipalFromContext = %q, want empty", got)
	}
}
