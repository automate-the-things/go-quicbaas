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
	"strconv"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/id"
)

// =============================================================================
// Onboard holds the bind lease (go-quicbaas#3146)
// =============================================================================
//
// Onboard reads the stored binding, provisions the forge, and writes the
// binding back when onboarding recorded a new delivery. That write replaces
// whatever is stored, so an Unbind or a rebind landing between the read and
// the write was undone: the unbound project came back, or the newer binding
// was lost. These tests run the Unbind or the rebind right after Onboard's
// read of the binding.

// hookAfterBindingReadKV runs hook once, right after the first read of a
// binding record: inside Onboard, after it read the binding and before it
// onboarded it.
type hookAfterBindingReadKV struct {
	qrdbsdk.AtomicKVStore
	hook func()
}

func (k *hookAfterBindingReadKV) Get(ctx context.Context, key string) ([]byte, error) {
	raw, err := k.AtomicKVStore.Get(ctx, key)
	if strings.HasPrefix(key, "sdlc_binding/") && k.hook != nil {
		hook := k.hook
		k.hook = nil
		hook()
	}
	return raw, err
}

// hookAfterBindingRead wraps the rig's tenant store so hook runs once, right
// after the next read of a binding.
func hookAfterBindingRead(t *testing.T, rig *sdlcServiceRig, hook func()) {
	t.Helper()
	rig.resolver.mu.Lock()
	defer rig.resolver.mu.Unlock()
	held, ok := rig.resolver.stores[sdlcTestTenant].(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the rig's tenant store takes no guarded writes")
	}
	rig.resolver.stores[sdlcTestTenant] = &hookAfterBindingReadKV{AtomicKVStore: held, hook: hook}
}

// bindLeaseHeld reports whether a bind lease record is stored for the
// fixture project, live or stale.
func bindLeaseHeld(t *testing.T, rig *sdlcServiceRig) bool {
	t.Helper()
	rig.resolver.mu.Lock()
	kv := rig.resolver.stores[sdlcTestTenant]
	rig.resolver.mu.Unlock()
	key := "sdlc_bind_lease/" + strconv.FormatUint(id.HashString(sdlcTestProject), 10)
	raw, err := kv.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("read the bind lease: %v", err)
	}
	return raw != nil
}

// boundForOnboard binds the fixture project and then clears the delivery the
// bind recorded, so the next Onboard records it again and writes the binding
// back: the write the race is about. It returns the stored binding.
func boundForOnboard(t *testing.T, rig *sdlcServiceRig) *sdlc.ProjectBinding {
	t.Helper()
	ctx := context.Background()
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{}); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	stored, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ProvisionedWebhookURL == "" {
		t.Fatal("the bind recorded no delivery; the race needs Onboard to write one")
	}
	stored.ProvisionedWebhookURL = ""
	if _, err := rig.store.PutBinding(ctx, sdlcTestTenant, stored); err != nil {
		t.Fatal(err)
	}
	return stored
}

