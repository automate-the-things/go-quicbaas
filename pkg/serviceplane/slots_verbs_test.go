package serviceplane

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// fillRelease is a service release of the valid manifest for a slot.
func fillRelease(version string) *Release {
	return &Release{Kind: ReleaseService, Version: version, Manifest: *validManifest()}
}

func TestRedeploy_WithoutARollerIsAConfigError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	_, err := f.plane.Redeploy(callertest.APIContext(), "acme", &SignedRelease{})
	wantErr(t, err, ErrConfig)
}

func TestRedeploy_ANilReleaseIsASignatureError(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		t.Fatal("a nil release must not reach the roller")
		return "", nil
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(callertest.APIContext(), "acme", nil)
	wantErr(t, err, ErrSignature)
}

func TestRedeploy_APlainRollerErrorIsARolloutError(t *testing.T) {
	cause := errors.New("controller unavailable")
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		return "web", cause
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(callertest.APIContext(), "acme", &SignedRelease{})
	wantErr(t, err, ErrRollout)
	wantErr(t, err, cause)
}

func TestRedeploy_ARollerServiceErrorIsReturnedAsIs(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) {
		return "web", &ServiceError{Op: "rollout", Tenant: "acme", Name: "web", Sentinel: ErrFenced, Cause: errors.New("fenced")}
	})
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	_, err := f.plane.Redeploy(callertest.APIContext(), "acme", &SignedRelease{})
	wantErr(t, err, ErrFenced)
	if errors.Is(err, ErrRollout) {
		t.Fatalf("a service error from the roller was wrapped: %v", err)
	}
}

func TestRedeploy_RollsThroughTheRollerAndAnswersTheService(t *testing.T) {
	roller := RollerFunc(func(context.Context, string, *SignedRelease) (string, error) { return "web", nil })
	f := newFixture(t, func(c *Config) { c.Rollout = roller })
	f.deploy(t, "web")
	svc, err := f.plane.Redeploy(callertest.APIContext(), "acme", &SignedRelease{})
	if err != nil {
		t.Fatal(err)
	}
	if svc.Name != "web" {
		t.Fatalf("redeploy answered %q, want web", svc.Name)
	}
}

// TestRedeploy_ARefusedReleaseKeepsThePreviousReleaseServing rolls
// releases out as the ab-switch strategy does: fill the inactive slot and
// switch to it, or, when the fill fails, drain it. After two rollouts the
// inactive slot holds the previous release; a release the scale check
// refuses must leave it there, with its instance up.
func TestRedeploy_ARefusedReleaseKeepsThePreviousReleaseServing(t *testing.T) {
	ctx := callertest.APIContext()
	var f *fixture
	roller := RollerFunc(func(c context.Context, tenant string, sr *SignedRelease) (string, error) {
		var rel Release
		if err := json.Unmarshal(sr.Payload, &rel); err != nil {
			return "", err
		}
		name := rel.Manifest.Name
		svc, err := f.plane.Get(c, tenant, name)
		if err != nil {
			return name, err
		}
		to := "a"
		if svc.Slot == "a" {
			to = "b"
		}
		if err := f.plane.FillSlot(c, 1, to, &rel); err != nil {
			return name, errors.Join(err, f.plane.DrainSlot(c, 1, tenant, name, to))
		}
		return name, f.plane.SwitchSlot(c, 1, tenant, name, to)
	})
	f = newFixture(t, func(c *Config) { c.Rollout = roller })
	m := validManifest()
	f.deploy(t, m.Name)
	release := func(version string, m *Manifest) *SignedRelease {
		return f.signRelease(t, version, m)
	}
	for _, v := range []string{"previous", "current"} {
		if _, err := f.plane.Redeploy(ctx, "acme", release(v, m)); err != nil {
			t.Fatalf("redeploy %s: %v", v, err)
		}
	}
	refused := validManifest()
	refused.Scale = &Scale{Replicas: intp(2)}
	_, err := f.plane.Redeploy(ctx, "acme", release("refused", refused))
	wantErr(t, err, ErrInvalidManifest)

	svc, err := f.plane.Get(ctx, "acme", m.Name)
	if err != nil {
		t.Fatal(err)
	}
	if svc.Slot != "b" || svc.Release == nil || svc.Release.Version != "current" {
		t.Fatalf("active slot %q after the refused redeploy, want b running current", svc.Slot)
	}
	if prev, ok := svc.Slots["a"]; !ok || prev.Version != "previous" {
		t.Fatalf("slot a holds version %q (held %v) after the refused redeploy, want previous", prev.Version, ok)
	}
	f.launcher.mu.Lock()
	defer f.launcher.mu.Unlock()
	for _, slot := range []string{"a", "b"} {
		if !f.launcher.live[m.Name+"@"+slot] {
			t.Fatalf("the instance in slot %s is not running after the refused redeploy (live %v)", slot, f.launcher.live)
		}
	}
}

