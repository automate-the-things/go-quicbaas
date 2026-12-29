package sandbox

import (
	"errors"
	"testing"
)

// TestResolver_TenantOverride_Tightens mirrors the orchestration-level
// override test at the daemon's resolver (moved from pkg/fleet).
func TestResolver_TenantOverride_Tightens(t *testing.T) {
	t.Parallel()
	r := NewResolver(SandboxPolicyOptIn, false)

	// Baseline: opt-in + DEFAULT → NONE.
	mode, err := r.Resolve(SandboxModeDefault)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if mode != SandboxModeNone {
		t.Errorf("opt-in default: got %v, want NONE", mode)
	}

	// Tenant override to REQUIRED without runtime → violation.
	tightened := SandboxPolicyRequired
	_, err = r.WithTenantOverride(&tightened).Resolve(SandboxModeDefault)
	var v *SandboxModeViolationError
	if !errors.As(err, &v) {
		t.Fatalf("expected violation, got %v", err)
	}

	// Same tenant override with runtime present → REQUIRED.
	withRT := NewResolver(SandboxPolicyOptIn, true).WithTenantOverride(&tightened)
	mode, err = withRT.Resolve(SandboxModeDefault)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if mode != SandboxModeRequired {
		t.Errorf("got %v, want REQUIRED", mode)
	}
	if withRT.Policy() != SandboxPolicyOptIn || !withRT.HasContainerRuntime() {
		t.Error("override changed the daemon policy or runtime flag")
	}
}
