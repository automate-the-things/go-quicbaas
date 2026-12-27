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
	"errors"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

func requireHoldsData(t *testing.T, err error, what string) {
	t.Helper()
	var held *SelfRegistrationTenantHoldsDataError
	if !errors.As(err, &held) {
		t.Fatalf("discard error = %v, want SelfRegistrationTenantHoldsDataError", err)
	}
	if held.What != what {
		t.Fatalf("discard refused for %q, want %q", held.What, what)
	}
}

func requireTenantKept(t *testing.T, mgr *DefaultTenantManager) {
	t.Helper()
	if _, err := mgr.GetTenant(context.Background(), selfRegClaimTenant); err != nil {
		t.Fatalf("tenant removed by a refused discard: %v", err)
	}
}

// A policy is never created by a registration, so a tenant holding one is
// not discarded.
func TestSelfRegistrationDiscardRefusesTenantWithPolicy(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)
		pols, ok := s.(interface {
			CreatePolicy(ctx context.Context, tenantID string, policy *Policy) error
		})
		if !ok {
			t.Skip("store keeps no policies")
		}
		policy := &Policy{APIVersion: PolicyYAMLAPIVersion, Kind: "Policy", Metadata: PolicyMetadata{Name: "custom", Tenant: selfRegClaimTenant}}
		if err := pols.CreatePolicy(ctx, selfRegClaimTenant, policy); err != nil {
			t.Fatalf("CreatePolicy: %v", err)
		}

		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
		requireHoldsData(t, mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence), "policies")
		requireTenantKept(t, mgr)
	})
}

// An application index entry whose record cannot be read still holds the
// tenant: ListApps skips it, the residue check does not.
func TestSelfRegistrationDiscardRefusesUnreadableApplication(t *testing.T) {
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	seedSelfRegTenant(t, s, true)
	mgr := NewDefaultTenantManager(s)
	appCtx := appTenantContext(ctx, selfRegClaimTenant)
	if err := s.put(appCtx, KeyPrefixTenant+selfRegClaimTenant+KeyPrefixApp+"ghost", []byte("ghost")); err != nil {
		t.Fatalf("seed index entry: %v", err)
	}
	listed, err := s.ListApps(ctx, selfRegClaimTenant, ListOptions{})
	if err != nil || len(listed) != 0 {
		t.Fatalf("ListApps = %d, %v; the fixture needs an entry it skips", len(listed), err)
	}
	if n, err := s.CountTenantAppIndex(ctx, selfRegClaimTenant); err != nil || n != 1 {
		t.Fatalf("CountTenantAppIndex = %d, %v, want 1", n, err)
	}

	fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
	requireHoldsData(t, mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence), "applications")
	requireTenantKept(t, mgr)
}

// lateUserStorage lists no user until its first listing has been answered,
// then one: a user created after the residue check and before removal.
type lateUserStorage struct {
	UserStorage
	calls int
}

func (l *lateUserStorage) ListUsers(ctx context.Context, tenantID string, opts ListOptions) ([]*User, error) {
	l.calls++
	if l.calls == 1 {
		return nil, nil
	}
	return []*User{{ID: 42, TenantID: tenantID, Email: "late@example.com"}}, nil
}

func (l *lateUserStorage) DeleteUser(ctx context.Context, tenantID string, userID uint64) error {
	panic("the self-registration discard deleted a user it did not create")
}

// A user that appears after the residue check is neither swept nor removed
// with its tenant: the discard is refused before anything is destroyed.
func TestSelfRegistrationDiscardNeverSweepsALateUser(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)
		late := &lateUserStorage{UserStorage: NewMemoryStorage()}
		mgr.userStorage = late

		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
		requireHoldsData(t, mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence), "users")
		requireTenantKept(t, mgr)
		if late.calls < 2 {
			t.Fatalf("users listed %d times, want a check before removal too", late.calls)
		}
	})
}

// Once cleanup claims or commits the discard, no user, role or
// application create reaches the tenant.
func TestSelfRegistrationDiscardFencesTenantWrites(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		seedSelfRegTenant(t, s, true)
		mgr := NewDefaultTenantManager(s)
		resources := []string{QuotaResourceUsers, QuotaResourceRoles, QuotaResourceApps}

		// An unfinished registration that nobody is discarding takes writes:
		// begin creates the registrant through this check.
		for _, res := range resources {
			if err := mgr.CheckQuota(ctx, selfRegClaimTenant, res); err != nil {
				t.Fatalf("CheckQuota(%s) before the discard: %v", res, err)
			}
		}

		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
		requireFenced := func(stage string) {
			t.Helper()
			for _, res := range resources {
				var fenced *TenantDiscardingError
				if err := mgr.CheckQuota(ctx, selfRegClaimTenant, res); !errors.As(err, &fenced) {
					t.Fatalf("CheckQuota(%s) %s = %v, want TenantDiscardingError", res, stage, err)
				}
			}
		}
		requireFenced("while the discard is claimed")
		if err := mgr.CommitSelfRegistrationDiscard(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("commit: %v", err)
		}
		requireFenced("after the discard is committed")
	})
}