// signRelease signs a service release of m at version with the fixture's
// key, which the plane's keyring trusts.
func (f *fixture) signRelease(t *testing.T, version string, m *Manifest) *SignedRelease {
	t.Helper()
	r := validRelease()
	r.Version = version
	r.Manifest = *m
	sr, err := SignRelease(r, "k1", f.key)
	if err != nil {
		t.Fatal(err)
	}
	return sr
}

// TestRedeploy_AdmitsOnlyAVerifiedReleaseOfTheTenant: the redeploy
// admission consults no policy for a release that does not verify or that
// names another tenant. Such a release reaches the roller, whose
// verification refuses it with its own error, and never draws the
// admission's ErrInvalidManifest; the same release, signed for the tenant,
// is refused by admission before the roller is called.
func TestRedeploy_AdmitsOnlyAVerifiedReleaseOfTheTenant(t *testing.T) {
	ctx := callertest.APIContext()
	refusedByVerify := errors.New("the roller's verification refused the release")
	rolled := 0
	var f *fixture
	roller := RollerFunc(func(_ context.Context, _ string, sr *SignedRelease) (string, error) {
		rolled++
		return "", refusedByVerify
	})
	f = newFixture(t, func(c *Config) { c.Rollout = roller })
	m := validManifest()
	f.deploy(t, m.Name)
	scaled := validManifest()
	scaled.Scale = &Scale{Replicas: intp(2)}

	signed := f.signRelease(t, "2", scaled)
	tampered := *signed
	tampered.Payload = []byte(strings.Replace(string(signed.Payload), `"version":"2"`, `"version":"3"`, 1))
	if string(tampered.Payload) == string(signed.Payload) {
		t.Fatal("the tamper did not change the payload")
	}
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	unknown, err := SignRelease(&Release{Kind: ReleaseService, Version: "2", Manifest: *scaled,
		PolicyDigest: validRelease().PolicyDigest, Provenance: validRelease().Provenance}, "k1", otherKey)
	if err != nil {
		t.Fatal(err)
	}
	otherTenant := validManifest()
	otherTenant.Tenant = "globex"
	otherTenant.Scale = &Scale{Replicas: intp(2)}

	for name, sr := range map[string]*SignedRelease{
		"tampered":       &tampered,
		"wrong key":      unknown,
		"unsigned":       {Payload: signed.Payload},
		"another tenant": f.signRelease(t, "2", otherTenant),
	} {
		before := rolled
		_, err := f.plane.Redeploy(ctx, "acme", sr)
		if errors.Is(err, ErrInvalidManifest) {
			t.Errorf("%s: admission judged the release: %v", name, err)
		}
		if !errors.Is(err, refusedByVerify) || rolled != before+1 {
			t.Errorf("%s: Redeploy = %v (roller calls %d), want the roller's refusal", name, err, rolled-before)
		}
	}

	before := rolled
	_, err = f.plane.Redeploy(ctx, "acme", signed)
	wantErr(t, err, ErrInvalidManifest)
	if rolled != before {
		t.Fatal("a release admission refuses reached the roller")
	}
}

func TestFillSlot_RefusesANilReleaseOrAnEmptySlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	wantErr(t, f.plane.FillSlot(ctx, 1, "a", nil), ErrInvalidManifest)
	wantErr(t, f.plane.FillSlot(ctx, 1, "", fillRelease("a")), ErrInvalidManifest)
}

