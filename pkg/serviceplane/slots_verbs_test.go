package serviceplane

import (
	"context"
	"errors"
	"testing"
)

// fillRelease is a service release of the valid manifest for a slot.
func fillRelease(version string) *Release {
	return &Release{Kind: ReleaseService, Version: version, Manifest: *validManifest()}
}

func TestRedeploy_WithoutARollerIsAConfigError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	_, err := f.plane.Redeploy(context.Background(), "acme", &SignedRelease{})
	wantErr(t, err, ErrConfig)
}

func TestRedeploy_ANilReleaseIsASignatureError(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		t.Fatal("a nil release must not reach the roller")
		return "", nil
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(context.Background(), "acme", nil)
	wantErr(t, err, ErrSignature)
}

func TestRedeploy_APlainRollerErrorIsARolloutError(t *testing.T) {
	cause := errors.New("controller unavailable")
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		return "web", cause
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(context.Background(), "acme", &SignedRelease{})
	wantErr(t, err, ErrRollout)
	wantErr(t, err, cause)
}

func TestRedeploy_ARollerServiceErrorIsReturnedAsIs(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		return "web", &ServiceError{Op: "rollout", Tenant: "acme", Name: "web", Sentinel: ErrFenced, Cause: errors.New("fenced")}
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(context.Background(), "acme", &SignedRelease{})
	wantErr(t, err, ErrFenced)
	if errors.Is(err, ErrRollout) {
		t.Fatalf("a service error from the roller was wrapped: %v", err)
	}
}

func TestRedeploy_RollsThroughTheRollerAndAnswersTheService(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) { return "web", nil })
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	f.deploy(t, "web")
	svc, err := f.plane.Redeploy(context.Background(), "acme", &SignedRelease{})
	if err != nil {
		t.Fatal(err)
	}
	if svc.Name != "web" {
		t.Fatalf("redeploy answered %q, want web", svc.Name)
	}
}

func TestFillSlot_RefusesANilReleaseOrAnEmptySlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	wantErr(t, f.plane.FillSlot(ctx, 1, "a", nil), ErrInvalidManifest)
	wantErr(t, f.plane.FillSlot(ctx, 1, "", fillRelease("a")), ErrInvalidManifest)
}

func TestFillSlot_RefusesTheActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.FillSlot(ctx, 1, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.plane.FillSlot(ctx, 1, "a", fillRelease("a2")), ErrTransition)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.Slot != "a" || svc.Slots["a"].Version != "a" {
		t.Fatalf("slot %q version %q after the refused fill, want a and a", svc.Slot, svc.Slots["a"].Version)
	}
}

func TestFillSlot_AStaleEpochIsFenced(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.FillSlot(ctx, 2, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.plane.FillSlot(ctx, 1, "b", fillRelease("b")), ErrFenced)
}

func TestDrainSlot_RefusesTheActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.FillSlot(ctx, 1, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.plane.DrainSlot(ctx, 1, "acme", "web", "a"), ErrTransition)
}

func TestDrainSlot_AnEmptySlotSettlesWithNoChange(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.DrainSlot(ctx, 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != StateRunning {
		t.Fatalf("state %s after draining an empty slot, want running", svc.State)
	}
	if _, ok := svc.Slots["b"]; ok {
		t.Fatal("draining an empty slot filled it")
	}
}

func TestDrainSlot_DrainsAFilledSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.FillSlot(ctx, 1, "b", fillRelease("b")); err != nil {
		t.Fatal(err)
	}
	if err := f.plane.DrainSlot(ctx, 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.Slots["b"]; ok {
		t.Fatal("the drained slot is still held")
	}
}

func TestDrainSlot_AHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := context.Background()
	if err := f.plane.FillSlot(ctx, 1, "b", fillRelease("b")); err != nil {
		t.Fatal(err)
	}
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.DrainSlot(ctx, 1, "acme", "web", "b"), ErrLaunch)
}

func TestStop_AHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	_, err := f.plane.Stop(context.Background(), "acme", "web")
	wantErr(t, err, ErrLaunch)
}

func TestUndeploy_AHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.Undeploy(context.Background(), "acme", "web"), ErrLaunch)
	if _, err := f.plane.Get(context.Background(), "acme", "web"); err != nil {
		t.Fatalf("a failed undeploy removed the record: %v", err)
	}
}
