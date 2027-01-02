package serviceplane

import (
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// TestSwitchSlot_SwitchBackRestoresTheRoute leaves the name registered at a
// failed switch's target while the record still names the active slot, as
// a switch whose role grant failed after the name grant does. The switch
// back must restore the route before it reports success, and fail, so the
// rollout leaves the target undrained, when the route cannot be restored.
func TestSwitchSlot_SwitchBackRestoresTheRoute(t *testing.T) {
	c := callertest.APIContext()
	g := &leaseGrant{revoked: map[string]bool{}}
	f := newFixture(t, withLeaseGrant(g))
	f.deploy(t, "web")
	fill := func(slot, role, digest string) {
		t.Helper()
		m := *validManifest()
		m.Role = role
		m.Containers[0].Image.Digest = "sha256:" + strings.Repeat(digest, 32)
		if err := f.plane.FillSlot(c, 1, slot, &Release{Kind: ReleaseService, Version: slot, Manifest: m}); err != nil {
			t.Fatalf("fill slot %s: %v", slot, err)
		}
	}
	get := func() *Service {
		t.Helper()
		svc, err := f.plane.Get(c, "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	fill("a", "operator", "ab")
	if err := f.plane.SwitchSlot(c, 1, "acme", "web", "a"); err != nil {
		t.Fatalf("switch to a: %v", err)
	}
	onA := get().Grants[GrantName]

	// The switch to b registers b's name and then fails on the role.
	fill("b", "user", "cd")
	f.grants[GrantRBAC].failRole = "user"
	wantErr(t, f.plane.SwitchSlot(c, 1, "acme", "web", "b"), ErrGrant)
	failed := get()
	if failed.Slot != "a" {
		t.Fatalf("slot = %q after the failed switch, want a", failed.Slot)
	}
	toB := failed.Grants[GrantName]
	if toB == onA {
		t.Fatal("the failed switch did not move the name: the test needs it moved")
	}

	// The route cannot be restored: the switch back fails.
	g.setFail(errors.New("registry unavailable"))
	wantErr(t, f.plane.SwitchSlot(c, 1, "acme", "web", "a"), ErrGrant)
	if got := get(); got.Grants[GrantName] != toB || got.State != StateRunning {
		t.Fatalf("after a failed restore: name %q state %s, want %q running", got.Grants[GrantName], got.State, toB)
	}

	// The registry is back: the switch back restores the route to a.
	g.setFail(nil)
	if err := f.plane.SwitchSlot(c, 1, "acme", "web", "a"); err != nil {
		t.Fatalf("switch back to a: %v", err)
	}
	restored := get()
	if restored.Slot != "a" || restored.State != StateRunning {
		t.Fatalf("slot %q state %s, want a running", restored.Slot, restored.State)
	}
	if n := restored.Grants[GrantName]; n == toB || n == "" {
		t.Fatalf("name %q still routes to the failed switch's target", n)
	}

	// A switch back whose route is already right keeps the reference.
	g.setFail(nil)
	before := restored.Grants[GrantName]
	if err := f.plane.SwitchSlot(c, 1, "acme", "web", "a"); err != nil {
		t.Fatalf("idempotent switch back: %v", err)
	}
	if got := get().Grants[GrantName]; got == "" {
		t.Fatalf("name lost after a second switch back (was %q)", before)
	}
}