// TestSDLCService_OnboardInterleavedWithUnbind: an Unbind arrives right after
// Onboard read the binding. While Onboard's lease is renewed the Unbind is
// refused and Onboard records its delivery; once the lease has gone stale the
// Unbind takes it and removes the binding, and Onboard stops without writing
// the binding back, so the unbound project stays unbound.
func TestSDLCService_OnboardInterleavedWithUnbind(t *testing.T) {
	tests := []struct {
		name string
		// renew: the lease is renewed past its original TTL before the
		// Unbind; otherwise it is left to go stale.
		renew bool
	}{
		{name: "renewed lease refuses the unbind", renew: true},
		{name: "stale lease: the unbind stands", renew: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rig := newSDLCServiceRig(t)
			ctx := context.Background()
			boundForOnboard(t, rig)
			ticks := make(chan time.Time)
			rig.svc.bindLeaseTicks = ticks
			renewed := make(chan error)
			rig.svc.bindLeaseRenewed = renewed
			unbindErr := errors.New("the unbind never ran")
			hookAfterBindingRead(t, rig, func() {
				if !bindLeaseHeld(t, rig) {
					t.Error("Onboard read the binding without holding the bind lease")
				} else if tt.renew {
					ageSDLCRecord(t, rig, "sdlc_bind_lease", sdlcTestProject, sdlc.BindLeaseTTL-10*time.Second)
					renewOnce(t, ticks, renewed)
					// Without the renewal the lease would now be BindLeaseTTL+30s old.
					ageSDLCRecord(t, rig, "sdlc_bind_lease", sdlcTestProject, 40*time.Second)
				} else {
					ageSDLCRecord(t, rig, "sdlc_bind_lease", sdlcTestProject, sdlc.BindLeaseTTL+time.Second)
				}
				unbindErr = rig.svc.Unbind(ctx, sdlcTestTenant, sdlcTestProject)
			})

			_, err := rig.svc.Onboard(ctx, sdlcTestTenant, sdlcTestProject)
			got, getErr := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
			if tt.renew {
				var inProgress *sdlc.BindInProgressError
				if !errors.As(unbindErr, &inProgress) {
					t.Fatalf("Unbind under Onboard's renewed lease = %v, want *sdlc.BindInProgressError", unbindErr)
				}
				if err != nil {
					t.Fatalf("Onboard: %v", err)
				}
				if getErr != nil || got.ProvisionedWebhookURL != expectedWebhookURL {
					t.Fatalf("binding after Onboard = %+v, %v; want its delivery %s recorded", got, getErr, expectedWebhookURL)
				}
				return
			}
			if unbindErr != nil {
				t.Fatalf("Unbind past Onboard's stale lease: %v, want nil", unbindErr)
			}
			if !errors.Is(getErr, sdlc.ErrNotFound) {
				t.Fatalf("binding after the unbind = %+v, %v; want the project to stay unbound", got, getErr)
			}
			var conflict *sdlc.VersionConflictError
			if !errors.As(err, &conflict) || !errors.Is(err, sdlc.ErrVersionConflict) {
				t.Fatalf("Onboard after losing its lease = %v, want *sdlc.VersionConflictError", err)
			}
			if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
				t.Fatalf("route after the unbind: %v, want not found", err)
			}
		})
	}
}

// TestSDLCService_OnboardInterleavedWithRebind: a rebind arrives right after
// Onboard read binding A. While Onboard's lease is held the rebind is refused
// and A stands; once the lease has gone stale the rebind writes B, and
// Onboard stops without writing A over it, so the newer binding survives.
func TestSDLCService_OnboardInterleavedWithRebind(t *testing.T) {
	tests := []struct {
		name  string
		stale bool
	}{
		{name: "held lease refuses the rebind", stale: false},
		{name: "stale lease: the rebind stands", stale: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rig := newSDLCServiceRig(t)
			ctx := context.Background()
			a := boundForOnboard(t, rig)
			rig.svc.bindLeaseTicks = make(chan time.Time)
			rebind := rig.binding()
			rebind.MaxReviewRounds = a.MaxReviewRounds + 3
			rebindErr := errors.New("the rebind never ran")
			hookAfterBindingRead(t, rig, func() {
				if !bindLeaseHeld(t, rig) {
					t.Error("Onboard read the binding without holding the bind lease")
				} else if tt.stale {
					ageSDLCRecord(t, rig, "sdlc_bind_lease", sdlcTestProject, sdlc.BindLeaseTTL+time.Second)
				}
				_, rebindErr = rig.svc.Bind(ctx, sdlcTestTenant, rebind, BindOptions{})
			})

			_, err := rig.svc.Onboard(ctx, sdlcTestTenant, sdlcTestProject)
			got, getErr := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
			if getErr != nil {
				t.Fatalf("binding after Onboard: %v", getErr)
			}
			if !tt.stale {
				var inProgress *sdlc.BindInProgressError
				if !errors.As(rebindErr, &inProgress) {
					t.Fatalf("rebind under Onboard's lease = %v, want *sdlc.BindInProgressError", rebindErr)
				}
				if err != nil {
					t.Fatalf("Onboard: %v", err)
				}
				if got.MaxReviewRounds != a.MaxReviewRounds || got.ProvisionedWebhookURL != expectedWebhookURL {
					t.Fatalf("binding after Onboard = %+v; want A with its delivery recorded", got)
				}
				return
			}
			if rebindErr != nil {
				t.Fatalf("rebind past Onboard's stale lease: %v, want nil", rebindErr)
			}
			if got.MaxReviewRounds != rebind.MaxReviewRounds {
				t.Fatalf("binding after Onboard has MaxReviewRounds %d, want the rebind's %d: Onboard wrote A over it",
					got.MaxReviewRounds, rebind.MaxReviewRounds)
			}
			var conflict *sdlc.VersionConflictError
			if !errors.As(err, &conflict) || !errors.Is(err, sdlc.ErrVersionConflict) {
				t.Fatalf("Onboard after losing its lease = %v, want *sdlc.VersionConflictError", err)
			}
		})
	}
}
