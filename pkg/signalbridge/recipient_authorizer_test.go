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

package signalbridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// recipientRoleTable is a RecipientRoleResolver over a fixed table keyed
// "tenant/subject".
type recipientRoleTable struct {
	roles map[string][]string
	err   error
	calls int
}

func (f *recipientRoleTable) RecipientRoles(_ context.Context, tenantID, subjectID string) ([]string, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.roles[tenantID+"/"+subjectID], nil
}

// recordingNodeAuthorizer is a qrdbsdk.Authorizer that records every
// identity it is asked about and answers deny[subject].
type recordingNodeAuthorizer struct {
	deny     map[string]error
	calls    int
	got      []qrdbsdk.Identity
	targets  []string
	resource string
	action   string
}

func (f *recordingNodeAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	f.calls++
	target, _ := qrdbsdk.TenantFromContext(ctx)
	f.targets = append(f.targets, target)
	f.got = append(f.got, *identity)
	f.resource = resource
	f.action = action
	return f.deny[identity.Subject]
}

func newTestRecipientAuthorizer(t *testing.T, roles *recipientRoleTable, authz *recordingNodeAuthorizer) *PermissionRecipientAuthorizer {
	t.Helper()
	a, err := NewPermissionRecipientAuthorizer(PermissionRecipientAuthorizerConfig{Authorizer: authz, Roles: roles})
	if err != nil {
		t.Fatalf("NewPermissionRecipientAuthorizer: %v", err)
	}
	return a
}

func opsRoleTable() *recipientRoleTable {
	return &recipientRoleTable{roles: map[string][]string{"tenant-1/user-ops": {"role-operator"}}}
}

func TestNewPermissionRecipientAuthorizer_Refuses(t *testing.T) {
	cases := []struct {
		name string
		cfg  PermissionRecipientAuthorizerConfig
	}{
		{"nil authorizer", PermissionRecipientAuthorizerConfig{Roles: &recipientRoleTable{}}},
		{"nil role resolver", PermissionRecipientAuthorizerConfig{Authorizer: &recordingNodeAuthorizer{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewPermissionRecipientAuthorizer(tc.cfg)
			if a != nil {
				t.Fatalf("authorizer = %v, want nil", a)
			}
			if !IsKind(err, ErrKindInvalidInput) {
				t.Fatalf("err = %v, want ErrKindInvalidInput", err)
			}
		})
	}
}

func TestPermissionRecipientAuthorizer_AllowsAHolder(t *testing.T) {
	authz := &recordingNodeAuthorizer{}
	a := newTestRecipientAuthorizer(t, opsRoleTable(), authz)
	ok, err := a.MayReceive(context.Background(), "tenant-1", "user-ops")
	if !ok || err != nil {
		t.Fatalf("MayReceive = %v, %v; want true, nil", ok, err)
	}
	if len(authz.got) != 1 {
		t.Fatalf("identities = %+v, want one", authz.got)
	}
	id := authz.got[0]
	if id.Subject != "user-ops" || id.TenantID != "tenant-1" || len(id.Roles) != 1 || id.Roles[0] != "role-operator" {
		t.Fatalf("identity = %+v", id)
	}
	if got := authz.resource + ":" + authz.action; got != string(permission.SDLCRead) {
		t.Fatalf("permission = %q, want %q", got, permission.SDLCRead)
	}
	// go-qrdb resolves sdlc:read (self-scope) against the context's target
	// tenant; an unbound context targets the system tenant and denies.
	if len(authz.targets) != 1 || authz.targets[0] != "tenant-1" {
		t.Fatalf("target tenants = %v, want the recipient's tenant bound to the context", authz.targets)
	}
}

func TestPermissionRecipientAuthorizer_DenialIsFalseWithoutError(t *testing.T) {
	cases := []struct {
		name string
		deny error
	}{
		{"rbac", &qrdbsdk.PermissionDeniedError{Resource: "sdlc", Action: "read", Subject: "user-ops"}},
		{"abac", &qrdbsdk.ABACPolicyDeniedError{Policy: "no-night-pages", Rule: "r1"}},
		{"wrapped rbac", fmt.Errorf("node: %w", &qrdbsdk.PermissionDeniedError{Subject: "user-ops"})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			authz := &recordingNodeAuthorizer{deny: map[string]error{"user-ops": tc.deny}}
			a := newTestRecipientAuthorizer(t, opsRoleTable(), authz)
			ok, err := a.MayReceive(context.Background(), "tenant-1", "user-ops")
			if ok || err != nil {
				t.Fatalf("MayReceive = %v, %v; want false, nil", ok, err)
			}
		})
	}
}