func TestFillSlot_RefusesTheActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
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
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 2, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, f.plane.FillSlot(ctx, 1, "b", fillRelease("b")), ErrFenced)
}

func TestDrainSlot_RefusesTheActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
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
	ctx := callertest.APIContext()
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
	ctx := callertest.APIContext()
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
	ctx := callertest.APIContext()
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
	_, err := f.plane.Stop(callertest.APIContext(), "acme", "web")
	wantErr(t, err, ErrLaunch)
}

func TestUndeploy_AHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.Undeploy(callertest.APIContext(), "acme", "web"), ErrLaunch)
	if _, err := f.plane.Get(callertest.APIContext(), "acme", "web"); err != nil {
		t.Fatalf("a failed undeploy removed the record: %v", err)
	}
}

// rotatingGrant renews to a fresh reference each time, as an issuer that
// mints a new credential on renewal does.
type rotatingGrant struct {
	*grant
	n int
}

func (g *rotatingGrant) Grant(ctx context.Context, m *Manifest, prior string) (string, error) {
	ref, err := g.grant.Grant(ctx, m, prior)
	if err != nil || prior == "" {
		return ref, err
	}
	g.n++
	return fmt.Sprintf("%s#%d", ref, g.n), nil
}

// refreshingLauncher delivers renewed credentials to a running instance.
type refreshingLauncher struct {
	*launcher
	err       error
	refreshed int
}

func (l *refreshingLauncher) Refresh(context.Context, *Service) error {
	l.refreshed++
	return l.err
}

func TestRenewNames_DeliversRenewedCredentialsThroughTheRefresher(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"delivered", nil}, {"refused", errors.New("instance unreachable")}} {
		t.Run(tc.name, func(t *testing.T) {
			var rl *refreshingLauncher
			f := newFixture(t, func(c *Config) {
				rl = &refreshingLauncher{launcher: c.Launcher.(*launcher), err: tc.err}
				c.Launcher = rl
				for i, g := range c.Grants {
					if g.Kind() == GrantIdentity {
						c.Grants[i] = &rotatingGrant{grant: g.(*grant)}
					}
				}
			})
			f.deploy(t, "web")
			out, err := f.plane.RenewNames(callertest.APIContext())
			if tc.err == nil && err != nil {
				t.Fatalf("renew: %v", err)
			}
			if tc.err != nil {
				wantErr(t, err, ErrGrant)
			}
			if rl.refreshed != 1 {
				t.Fatalf("refreshed %d times, want 1", rl.refreshed)
			}
			if len(out) != 1 || out[0].Grants[GrantIdentity] == "" {
				t.Fatalf("renewed %+v, want web with its new identity", out)
			}
		})
	}
}

func TestRenewNames_AFailedGrantIsReportedAndTheHeldOneKept(t *testing.T) {
	f := newFixture(t)
	held := f.deploy(t, "web").Grants[GrantRBAC]
	f.grants[GrantRBAC].fail = errors.New("issuer down")
	_, err := f.plane.RenewNames(callertest.APIContext())
	wantErr(t, err, ErrGrant)
	svc, err := f.plane.Get(callertest.APIContext(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.Grants[GrantRBAC] != held {
		t.Fatalf("rbac grant %q after a failed renewal, want %q", svc.Grants[GrantRBAC], held)
	}
}

func TestRenewNames_RenewsTheActiveSlotsManifest(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 1, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.plane.RenewNames(ctx); err != nil {
		t.Fatalf("renew a switched service: %v", err)
	}
}

func TestFillSlot_RefusesANodeRelease(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	rel := fillRelease("a")
	rel.Kind = ReleaseNode
	wantErr(t, f.plane.FillSlot(callertest.APIContext(), 1, "a", rel), ErrInvalidManifest)
}

func TestFillSlot_ClaimRefusals(t *testing.T) {
	ctx := callertest.APIContext()
	f := newFixture(t)
	wantErr(t, f.plane.FillSlot(ctx, 1, "a", fillRelease("a")), ErrNotFound)
	f.deploy(t, "web")
	wantErr(t, f.plane.FillSlot(WithGeneration(ctx, "another-generation"), 1, "a", fillRelease("a")), ErrFenced)
}

func TestFillSlot_ALaunchFailureIsALaunchErrorAndLeavesTheSlotEmpty(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	f.launcher.mu.Lock()
	f.launcher.launchErr = errors.New("image pull failed")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.FillSlot(ctx, 1, "b", fillRelease("b")), ErrLaunch)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.Slots["b"]; ok {
		t.Fatal("a slot whose launch failed is held")
	}
}

func TestFillSlot_RefillingASlotWhoseHaltFailsIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 1, "b", fillRelease("b")); err != nil {
		t.Fatal(err)
	}
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.FillSlot(ctx, 1, "b", fillRelease("b2")), ErrLaunch)
}

