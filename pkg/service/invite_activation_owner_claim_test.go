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

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam/iamtest"
)

// ownerClaimFixture is a tenant with its administrator role and a pending
// administrator holding a live invite, over a tenant manager that takes the
// first-owner claim.
type ownerClaimFixture struct {
	identity *iam.IdentityStore
	invites  *iamtest.MemoryInviteStore
	userID   uint64
	token    string
}

const ownerClaimTenant = "acme"

func newOwnerClaimFixture(t *testing.T) *ownerClaimFixture {
	t.Helper()
	ctx := context.Background()
	mem := iam.NewMemoryStorage()
	tenants := iam.NewDefaultTenantManager(mem)
	if _, err := tenants.CreateTenant(ctx, iam.CreateTenantOptions{ID: ownerClaimTenant, Name: "Acme"}); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	identity := iam.NewIdentityStore(iam.IdentityStoreOptions{UserStorage: mem, RoleStorage: mem, Tenants: tenants})
	role, err := identity.CreateRole(ctx, ownerClaimTenant, iam.CreateRoleOptions{Name: string(iam.AdminRoleTenantAdmin)})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	user, err := identity.CreateUser(ctx, ownerClaimTenant, iam.CreateUserOptions{
		Email: "admin@example.com", Username: "admin", Roles: []string{role.ID}, Lifecycle: iam.LifecyclePending,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	invites := iamtest.NewMemoryInviteStore()
	token, _, err := invites.Create(ctx, ownerClaimTenant, user.ID, time.Hour)
	if err != nil {
		t.Fatalf("Create invite: %v", err)
	}
	return &ownerClaimFixture{identity: identity, invites: invites, userID: user.ID, token: token}
}

// hold takes the tenant's first-owner claim for another transition.
func (f *ownerClaimFixture) hold(t *testing.T) *iam.TenantOwnerClaim {
	t.Helper()
	claim, err := f.identity.ClaimTenantOwner(context.Background(), ownerClaimTenant, "provision:other", time.Minute)
	if err != nil {
		t.Fatalf("ClaimTenantOwner: %v", err)
	}
	return claim
}

func (f *ownerClaimFixture) lifecycle(t *testing.T) iam.Lifecycle {
	t.Helper()
	user, err := f.identity.GetUser(context.Background(), ownerClaimTenant, f.userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	return user.Lifecycle
}

// TestInviteActivationServiceFIDO2FinishWaitsForTheOwnerClaim refuses an
// administrator's WebAuthn activation while another transition holds the
// tenant's first-owner claim, leaving the user pending and the invite
// usable, and activates the user once the claim is given back.
func TestInviteActivationServiceFIDO2FinishWaitsForTheOwnerClaim(t *testing.T) {
	ctx := context.Background()
	f := newOwnerClaimFixture(t)
	manager := &recordingWebAuthnManager{}
	svc := NewInviteActivationService(&inviteTestSource{invites: f.invites, identity: f.identity, manager: manager})
	held := f.hold(t)

	_, err := svc.ActivateFIDO2Finish(ctx, ownerClaimTenant, f.token, map[string]interface{}{"id": "x"})
	if !errors.Is(err, iam.ErrTenantOwnerClaimed) {
		t.Fatalf("activation while the claim is held: err = %v, want ErrTenantOwnerClaimed", err)
	}
	if manager.finishEmail != "" {
		t.Errorf("the ceremony ran while the claim was held (email %q)", manager.finishEmail)
	}
	if got := f.lifecycle(t); got != iam.LifecyclePending {
		t.Errorf("user lifecycle = %v after a refused activation, want pending", got)
	}
	if _, err := f.invites.Lookup(ctx, ownerClaimTenant, f.token); err != nil {
		t.Errorf("invite not usable after a refused activation: %v", err)
	}

	if err := held.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
	activation, err := svc.ActivateFIDO2Finish(ctx, ownerClaimTenant, f.token, map[string]interface{}{"id": "x"})
	if err != nil {
		t.Fatalf("activation after the claim was given back: %v", err)
	}
	if activation.UserID != f.userID {
		t.Errorf("activation user = %d, want %d", activation.UserID, f.userID)
	}
	if got := f.lifecycle(t); got != iam.LifecycleActive {
		t.Errorf("user lifecycle = %v after activation, want active", got)
	}
	if _, err := f.identity.ClaimTenantOwner(ctx, ownerClaimTenant, "provision:next", time.Minute); err != nil {
		t.Errorf("the activation did not free the claim: %v", err)
	}
}

// pivActivatingStore activates the invite's user and redeems the invite, as
// *iam.PIVActivator does once the certificate is accepted.
type pivActivatingStore struct {
	identity *iam.IdentityStore
	invites  iam.InviteStore
	calls    int
}

func (a *pivActivatingStore) ActivateUser(ctx context.Context, tenantID, token string, _ []byte) (uint64, error) {
	a.calls++
	record, err := a.invites.Lookup(ctx, tenantID, token)
	if err != nil {
		return 0, err
	}
	active := iam.LifecycleActive
	if _, err := a.identity.UpdateUser(ctx, tenantID, record.UserID, iam.UpdateUserOptions{Lifecycle: &active}); err != nil {
		return 0, err
	}
	if _, err := a.invites.Redeem(ctx, tenantID, token); err != nil {
		return 0, err
	}
	return record.UserID, nil
}

// TestInviteActivationServicePIVWaitsForTheOwnerClaim refuses an
// administrator's PIV activation while another transition holds the tenant's
// first-owner claim, before the activator runs, and activates the user once
// the claim is given back.
func TestInviteActivationServicePIVWaitsForTheOwnerClaim(t *testing.T) {
	ctx := context.Background()
	f := newOwnerClaimFixture(t)
	svc, ok := NewInviteActivationService(&inviteTestSource{invites: f.invites, identity: f.identity}).(*inviteActivationService)
	if !ok {
		t.Fatal("NewInviteActivationService did not return *inviteActivationService")
	}
	activator := &pivActivatingStore{identity: f.identity, invites: f.invites}
	held := f.hold(t)

	_, err := svc.activatePIV(ctx, activator, ownerClaimTenant, f.token, []byte("pem"))
	if !errors.Is(err, iam.ErrTenantOwnerClaimed) {
		t.Fatalf("activation while the claim is held: err = %v, want ErrTenantOwnerClaimed", err)
	}
	if activator.calls != 0 {
		t.Errorf("the activator ran %d times while the claim was held, want 0", activator.calls)
	}
	if got := f.lifecycle(t); got != iam.LifecyclePending {
		t.Errorf("user lifecycle = %v after a refused activation, want pending", got)
	}

	if err := held.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
	activation, err := svc.activatePIV(ctx, activator, ownerClaimTenant, f.token, []byte("pem"))
	if err != nil {
		t.Fatalf("activation after the claim was given back: %v", err)
	}
	if activation.UserID != f.userID {
		t.Errorf("activation user = %d, want %d", activation.UserID, f.userID)
	}
	if got := f.lifecycle(t); got != iam.LifecycleActive {
		t.Errorf("user lifecycle = %v after activation, want active", got)
	}
}

// failingPIVActivator fails an activation with errPIVActivation, before or
// after it redeems the invite.
type failingPIVActivator struct {
	invites iam.InviteStore
	redeem  bool
}

var errPIVActivation = errors.New("certificate enrollment failed")

func (a *failingPIVActivator) ActivateUser(ctx context.Context, tenantID, token string, _ []byte) (uint64, error) {
	if a.redeem {
		if _, err := a.invites.Redeem(ctx, tenantID, token); err != nil {
			return 0, err
		}
	}
	return 0, errPIVActivation
}

// TestInviteActivationServicePIVFailureKeepsTheClaimWithAUsableInvite holds
// the first-owner claim of an invite, which the invitee keeps for as long as
// the invite lives, through a failed activation: a spent invite can never use
// the claim again, so it is freed, and an invite that can be retried keeps it.
func TestInviteActivationServicePIVFailureKeepsTheClaimWithAUsableInvite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		redeem bool
	}{
		{name: "failed after redemption frees the tenant", redeem: true},
		{name: "failed before redemption leaves the claim with the invitee", redeem: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newOwnerClaimFixture(t)
			if _, err := f.identity.ClaimTenantOwner(ctx, ownerClaimTenant, iam.TenantOwnerInviteHolder(f.userID), time.Hour); err != nil {
				t.Fatalf("hand the claim to the invitee: %v", err)
			}
			svc, ok := NewInviteActivationService(&inviteTestSource{invites: f.invites, identity: f.identity}).(*inviteActivationService)
			if !ok {
				t.Fatal("NewInviteActivationService did not return *inviteActivationService")
			}

			_, err := svc.activatePIV(ctx, &failingPIVActivator{invites: f.invites, redeem: tc.redeem},
				ownerClaimTenant, f.token, []byte("pem"))
			if !errors.Is(err, errPIVActivation) {
				t.Fatalf("activatePIV: err = %v, want the activator's failure", err)
			}

			_, err = f.identity.ClaimTenantOwner(ctx, ownerClaimTenant, "provision:next", time.Minute)
			if tc.redeem && err != nil {
				t.Fatalf("the spent invite still blocks the tenant: %v", err)
			}
			if !tc.redeem && !errors.Is(err, iam.ErrTenantOwnerClaimed) {
				t.Fatalf("err = %v, want ErrTenantOwnerClaimed: the invite can still be used", err)
			}
		})
	}
}