// Once cleanup claims the discard, a policy create through the policy
// engine is refused like a user, role or application create, and nothing
// is stored.
func TestSelfRegistrationDiscardFencesPolicyWrites(t *testing.T) {
	ctx := context.Background()
	s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
	seedSelfRegTenant(t, s, true)
	mgr := NewDefaultTenantManager(s)
	engine := NewPolicyEngine(PolicyEngineOptions{Storage: s, Quota: mgr})
	policy := func(name string) *Policy {
		return &Policy{
			APIVersion: PolicyYAMLAPIVersion,
			Kind:       "Policy",
			Metadata:   PolicyMetadata{Name: name, Tenant: selfRegClaimTenant},
			Spec: PolicySpec{
				Subjects: SubjectSelector{Authenticated: true},
				Rules: []Rule{{
					Name: "allow-read", Effect: EffectAllow, Priority: 100,
					Actions: []string{"read"}, Resources: []string{"/test/*"},
				}},
			},
		}
	}
	if err := engine.CreatePolicy(ctx, selfRegClaimTenant, policy("before")); err != nil {
		t.Fatalf("CreatePolicy before the discard: %v", err)
	}
	if err := engine.DeletePolicy(ctx, selfRegClaimTenant, "before"); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}

	claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
	var fenced *TenantDiscardingError
	if err := engine.CreatePolicy(ctx, selfRegClaimTenant, policy("late")); !errors.As(err, &fenced) {
		t.Fatalf("CreatePolicy during the discard = %v, want TenantDiscardingError", err)
	}
	if got, err := s.GetPolicy(ctx, selfRegClaimTenant, "late"); err == nil && got != nil {
		t.Fatalf("a fenced policy create was stored: %+v", got)
	}
}

// residueProvisioner is a tenant database provisioner that may answer the
// data probe; it records whether anything was deprovisioned.
type residueProvisioner struct {
	holds         bool
	probeErr      error
	deprovisioned bool
}

func (p *residueProvisioner) ProvisionTenant(context.Context, string) error { return nil }

func (p *residueProvisioner) DeprovisionTenant(context.Context, string) error {
	p.deprovisioned = true
	return nil
}

type probingResidueProvisioner struct{ *residueProvisioner }

func (p probingResidueProvisioner) TenantHoldsData(context.Context, string) (bool, error) {
	return p.holds, p.probeErr
}

// Rows in the tenant's databases hold the tenant: a registration writes
// none. A provisioner that cannot be probed, or a probe that fails, keeps
// the tenant too.
func TestSelfRegistrationDiscardRefusesTenantWithApplicationData(t *testing.T) {
	cases := []struct {
		name     string
		prov     func(*residueProvisioner) any
		base     residueProvisioner
		wantWhat string
	}{
		{"rows", func(p *residueProvisioner) any { return probingResidueProvisioner{p} }, residueProvisioner{holds: true}, "database rows"},
		{"probe fails", func(p *residueProvisioner) any { return probingResidueProvisioner{p} }, residueProvisioner{probeErr: errors.New("probe down")}, ""},
		{"no probe", func(p *residueProvisioner) any { return p }, residueProvisioner{}, "unverifiable tenant database"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s := NewBackendStorage(qrdbsdk.NewMemoryKVStore())
			seedSelfRegTenant(t, s, true)
			mgr := NewDefaultTenantManager(s)
			p := tc.base
			mgr.provisioner = tc.prov(&p).(interface {
				ProvisionTenant(context.Context, string) error
				DeprovisionTenant(context.Context, string) error
			})

			fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())
			err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence)
			if tc.wantWhat != "" {
				requireHoldsData(t, err, tc.wantWhat)
			} else if err == nil {
				t.Fatal("discard succeeded although the tenant database could not be probed")
			}
			requireTenantKept(t, mgr)
			if p.deprovisioned {
				t.Fatal("the tenant database was deprovisioned by a refused discard")
			}
		})
	}
}