// failSlotHalts lets the first Halt succeed and fails every later one, so
// the service's own instance halts and a filled slot beside it does not.
func failSlotHalts(f *fixture) {
	f.launcher.mu.Lock()
	defer f.launcher.mu.Unlock()
	f.launcher.onHalt = func() { f.launcher.haltErr = errors.New("slot runtime unavailable") }
}

func TestStop_ASlotHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 1, "b", fillRelease("b")); err != nil {
		t.Fatal(err)
	}
	failSlotHalts(f)
	_, err := f.plane.Stop(ctx, "acme", "web")
	wantErr(t, err, ErrLaunch)
}

func TestUndeploy_ASlotHaltFailureIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 1, "b", fillRelease("b")); err != nil {
		t.Fatal(err)
	}
	failSlotHalts(f)
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrLaunch)
}

func TestUndeploy_ARevokeFailureKeepsTheRecordForARetry(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	f.grants[GrantRBAC].revoked = errors.New("issuer down")
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("a failed revoke removed the record: %v", err)
	}
	if svc.Grants[GrantRBAC] == "" {
		t.Fatal("the grant whose revoke failed was dropped from the record")
	}
}

func TestPlane_TheRollerAndTheSlotContext(t *testing.T) {
	f := newFixture(t)
	if f.plane.Roller() != nil {
		t.Fatal("a plane built without a roller answers one")
	}
	f.plane.SetRoller(RollerFunc(func(context.Context, string, *SignedRelease) (string, error) { return "", nil }))
	if f.plane.Roller() == nil {
		t.Fatal("SetRoller did not set the roller")
	}
	if got := SlotOf(WithSlot(callertest.APIContext(), "a")); got != "a" {
		t.Fatalf("SlotOf = %q, want a", got)
	}
	if SlotHost(validManifest(), "a") == SlotHost(validManifest(), "") {
		t.Fatal("a slot's host is the deployed instance's host")
	}
}

func TestSwitchSlot_AnEmptySlotIsATransitionError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	wantErr(t, f.plane.SwitchSlot(callertest.APIContext(), 1, "acme", "web", "b"), ErrTransition)
}

