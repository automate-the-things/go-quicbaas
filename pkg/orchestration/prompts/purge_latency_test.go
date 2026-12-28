package prompts

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

const (
	purgeLatencySet     = SetKind("purge_latency_test")
	purgeLatencyPrompts = 64
	purgeLatencyDelay   = 25 * time.Millisecond
)

// tenantPurger is the purge a tenant delete calls on the seeder.
type tenantPurger interface {
	PurgeTenant(ctx context.Context, tenantID string) error
}

// purgeDelayResolver hands out the inner resolver's stores wrapped so that
// every delete costs a fixed delay, as a replicated delete does.
type purgeDelayResolver struct {
	inner *memoryResolver
}

func (r purgeDelayResolver) Resolve(ctx context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	store, err := r.inner.Resolve(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	atomic, ok := store.(qrdbsdk.AtomicKVStore)
	if !ok {
		return nil, errors.New("memory store is not atomic")
	}
	return purgeDelayKV{AtomicKVStore: atomic}, nil
}

// purgeDelayKV sleeps in Delete only.
type purgeDelayKV struct {
	qrdbsdk.AtomicKVStore
}

func (k purgeDelayKV) Delete(ctx context.Context, key string) error {
	time.Sleep(purgeLatencyDelay)
	return k.AtomicKVStore.Delete(ctx, key)
}

func purgeLatencySpec() SetSpec {
	spec := SetSpec{Kind: purgeLatencySet, Description: "a large set for purge timing"}
	for i := 0; i < purgeLatencyPrompts; i++ {
		name := fmt.Sprintf("p%02d", i)
		spec.Prompts = append(spec.Prompts, PromptSpec{
			Name:        name,
			Description: "prompt " + name,
			Default:     "Body of " + name + ".",
		})
	}
	return spec
}

func purgeLatencyRefs(tenantID string) []Ref {
	refs := make([]Ref, 0, purgeLatencyPrompts)
	for i := 0; i < purgeLatencyPrompts; i++ {
		refs = append(refs, Ref{TenantID: tenantID, Set: purgeLatencySet, Name: fmt.Sprintf("p%02d", i)})
	}
	return refs
}

// TestSeeder_PurgeTenantTimeDoesNotGrowWithPromptCount pins that purging a
// tenant's prompt records deletes them a few at a time, so its time does not
// grow with the number of prompts, and that it never touches the system set.
func TestSeeder_PurgeTenantTimeDoesNotGrowWithPromptCount(t *testing.T) {
	ctx := context.Background()
	registry := NewRegistry()
	if _, err := registry.Register(purgeLatencySpec()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	resolver := newMemoryResolver()
	fast, err := NewStore(resolver, WithRegistry(registry))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	fastSeeder := newTestSeeder(t, fast)
	if _, err := fastSeeder.Reconcile(ctx, systemTenant()); err != nil {
		t.Fatalf("Reconcile system: %v", err)
	}

	slow, err := NewStore(purgeDelayResolver{inner: resolver}, WithRegistry(registry))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	p, ok := any(newTestSeeder(t, slow)).(interface {
		PurgeTenant(context.Context, string) error
	})
	if !ok {
		t.Fatal("Seeder has no PurgeTenant")
	}
	var _ tenantPurger = p

	t.Run("bounded", func(t *testing.T) {
		if err := fastSeeder.SeedTenant(ctx, testTenant); err != nil {
			t.Fatalf("SeedTenant: %v", err)
		}
		for _, ref := range purgeLatencyRefs(testTenant) {
			if _, err := fast.Get(ctx, ref); err != nil {
				t.Fatalf("seeded %s: %v", ref, err)
			}
		}

		start := time.Now()
		err := p.PurgeTenant(ctx, testTenant)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("PurgeTenant: %v", err)
		}
		for _, ref := range purgeLatencyRefs(testTenant) {
			if _, err := fast.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
				t.Fatalf("%s survived the purge: %v", ref, err)
			}
		}
		for _, ref := range purgeLatencyRefs(systemTenant()) {
			if _, err := fast.Get(ctx, ref); err != nil {
				t.Fatalf("system record %s touched by a tenant purge: %v", ref, err)
			}
		}
		if limit := 800 * time.Millisecond; elapsed >= limit {
			t.Fatalf("PurgeTenant of %d prompts at %v per delete took %v, want under %v",
				purgeLatencyPrompts, purgeLatencyDelay, elapsed, limit)
		}
	})

	t.Run("refuses system and blank tenant", func(t *testing.T) {
		for _, tenantID := range []string{systemTenant(), ""} {
			if err := p.PurgeTenant(ctx, tenantID); err == nil {
				t.Fatalf("PurgeTenant(%q) succeeded", tenantID)
			}
		}
		for _, ref := range purgeLatencyRefs(systemTenant()) {
			if _, err := fast.Get(ctx, ref); err != nil {
				t.Fatalf("system record %s deleted: %v", ref, err)
			}
		}
	})
}
