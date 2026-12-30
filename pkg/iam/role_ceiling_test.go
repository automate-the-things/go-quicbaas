package iam

import (
	"context"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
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

// ceilingAuthorizer is a go-qrdb authorizer that grants the permissions in
// held and records each permission and tenant it is asked.
type ceilingAuthorizer struct {
	held    map[string]bool
	asked   []string
	tenants []string
}

func (a *ceilingAuthorizer) Authorize(ctx context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	tenant, _ := qrdbsdk.TenantFromContext(ctx)
	a.tenants = append(a.tenants, tenant)
	if a.held[perm] {
		return nil
	}
	return errors.New("denied")
}

var ceilingCaller = &qrdbsdk.Identity{Subject: "alice", TenantID: "home"}

func TestRoleCeiling_AuthorizeEmptyAsksNothing(t *testing.T) {
	for _, perms := range [][]string{nil, {}, {"", "  "}} {
		if err := AuthorizeRoleCeiling(context.Background(), nil, nil, "t1", perms); err != nil {
			t.Fatalf("perms %q: expected nil, got %v", perms, err)
		}
	}
}

func TestRoleCeiling_AuthorizeNoAuthorizerUnavailable(t *testing.T) {
	err := AuthorizeRoleCeiling(context.Background(), nil, ceilingCaller, "t1", []string{"kv:get"})
	var ue *RoleCeilingUnavailableError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *RoleCeilingUnavailableError, got %T %v", err, err)
	}
	if strings.Contains(err.Error(), "kv") {
		t.Fatalf("refusal names the permission: %q", err.Error())
	}
}

func TestRoleCeiling_AuthorizeNoIdentityUnauthenticated(t *testing.T) {
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	err := AuthorizeRoleCeiling(context.Background(), a, nil, "t1", []string{"kv:get"})
	var ue *RoleCeilingUnauthenticatedError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *RoleCeilingUnauthenticatedError, got %T %v", err, err)
	}
	if len(a.asked) != 0 {
		t.Fatalf("authorizer asked %v without an identity", a.asked)
	}
}

func TestRoleCeiling_AuthorizeAsksInTargetTenant(t *testing.T) {
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true, "kv:put": true}}
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "home")
	if err := AuthorizeRoleCeiling(ctx, a, ceilingCaller, "target", []string{"kv:get", "kv:put"}); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	if len(a.tenants) != 2 {
		t.Fatalf("asked %v, want two decisions", a.asked)
	}
	for _, tenant := range a.tenants {
		if tenant != "target" {
			t.Fatalf("decided in tenant %q, want target", tenant)
		}
	}
}

func TestRoleCeiling_AuthorizeRefusal(t *testing.T) {
	a := &ceilingAuthorizer{held: map[string]bool{"kv:get": true}}
	err := AuthorizeRoleCeiling(context.Background(), a, ceilingCaller, "t1", []string{"kv:get", "users:delete"})
	var ce *RoleCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *RoleCeilingError, got %T %v", err, err)
	}
	if strings.Contains(err.Error(), "users") {
		t.Fatalf("refusal names the permission: %q", err.Error())
	}
}

func TestRoleCeiling_RolePermissionsGathers(t *testing.T) {
	roles := map[string]*Role{
		"reader": {TenantID: "t1", Permissions: []string{"kv:get"}},
		"writer": {TenantID: "T1", Permissions: []string{"kv:put", "kv:delete"}},
	}
	var tenants []string
	lookup := func(_ context.Context, tenantID, roleID string) (*Role, error) {
		tenants = append(tenants, tenantID)
		return roles[roleID], nil
	}
	got, err := RolePermissions(context.Background(), lookup, "t1", []string{"reader", "writer"})
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	want := []string{"kv:get", "kv:put", "kv:delete"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("permissions = %v, want %v", got, want)
	}
	for _, tenant := range tenants {
		if tenant != "t1" {
			t.Fatalf("looked up in tenant %q, want t1", tenant)
		}
	}
}

func TestRoleCeiling_RolePermissionsLookupErrorFirst(t *testing.T) {
	missing := errors.New("role not found")
	calls := 0
	lookup := func(_ context.Context, _, roleID string) (*Role, error) {
		calls++
		if roleID == "missing" {
			return nil, missing
		}
		return &Role{TenantID: "t1", Permissions: []string{"kv:get"}}, nil
	}
	got, err := RolePermissions(context.Background(), lookup, "t1", []string{"reader", "missing", "writer"})
	if !errors.Is(err, missing) || err != missing {
		t.Fatalf("expected the lookup error unchanged, got %v", err)
	}
	if got != nil {
		t.Fatalf("permissions = %v, want nil", got)
	}
	if calls != 2 {
		t.Fatalf("lookups = %d, want 2 (stop at the first error)", calls)
	}
}