func TestPermissionRecipientAuthorizer_UndecidedCheckFailsClosed(t *testing.T) {
	cause := errors.New("node authorizer unavailable")
	authz := &recordingNodeAuthorizer{deny: map[string]error{"user-ops": cause}}
	a := newTestRecipientAuthorizer(t, opsRoleTable(), authz)
	ok, err := a.MayReceive(context.Background(), "tenant-1", "user-ops")
	if ok {
		t.Fatal("MayReceive = true, want false")
	}
	if !IsKind(err, ErrKindUnauthorized) {
		t.Fatalf("err = %v, want ErrKindUnauthorized", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want it to wrap %v", err, cause)
	}
	if strings.Contains(err.Error(), "role-operator") {
		t.Fatalf("err %q names a role id", err.Error())
	}
}

func TestPermissionRecipientAuthorizer_NoRolesNoGrant(t *testing.T) {
	authz := &recordingNodeAuthorizer{}
	a := newTestRecipientAuthorizer(t, opsRoleTable(), authz)
	ok, err := a.MayReceive(context.Background(), "tenant-1", "user-unknown")
	if ok || err != nil {
		t.Fatalf("MayReceive = %v, %v; want false, nil", ok, err)
	}
	if authz.calls != 0 {
		t.Fatalf("authorizer calls = %d, want 0", authz.calls)
	}
}

func TestPermissionRecipientAuthorizer_RoleLookupErrorFailsClosed(t *testing.T) {
	roles := opsRoleTable()
	roles.err = errors.New("user store unavailable")
	authz := &recordingNodeAuthorizer{}
	a := newTestRecipientAuthorizer(t, roles, authz)
	ok, err := a.MayReceive(context.Background(), "tenant-1", "user-ops")
	if ok {
		t.Fatal("MayReceive = true, want false")
	}
	if !IsKind(err, ErrKindStorage) {
		t.Fatalf("err = %v, want ErrKindStorage", err)
	}
	if authz.calls != 0 {
		t.Fatalf("authorizer calls = %d, want 0", authz.calls)
	}
}

func TestPermissionRecipientAuthorizer_RefusesEmptyIDs(t *testing.T) {
	cases := []struct {
		name, tenantID, subjectID string
	}{
		{"empty tenant", "", "user-ops"},
		{"empty subject", "tenant-1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			roles := opsRoleTable()
			authz := &recordingNodeAuthorizer{}
			a := newTestRecipientAuthorizer(t, roles, authz)
			ok, err := a.MayReceive(context.Background(), tc.tenantID, tc.subjectID)
			if ok {
				t.Fatal("MayReceive = true, want false")
			}
			if !IsKind(err, ErrKindInvalidInput) {
				t.Fatalf("err = %v, want ErrKindInvalidInput", err)
			}
			if roles.calls != 0 || authz.calls != 0 {
				t.Fatalf("role lookups = %d, authorizer calls = %d; want 0, 0", roles.calls, authz.calls)
			}
		})
	}
}

func TestPermissionRecipientAuthorizer_GatesNotifyChannel(t *testing.T) {
	roles := &recipientRoleTable{roles: map[string][]string{
		"tenant-1/user-ops":    {"role-operator"},
		"tenant-1/user-viewer": {"role-viewer"},
	}}
	authz := &recordingNodeAuthorizer{deny: map[string]error{
		"user-viewer": &qrdbsdk.PermissionDeniedError{Resource: "sdlc", Action: "read", Subject: "user-viewer"},
	}}
	a := newTestRecipientAuthorizer(t, roles, authz)
	viewer := NotifyTarget{ConversationID: "aci-viewer", Kind: ConversationDM, SubjectID: "user-viewer"}

	sender := &fakeSender{}
	ch, err := NewNotifyChannel(NotifyChannelConfig{
		Sender:     sender,
		Authorizer: a,
		Targets:    []NotifyTarget{opsTarget(), viewer},
	})
	if err != nil {
		t.Fatalf("NewNotifyChannel: %v", err)
	}
	if err := ch.Deliver(context.Background(), testNotification()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}
	if len(sender.sends) != 1 || sender.sends[0].ConversationID != "aci-ops" {
		t.Fatalf("sends: %+v", sender.sends)
	}

	viewerSender := &fakeSender{}
	viewerOnly, err := NewNotifyChannel(NotifyChannelConfig{
		Sender:     viewerSender,
		Authorizer: a,
		Targets:    []NotifyTarget{viewer},
	})
	if err != nil {
		t.Fatalf("NewNotifyChannel: %v", err)
	}
	if err := viewerOnly.Deliver(context.Background(), testNotification()); !IsKind(err, ErrKindUnauthorized) {
		t.Fatalf("Deliver = %v, want ErrKindUnauthorized", err)
	}
	if len(viewerSender.sends) != 0 {
		t.Fatalf("sends: %+v, want none", viewerSender.sends)
	}
}
