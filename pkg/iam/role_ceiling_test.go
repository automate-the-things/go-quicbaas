package iam

import (
	"errors"
	"strings"
	"testing"
)

type ceilingDecision struct{ resource, action string }

// ceilingDecider grants exactly the "resource:action" strings in held and
// records every decision it is asked.
type ceilingDecider struct {
	held      map[string]bool
	decisions []ceilingDecision
	denyErr   error
}

func (d *ceilingDecider) decide(resource, action string) error {
	d.decisions = append(d.decisions, ceilingDecision{resource, action})
	if d.held[resource+":"+action] {
		return nil
	}
	if d.denyErr != nil {
		return d.denyErr
	}
	return errors.New("denied")
}

type ceilingSentinelError struct{}

func (ceilingSentinelError) Error() string { return "sentinel" }

func TestRoleCeiling_AllHeld(t *testing.T) {
	d := &ceilingDecider{held: map[string]bool{"kv:get": true, "kv:*": true}}
	err := CheckRoleCeiling([]string{"kv:get", " kv:* ", "kv:get", ""}, d.decide)
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	want := []ceilingDecision{{"kv", "get"}, {"kv", "*"}}
	if len(d.decisions) != len(want) {
		t.Fatalf("decisions = %v, want %v", d.decisions, want)
	}
	for i := range want {
		if d.decisions[i] != want[i] {
			t.Fatalf("decision %d = %v, want %v", i, d.decisions[i], want[i])
		}
	}
}

func TestRoleCeiling_OneNotHeldIsGenericRefusal(t *testing.T) {
	d := &ceilingDecider{held: map[string]bool{"kv:get": true}}
	err := CheckRoleCeiling([]string{"kv:get", "users:delete"}, d.decide)
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError, got %T %v", err, err)
	}
	if strings.Contains(err.Error(), "users:delete") || strings.Contains(err.Error(), "users") {
		t.Fatalf("refusal names the permission: %q", err.Error())
	}
}

func TestRoleCeiling_EmptyAsksNothing(t *testing.T) {
	for _, perms := range [][]string{nil, {}, {"", "  "}} {
		d := &ceilingDecider{}
		if err := CheckRoleCeiling(perms, d.decide); err != nil {
			t.Fatalf("perms %q: expected nil, got %v", perms, err)
		}
		if len(d.decisions) != 0 {
			t.Fatalf("perms %q: decider asked %v", perms, d.decisions)
		}
	}
	if err := CheckRoleCeiling(nil, nil); err != nil {
		t.Fatalf("nil decider, no permissions: expected nil, got %v", err)
	}
}

func TestRoleCeiling_NilDeciderFailsClosed(t *testing.T) {
	err := CheckRoleCeiling([]string{"kv:get"}, nil)
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError, got %T %v", err, err)
	}
}

func TestRoleCeiling_DeciderErrorKeptInChain(t *testing.T) {
	d := &ceilingDecider{denyErr: ceilingSentinelError{}}
	err := CheckRoleCeiling([]string{"kv:get"}, d.decide)
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError, got %T %v", err, err)
	}
	var s ceilingSentinelError
	if !errors.As(err, &s) {
		t.Fatalf("decider error lost from chain: %v", err)
	}
}