func TestSwitchSlot_AFailedHaltOfTheDeployedInstanceIsALaunchError(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	if err := f.plane.FillSlot(ctx, 1, "a", fillRelease("a")); err != nil {
		t.Fatal(err)
	}
	f.launcher.mu.Lock()
	f.launcher.haltErr = errors.New("runtime unavailable")
	f.launcher.mu.Unlock()
	wantErr(t, f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"), ErrLaunch)
}

func TestSwitchSlot_AGrantFailureWhoseRelaunchFailsLeavesTheServiceHalted(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	rel := fillRelease("a")
	rel.Manifest.Role = "user"
	if err := f.plane.FillSlot(ctx, 1, "a", rel); err != nil {
		t.Fatal(err)
	}
	f.grants[GrantRBAC].failRole = "user"
	f.launcher.mu.Lock()
	f.launcher.launchErr = errors.New("image pull failed")
	f.launcher.mu.Unlock()
	err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a")
	wantErr(t, err, ErrGrant)
	wantErr(t, err, f.launcher.launchErr)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != StateHalted {
		t.Fatalf("state %s, want halted: the deployed instance did not come back", svc.State)
	}
}

func TestRestart_LaunchFailures(t *testing.T) {
	ctx := callertest.APIContext()
	t.Run("halt", func(t *testing.T) {
		f := newFixture(t)
		f.deploy(t, "web")
		f.launcher.mu.Lock()
		f.launcher.haltErr = errors.New("runtime unavailable")
		f.launcher.mu.Unlock()
		_, err := f.plane.Restart(ctx, "acme", "web")
		wantErr(t, err, ErrLaunch)
	})
	t.Run("launch", func(t *testing.T) {
		f := newFixture(t)
		f.deploy(t, "web")
		f.launcher.mu.Lock()
		f.launcher.launchErr = errors.New("image pull failed")
		f.launcher.mu.Unlock()
		_, err := f.plane.Restart(ctx, "acme", "web")
		wantErr(t, err, ErrLaunch)
	})
	t.Run("register", func(t *testing.T) {
		f := newFixture(t)
		f.deploy(t, "web")
		f.grants[GrantName].fail = errors.New("registry unavailable")
		_, err := f.plane.Restart(ctx, "acme", "web")
		wantErr(t, err, ErrGrant)
	})
}

func TestErrors_DescribeAndUnwrapToTheirSentinels(t *testing.T) {
	cause := errors.New("lookup failed")
	for _, tc := range []struct {
		err      error
		sentinel error
	}{
		{&SignatureError{KeyID: "k1", Reason: "bad"}, ErrSignature},
		{&TransitionError{Verb: VerbStop, State: StateStopped}, ErrTransition},
		{&OwnerCheckError{Tenant: "acme", Name: "web", Err: cause}, cause},
		{&ReleaseError{Field: "version", Reason: "empty"}, ErrInvalidRelease},
	} {
		if tc.err.Error() == "" {
			t.Fatalf("%T has no message", tc.err)
		}
		wantErr(t, tc.err, tc.sentinel)
	}
}

func TestDecodeService_TheActiveManifestAndTheSigningKey(t *testing.T) {
	f := newFixture(t)
	encode := func(svc *Service) []byte {
		t.Helper()
		raw, err := json.Marshal(svc)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := decodeService([]byte("{")); err == nil {
		t.Fatal("a record that is not JSON decoded")
	}

	sm := f.sign(t, validManifest())
	got, err := decodeService(encode(&Service{Signed: *sm}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.Name != "web" || got.KeyID() != "k1" {
		t.Fatalf("manifest %q key %q, want web and k1", got.Manifest.Name, got.KeyID())
	}
	if _, err := decodeService(encode(&Service{Signed: SignedManifest{Payload: []byte("x"), KeyID: "k1"}})); err == nil {
		t.Fatal("a signed manifest whose payload is not JSON decoded")
	}

	m := validManifest()
	m.Name = "api"
	sr, err := SignRelease(&Release{
		Kind: ReleaseService, Version: "v2", Manifest: *m,
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry.acme.internal/api/provenance",
	}, "k2", f.key)
	if err != nil {
		t.Fatal(err)
	}
	got, err = decodeService(encode(&Service{Signed: *sm, Release: &Release{Signed: sr}}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.Name != "api" || got.KeyID() != "k2" {
		t.Fatalf("manifest %q key %q, want the signed release's api and k2", got.Manifest.Name, got.KeyID())
	}
	unsigned := &Release{Kind: ReleaseService, Version: "v3", Manifest: *m}
	if got, err = decodeService(encode(&Service{Signed: *sm, Release: unsigned})); err != nil || got.Manifest.Name != "api" {
		t.Fatalf("an unsigned release's manifest: %v", err)
	}
	bad := &Release{Signed: &SignedRelease{Payload: []byte("x"), KeyID: "k2"}}
	if _, err := decodeService(encode(&Service{Signed: *sm, Release: bad})); err == nil {
		t.Fatal("a signed release whose payload is not JSON decoded")
	}
}

// brokenSigner answers pub and fails every signature.
type brokenSigner struct{ pub crypto.PublicKey }

func (s brokenSigner) Public() crypto.PublicKey { return s.pub }

func (brokenSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errors.New("hsm unavailable")
}

func TestSign_Refusals(t *testing.T) {
	f := newFixture(t)
	pub := f.key.Public()
	rel := &Release{
		Kind: ReleaseService, Version: "v2", Manifest: *validManifest(),
		PolicyDigest: "sha256:" + strings.Repeat("cd", 32),
		Provenance:   "slsa://registry.acme.internal/web/provenance",
	}

	_, err := SignRelease(rel, "k1", nil)
	wantErr(t, err, ErrConfig)
	_, err = SignRelease(&Release{}, "k1", f.key)
	if err == nil {
		t.Fatal("an empty release was signed")
	}
	_, err = SignRelease(rel, "k1", brokenSigner{pub: "not a key"})
	wantErr(t, err, ErrSignature)
	_, err = SignRelease(rel, "k1", brokenSigner{pub: pub})
	wantErr(t, err, ErrSignature)

	_, err = Sign(validManifest(), "", f.key)
	wantErr(t, err, ErrConfig)
	_, err = Sign(validManifest(), "k1", brokenSigner{pub: "not a key"})
	wantErr(t, err, ErrSignature)
	_, err = Sign(validManifest(), "k1", brokenSigner{pub: pub})
	wantErr(t, err, ErrSignature)
}

// setLaunch sets what the next launches record as resolved, and their error.
func (l *launcher) setLaunch(version string, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.config = []ConfigResolution{{Kind: "parameter", Path: "/web/conf", Version: version}}
	l.launchErr = err
}

// The service records what its active instance resolved, through fills,
// switches and drains.
func TestSwitchSlot_ConfigFollowsTheActiveInstance(t *testing.T) {
	f := newFixture(t)
	ctx := callertest.APIContext()
	want := func(step, version string) *Service {
		t.Helper()
		svc, err := f.plane.Get(ctx, "acme", "web")
		if err != nil {
			t.Fatal(err)
		}
		if len(svc.Config) != 1 || svc.Config[0].Version != version {
			t.Fatalf("after %s: Config = %+v, want version %s", step, svc.Config, version)
		}
		return svc
	}
	fill := func(slot string) {
		t.Helper()
		f.launcher.setLaunch(slot, nil)
		if err := f.plane.FillSlot(ctx, 1, slot, fillRelease(slot)); err != nil {
			t.Fatalf("fill %s: %v", slot, err)
		}
	}
	switchTo := func(slot string) {
		t.Helper()
		if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", slot); err != nil {
			t.Fatalf("switch to %s: %v", slot, err)
		}
	}
	f.launcher.setLaunch("live", nil)
	f.deploy(t, "web")
	want("the deploy", "live")
	fill("a")
	want("filling a", "live")
	switchTo("a")
	want("the switch to a", "a")
	fill("b")
	want("filling b", "a")
	switchTo("b")
	want("the switch to b", "b")
	switchTo("a")
	want("the switch back to a", "a")

	if err := f.plane.DrainSlot(ctx, 1, "acme", "web", "b"); err != nil {
		t.Fatal(err)
	}
	if svc := want("draining b", "a"); svc.SlotConfig["b"] != nil {
		t.Fatalf("the drained slot still records %+v", svc.SlotConfig["b"])
	}
	fill("b")
	f.launcher.setLaunch("b2", errors.New("image pull failed"))
	wantErr(t, f.plane.FillSlot(ctx, 1, "b", fillRelease("b2")), ErrLaunch)
	if svc := want("a failed fill of b", "a"); svc.SlotConfig["b"] != nil {
		t.Fatalf("the slot of a failed fill still records %+v", svc.SlotConfig["b"])
	}
}

// A failed first switch relaunches the deployed instance, which resolves its
// parameters again: the service records what the relaunch resolved.
func TestSwitchSlot_AFailedSwitchRecordsTheRelaunchedConfig(t *testing.T) {
	f := newFixture(t)
	f.launcher.setLaunch("first", nil)
	f.deploy(t, "web")
	ctx := callertest.APIContext()
	rel := fillRelease("a")
	rel.Manifest.Role = "user"
	if err := f.plane.FillSlot(ctx, 1, "a", rel); err != nil {
		t.Fatal(err)
	}
	f.grants[GrantRBAC].failRole = "user"
	f.launcher.setLaunch("relaunched", nil)
	wantErr(t, f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"), ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != StateRunning || len(svc.Config) != 1 || svc.Config[0].Version != "relaunched" {
		t.Fatalf("state %s Config %+v, want running with the relaunch's config", svc.State, svc.Config)
	}
}
