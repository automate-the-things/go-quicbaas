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
	"errors"
	"testing"
	"time"
)

// seedBoundSelfRegTenant stores a tenant whose unfinished registration is
// named registrationID.
func seedBoundSelfRegTenant(t *testing.T, s TenantStorage, registrationID string) {
	t.Helper()
	tenant := &Tenant{ID: selfRegClaimTenant, Name: selfRegClaimTenant, SelfRegistration: &TenantSelfRegistration{
		Expires: time.Now().Add(time.Hour),
		ID:      registrationID,
	}}
	if err := s.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
}

// A claim bound to one registration is refused by a record carrying another:
// a delayed cleanup never claims a later registration that reused the tenant
// ID.
func TestClaimSelfRegistration_RefusesAnotherRegistration(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		seedBoundSelfRegTenant(t, s, "reg-new")
		ctx := context.Background()

		_, err := s.ClaimSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationClaim{
			State: SelfRegistrationDiscarding, Holder: "A", Lease: time.Minute, RegistrationID: "reg-old",
		})
		requireClaimReason(t, err, SelfRegistrationClaimFinished)

		got, err := s.ClaimSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationClaim{
			State: SelfRegistrationDiscarding, Holder: "A", Lease: time.Minute, RegistrationID: "reg-new",
		})
		if err != nil {
			t.Fatalf("claim on the record's own registration: %v", err)
		}
		if fence := SelfRegistrationFenceOf(got); fence.RegistrationID != "reg-new" {
			t.Fatalf("fence registration = %q, want reg-new", fence.RegistrationID)
		}
	})
}

// A fence taken on one registration is refused once the record carries
// another, even with the same holder and lease.
func TestCheckSelfRegistrationFence_RefusesAnotherRegistration(t *testing.T) {
	lease := time.Now().Add(time.Minute).UTC()
	rec := &Tenant{ID: selfRegClaimTenant, SelfRegistration: &TenantSelfRegistration{
		ID: "reg-new", State: SelfRegistrationDiscarding, Holder: "A", LeaseUntil: lease,
	}}
	err := checkSelfRegistrationFence(rec, SelfRegistrationFence{Holder: "A", LeaseUntil: lease, RegistrationID: "reg-old"},
		[]string{SelfRegistrationDiscarding})
	requireClaimReason(t, err, SelfRegistrationClaimLost)
}

// The registrant is written once, into its own registration's unclaimed
// record, and the fence of a later claim carries it.
func TestRecordSelfRegistrant(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		seedBoundSelfRegTenant(t, s, "reg-1")
		mgr := NewDefaultTenantManager(s)
		ctx := context.Background()

		requireClaimReason(t, mgr.RecordSelfRegistrant(ctx, selfRegClaimTenant, "reg-other", 7), SelfRegistrationClaimFinished)
		if err := mgr.RecordSelfRegistrant(ctx, selfRegClaimTenant, "reg-1", 7); err != nil {
			t.Fatalf("RecordSelfRegistrant: %v", err)
		}
		if err := mgr.RecordSelfRegistrant(ctx, selfRegClaimTenant, "reg-1", 7); err != nil {
			t.Fatalf("recording the same registrant again: %v", err)
		}
		requireClaimReason(t, mgr.RecordSelfRegistrant(ctx, selfRegClaimTenant, "reg-1", 8), SelfRegistrationClaimLost)

		got, err := mgr.ClaimSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationClaim{
			State: SelfRegistrationDiscarding, Holder: "A", Lease: time.Minute, RegistrationID: "reg-1",
		})
		if err != nil {
			t.Fatalf("ClaimSelfRegistration: %v", err)
		}
		if fence := SelfRegistrationFenceOf(got); fence.RegistrantID != 7 {
			t.Fatalf("fence registrant = %d, want 7", fence.RegistrantID)
		}
		// A claimed record takes no registrant.
		requireClaimReason(t, mgr.RecordSelfRegistrant(ctx, selfRegClaimTenant, "reg-1", 7), SelfRegistrationClaimLost)
	})
}

// A discard removes no tenant that holds a user or an application the
// registration did not create; the tenant and its records are kept.
func TestDiscardSelfRegistration_KeepsATenantHoldingOtherRecords(t *testing.T) {
	tests := []struct {
		name string
		seed func(t *testing.T, s *MemoryStorage)
		what string
	}{
		{
			name: "an application",
			seed: func(t *testing.T, s *MemoryStorage) {
				if err := s.CreateApp(context.Background(), &Application{ClientID: "app-1", TenantID: selfRegClaimTenant, Name: "app"}); err != nil {
					t.Fatalf("CreateApp: %v", err)
				}
			},
			what: "applications",
		},
		{
			name: "a user",
			seed: func(t *testing.T, s *MemoryStorage) {
				if err := s.CreateUser(context.Background(), &User{ID: 42, TenantID: selfRegClaimTenant, Email: "bob@example.test"}); err != nil {
					t.Fatalf("CreateUser: %v", err)
				}
			},
			what: "users",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewMemoryStorage()
			seedBoundSelfRegTenant(t, s, "reg-1")
			tt.seed(t, s)
			mgr := NewDefaultTenantManager(s)
			ctx := context.Background()
			got, err := mgr.ClaimSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationClaim{
				State: SelfRegistrationDiscarding, Holder: "A", Lease: time.Minute, RegistrationID: "reg-1",
			})
			if err != nil {
				t.Fatalf("ClaimSelfRegistration: %v", err)
			}

			err = mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, SelfRegistrationFenceOf(got))

			var holds *SelfRegistrationTenantHoldsDataError
			if !errors.As(err, &holds) || holds.What != tt.what {
				t.Fatalf("DiscardSelfRegistration = %v, want *SelfRegistrationTenantHoldsDataError for %s", err, tt.what)
			}
			if _, err := s.GetTenant(ctx, selfRegClaimTenant); err != nil {
				t.Fatalf("the tenant must be kept: %v", err)
			}
		})
	}
}