// TestInviteActivationServiceRefusesASecondFirstOwner refuses an outstanding
// first-owner invite, over PIV and WebAuthn, once the tenant has an active
// owner, before the credential step runs.
func TestInviteActivationServiceRefusesASecondFirstOwner(t *testing.T) {
	ctx := context.Background()
	f := newOwnerClaimFixture(t)
	pending, err := f.identity.GetUser(ctx, ownerClaimTenant, f.userID)
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if _, err := f.identity.CreateUser(ctx, ownerClaimTenant, iam.CreateUserOptions{
		Email: "owner@example.com", Username: "owner", Roles: pending.Roles, Lifecycle: iam.LifecycleActive,
	}); err != nil {
		t.Fatalf("CreateUser(owner): %v", err)
	}
	manager := &recordingWebAuthnManager{}
	svc, ok := NewInviteActivationService(&inviteTestSource{invites: f.invites, identity: f.identity, manager: manager}).(*inviteActivationService)
	if !ok {
		t.Fatal("NewInviteActivationService did not return *inviteActivationService")
	}

	activator := &pivActivatingStore{identity: f.identity, invites: f.invites}
	if _, err := svc.activatePIV(ctx, activator, ownerClaimTenant, f.token, []byte("pem")); !errors.Is(err, iam.ErrTenantHasActiveOwner) {
		t.Errorf("PIV: err = %v, want ErrTenantHasActiveOwner", err)
	}
	if _, err := svc.ActivateFIDO2Finish(ctx, ownerClaimTenant, f.token, map[string]interface{}{"id": "x"}); !errors.Is(err, iam.ErrTenantHasActiveOwner) {
		t.Errorf("WebAuthn: err = %v, want ErrTenantHasActiveOwner", err)
	}
	if activator.calls != 0 || manager.finishEmail != "" {
		t.Errorf("a refused activation reached the credential step (PIV %d, WebAuthn %q)", activator.calls, manager.finishEmail)
	}
	if got := f.lifecycle(t); got != iam.LifecyclePending {
		t.Errorf("user lifecycle = %v after the refusals, want pending", got)
	}
}
