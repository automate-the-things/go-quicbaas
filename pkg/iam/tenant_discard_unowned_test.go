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
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// probedEngine is a tombstoneEngine that runs onProbe at the next probe.
type probedEngine struct {
	*tombstoneEngine

	onProbe func()
}

func (e *probedEngine) EngineTenant(ctx context.Context, id string) (string, bool, error) {
	if run := e.onProbe; run != nil {
		e.onProbe = nil
		run()
	}
	return e.tombstoneEngine.EngineTenant(ctx, id)
}

// unownedRegistration stores a registration's unfinished creation that owns no
// engine tenant, and returns its manager and engine.
func unownedRegistration(t *testing.T, s selfRegistrationClaimTestStorage) (*DefaultTenantManager, *probedEngine) {
	t.Helper()
	err := s.CreateTenant(context.Background(), &Tenant{
		ID:               selfRegClaimTenant,
		Name:             selfRegClaimTenant,
		SelfRegistration: &TenantSelfRegistration{ID: "reg", Expires: time.Now().Add(-time.Minute)},
		Provisioning:     &TenantProvisioning{Attempt: "attempt", Engine: "token"},
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := &probedEngine{tombstoneEngine: newTombstoneEngine()}
	mgr := NewDefaultTenantManager(s)
	mgr.SetQRDBTenantProvisioner(engine)
	mgr.seedRetryWait = func(context.Context, time.Duration) error { return nil }
	return mgr, engine
}

// The discard of a creation that owns no engine tenant removes its record. The
// engine tenant that someone else made under the ID stays.
func TestDiscardSelfRegistration_UnownedRecordLeavesForeignEngineTenant(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		mgr, engine := unownedRegistration(t, s)
		engine.foreign(selfRegClaimTenant)
		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())

		if err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("discard error = %v", err)
		}
		if _, err := s.GetTenant(ctx, selfRegClaimTenant); !dberrors.IsNotFound(err) {
			t.Fatalf("GetTenant error = %v, want the record gone", err)
		}
		if !engine.live[selfRegClaimTenant] || engine.deletes != 0 || engine.names[selfRegClaimTenant] != "someone else's" {
			t.Fatalf("engine live %v, deletes %d, name %q, want the foreign tenant untouched",
				engine.live[selfRegClaimTenant], engine.deletes, engine.names[selfRegClaimTenant])
		}
	})
}

// The record of a retired ID goes too, although the user store answers not
// found for that ID.
func TestDiscardSelfRegistration_UnownedRecordOfRetiredID(t *testing.T) {
	forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
		ctx := context.Background()
		mgr, engine := unownedRegistration(t, s)
		engine.retired[selfRegClaimTenant] = true
		mgr.SetUserStorage(goneUserStorage{})
		fence := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", time.Now())

		if err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, fence); err != nil {
			t.Fatalf("discard error = %v", err)
		}
		if _, err := s.GetTenant(ctx, selfRegClaimTenant); !dberrors.IsNotFound(err) {
			t.Fatalf("GetTenant error = %v, want the record gone", err)
		}
	})
}

// A discard whose claim another cleanup took over removes nothing, whether it
// was taken over before the discard or while the discard ran.
func TestDiscardSelfRegistration_SupersededClaimKeepsUnownedRecord(t *testing.T) {
	for _, during := range []bool{false, true} {
		name := "before the discard"
		if during {
			name = "during the discard"
		}
		t.Run(name, func(t *testing.T) {
			forEachClaimStore(t, func(t *testing.T, s selfRegistrationClaimTestStorage) {
				ctx := context.Background()
				mgr, engine := unownedRegistration(t, s)
				engine.foreign(selfRegClaimTenant)
				start := time.Now()
				stale := claimAt(t, mgr, SelfRegistrationDiscarding, "discard-a", start)
				takenOver := false
				takeOver := func() {
					takenOver = true
					claimAt(t, mgr, SelfRegistrationDiscarding, "discard-b", start.Add(2*time.Minute))
				}
				if during {
					engine.onProbe = takeOver
				} else {
					takeOver()
				}

				err := mgr.DiscardSelfRegistration(ctx, selfRegClaimTenant, stale)

				requireClaimReason(t, err, SelfRegistrationClaimLost)
				if !takenOver {
					t.Fatal("the claim was not taken over")
				}
				stored, err := s.GetTenant(ctx, selfRegClaimTenant)
				if err != nil {
					t.Fatalf("the record is gone: %v", err)
				}
				if stored.SelfRegistration.Holder != "discard-b" || stored.Provisioning == nil {
					t.Fatalf("record = %+v, want discard-b's unfinished record", stored)
				}
				if !engine.live[selfRegClaimTenant] || engine.deletes != 0 {
					t.Fatal("the engine tenant was touched")
				}
			})
		})
	}
}
