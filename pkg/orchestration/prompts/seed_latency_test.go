package prompts

import (
	"context"
	"fmt"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// slowResolver stands in for a store whose every round trip is slow: each
// Resolve waits a fixed delay before handing back the tenant's store.
type slowResolver struct {
	inner *memoryResolver
	delay time.Duration
}

func (r *slowResolver) Resolve(ctx context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	time.Sleep(r.delay)
	return r.inner.Resolve(ctx, tenantID)
}

// TestSeeder_SeedTenantTimeDoesNotGrowWithPromptCount seeds a tenant with
// many prompts over a slow store and requires the seed to finish well
// within the time one store round trip chain per prompt would take.
func TestSeeder_SeedTenantTimeDoesNotGrowWithPromptCount(t *testing.T) {
	const promptCount = 64
	spec := SetSpec{
		Kind:        SetKind("latency_test"),
		Description: "a set with many prompts",
	}
	for i := 0; i < promptCount; i++ {
		spec.Prompts = append(spec.Prompts, PromptSpec{
			Name:        fmt.Sprintf("p%02d", i),
			Description: "a generated prompt",
			Default:     fmt.Sprintf("Body of prompt %d.", i),
		})
	}
	registry := NewRegistry()
	if _, err := registry.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	store, err := NewStore(&slowResolver{inner: newMemoryResolver(), delay: 25 * time.Millisecond}, WithRegistry(registry))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	seeder := newTestSeeder(t, store)

	start := time.Now()
	report, err := seeder.seedTenant(context.Background(), "tenant-a")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("seedTenant: %v", err)
	}
	if got := len(report.Created); got != promptCount {
		t.Fatalf("created %d prompts, expected %d", got, promptCount)
	}
	for i, ref := range report.Created {
		if want := fmt.Sprintf("p%02d", i); string(ref.Name) != want {
			t.Fatalf("created[%d] = %q, expected %q (refs order)", i, ref.Name, want)
		}
	}
	if limit := 1500 * time.Millisecond; elapsed >= limit {
		t.Fatalf("seeding %d prompts took %v (elapsed), expected under %v", promptCount, elapsed, limit)
	}
}
