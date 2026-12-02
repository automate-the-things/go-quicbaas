package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// purgingPromptSeeder is a prompt seeder that also purges: it records every
// tenant whose prompt records it was asked to remove.
type purgingPromptSeeder struct {
	mu     sync.Mutex
	purged []string
	err    error
}

func (s *purgingPromptSeeder) SeedTenant(context.Context, string) error { return nil }

func (s *purgingPromptSeeder) UnseedTenant(context.Context, string) error { return nil }

func (s *purgingPromptSeeder) PurgeTenant(_ context.Context, tenantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purged = append(s.purged, tenantID)
	return s.err
}

// TestDeleteTenant_PurgesTenantPromptsBeforeTeardown pins that deleting a
// tenant removes the tenant's prompt records through the prompt seeder, and
// that a failed purge fails the delete while the tenant record still exists.
func TestDeleteTenant_PurgesTenantPromptsBeforeTeardown(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		mgr := newTestTenantManager()
		seeder := &purgingPromptSeeder{}
		mgr.SetPromptSeeder(seeder)
		ctx := context.Background()
		if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err != nil {
			t.Fatalf("CreateTenant: %v", err)
		}

		if err := mgr.DeleteTenant(ctx, "burnin"); err != nil {
			t.Fatalf("DeleteTenant: %v", err)
		}
		if len(seeder.purged) != 1 || seeder.purged[0] != "burnin" {
			t.Fatalf("PurgeTenant calls = %v, want exactly one for burnin", seeder.purged)
		}
	})

	t.Run("failure", func(t *testing.T) {
		mgr := newTestTenantManager()
		boom := errors.New("prompt store sealed")
		seeder := &purgingPromptSeeder{err: boom}
		mgr.SetPromptSeeder(seeder)
		ctx := context.Background()
		if _, err := mgr.CreateTenant(ctx, CreateTenantOptions{ID: "burnin", Name: "Burn-in"}); err != nil {
			t.Fatalf("CreateTenant: %v", err)
		}

		err := mgr.DeleteTenant(ctx, "burnin")
		if !errors.Is(err, boom) {
			t.Fatalf("DeleteTenant error = %v, want it to wrap the purge cause", err)
		}
		if _, err := mgr.GetTenant(ctx, "burnin"); err != nil {
			t.Fatalf("tenant record gone after a failed prompt purge: %v", err)
		}
	})
}
