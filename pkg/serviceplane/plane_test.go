package serviceplane

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

var ctx = callertest.APIContext()

// holdsAllButName reports whether svc holds every grant kind but the name,
// as a record does whose instance never launched: the name is registered
// only at the endpoint a launch records.
func holdsAllButName(svc *Service) bool {
	if _, ok := svc.Grants[GrantName]; ok || len(svc.Grants) != len(GrantKinds)-1 {
		return false
	}
	for _, k := range GrantKinds {
		if k != GrantName && svc.Grants[k] == "" {
			return false
		}
	}
	return true
}

func TestDeploy_GrantsAllFiveInOrderAndLaunches(t *testing.T) {
	f := newFixture(t)
	svc := f.deploy(t, "web")
	if svc.State != StateRunning || svc.Revision != 1 || svc.Verb != "" {
		t.Fatalf("deployed service = %+v", svc)
	}
	// The name is registered last, after the launch, at the endpoint the
	// launch recorded.
	want := "grant secrets prior=,grant identity prior=,grant certificate prior=,grant rbac prior=,grant name prior="
	if got := f.ledger.String(); got != want {
		t.Fatalf("grants = %s, want %s", got, want)
	}
	if svc.Grants[GrantRBAC] != "rbac:web:operator" || len(svc.Grants) != len(GrantKinds) {
		t.Fatalf("grant refs = %v", svc.Grants)
	}
	if svc.Endpoint != "web@:8443" {
		t.Fatalf("endpoint = %q, want the launch's", svc.Endpoint)
	}
	if got := strings.Join(f.launcher.calls, ","); got != "launch web" {
		t.Fatalf("launcher calls = %s", got)
	}
	stored, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || stored.State != StateRunning || stored.Manifest.Containers[0].Image.Digest != svc.Manifest.Containers[0].Image.Digest {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

func TestDeploy_RefusesAnUnverifiedManifest(t *testing.T) {
	f := newFixture(t)
	sm := f.sign(t, validManifest())
	sm.Payload = []byte(strings.Replace(string(sm.Payload), `"operator"`, `"admin"`, 1))
	_, err := f.plane.Deploy(ctx, "acme", sm)
	wantErr(t, err, ErrSignature)
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unverified manifest was stored: %v", err)
	}
	if f.ledger.String() != "" || len(f.launcher.calls) != 0 {
		t.Fatal("an unverified manifest was granted or launched")
	}
}

func TestDeploy_RefusesAManifestForAnotherTenant(t *testing.T) {
	f := newFixture(t)
	sm := f.sign(t, validManifest())
	for _, tenant := range []string{"", "acme2"} {
		_, err := f.plane.Deploy(ctx, tenant, sm)
		wantErr(t, err, ErrTenant)
		_, err = f.plane.replace(ctx, tenant, sm)
		wantErr(t, err, ErrTenant)
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a manifest deployed outside its tenant was stored: %v", err)
	}
	if f.ledger.String() != "" || len(f.launcher.calls) != 0 {
		t.Fatal("a manifest for another tenant was granted or launched")
	}
}

func TestDeploy_TheNameIsTakenOnce(t *testing.T) {
	f := newFixture(t)
	sm := f.sign(t, validManifest())
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.plane.Deploy(ctx, "acme", sm)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else {
			wantErr(t, err, ErrExists)
		}
	}
	if won != 1 {
		t.Fatalf("%d deploys of one name won, want 1", won)
	}
}

func TestDeploy_AFailedGrantRevokesTheMadeOnesAndReleasesTheName(t *testing.T) {
	f := newFixture(t)
	f.grants[GrantRBAC].fail = errors.New("role store down")
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrGrant)
	// The name is registered only after a launch: a deploy that fails
	// before it never registers one, and revokes what it made.
	want := "grant secrets prior=,grant identity prior=,grant certificate prior=," +
		"revoke certificate:web:operator,revoke identity:web:operator,revoke secrets:web:operator"
	if got := f.ledger.String(); got != want {
		t.Fatalf("ledger = %s, want %s", got, want)
	}
	if len(f.launcher.calls) != 0 {
		t.Fatal("launched without its grants")
	}
	f.grants[GrantRBAC].fail = nil
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("the name was not released: %v", err)
	}
}

func TestDeploy_AFailedRollbackKeepsTheRecordForUndeploy(t *testing.T) {
	f := newFixture(t)
	f.grants[GrantRBAC].fail = errors.New("role store down")
	f.grants[GrantIdentity].revoked = errors.New("CA unreachable")
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("the record holding an outstanding grant was removed: %v", err)
	}
	if svc.State != StateHalted || len(svc.Grants) != 1 || svc.Grants[GrantIdentity] != "identity:web:operator" || svc.Reason == "" {
		t.Fatalf("after a failed rollback = %+v", svc)
	}
	f.grants[GrantIdentity].revoked = nil
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy: %v", err)
	}
	if got := f.ledger.String(); !strings.HasSuffix(got, ",revoke identity:web:operator,revoke secrets:web:operator,revoke identity:web:operator") {
		t.Fatalf("ledger = %s, want the undeploy to revoke the identity again", got)
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); err == nil {
		t.Fatal("undeploy left the record")
	}
}

func TestDeploy_AFailedLaunchHaltsAndResumeRecovers(t *testing.T) {
	f := newFixture(t)
	f.launcher.launchErr = errors.New("image pull failed")
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrLaunch)
	svc, _ := f.plane.Get(ctx, "acme", "web")
	// Every grant but the name, which no instance was launched to carry.
	if svc.State != StateHalted || svc.Reason != "image pull failed" || !holdsAllButName(svc) {
		t.Fatalf("after a failed launch = %+v", svc)
	}
	f.launcher.launchErr = nil
	svc, err = f.plane.Resume(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning || svc.Reason != "" || len(svc.Grants) != len(GrantKinds) || svc.Endpoint == "" {
		t.Fatalf("resume = %+v, %v", svc, err)
	}
}

// TestLaunch_ACancelledRequestStillSettles checks a request cancelled
// during its launch still leaves the service halted, not transitioning.
func TestLaunch_ACancelledRequestStillSettles(t *testing.T) {
	f := newFixture(t)
	cancelling := func(cancel context.CancelFunc) func(context.Context) error {
		return func(c context.Context) error {
			cancel()
			return c.Err()
		}
	}

	dctx, cancel := context.WithCancel(ctx)
	f.launcher.onLaunch = cancelling(cancel)
	if _, err := f.plane.Deploy(dctx, "acme", f.sign(t, validManifest())); err == nil {
		t.Fatal("deploy: want the cancellation")
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted || !holdsAllButName(svc) {
		t.Fatalf("after a cancelled deploy = %+v, %v", svc, err)
	}

	f.launcher.onLaunch = nil
	if _, err := f.plane.Resume(ctx, "acme", "web"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	rctx, cancel := context.WithCancel(ctx)
	f.launcher.onLaunch = cancelling(cancel)
	if _, err := f.plane.Restart(rctx, "acme", "web"); err == nil {
		t.Fatal("restart: want the cancellation")
	}
	svc, err = f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted {
		t.Fatalf("after a cancelled restart = %+v, %v", svc, err)
	}
}

// TestMarkHalted_RecoversAStaleClaim checks a claim whose settlement write
// failed is recovered once it is older than the stale bound, and not before.
func TestMarkHalted_RecoversAStaleClaim(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.onLaunch = func(context.Context) error {
		f.guard.setLoseSwaps(true) // the final write is lost
		return nil
	}
	if _, err := f.plane.Restart(ctx, "acme", "web"); err == nil {
		t.Fatal("restart: want the lost settlement write")
	}
	f.guard.setLoseSwaps(false)
	f.launcher.onLaunch = nil
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateTransitioning {
		t.Fatalf("after a lost settlement = %+v, %v", svc, err)
	}

	_, err = f.plane.MarkHalted(ctx, "acme", "web", "lost node")
	wantErr(t, err, ErrTransition)
	f.advance(DefaultStaleClaim + time.Second)
	svc, err = f.plane.MarkHalted(ctx, "acme", "web", "claim abandoned")
	if err != nil || svc.State != StateHalted || svc.Verb != "" || svc.Reason != "claim abandoned" || len(svc.Grants) != len(GrantKinds) {
		t.Fatalf("mark halted a stale claim = %+v, %v", svc, err)
	}
	svc, err = f.plane.Resume(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning {
		t.Fatalf("resume = %+v, %v", svc, err)
	}
}

func TestRecover_LeavesAClaimThatSettledAfterTheScan(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.onLaunch = func(context.Context) error {
		f.guard.setLoseSwaps(true) // the final write is lost
		return nil
	}
	if _, err := f.plane.Restart(ctx, "acme", "web"); err == nil {
		t.Fatal("restart: want the lost settlement write")
	}
	f.guard.setLoseSwaps(false)
	f.launcher.onLaunch = nil
	f.advance(DefaultStaleClaim + time.Second)
	scanned, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || scanned.State != StateTransitioning {
		t.Fatalf("scanned = %+v, %v", scanned, err)
	}

	// The verb settles between Recover's scan and its recover step.
	cur, err := f.plane.store.load(ctx, "test", "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	settled := *cur.svc
	settled.State, settled.Verb, settled.UpdatedAt = StateRunning, "", f.now()
	if _, err := f.plane.store.swap(ctx, "test", cur, &settled); err != nil {
		t.Fatal(err)
	}

	_, err = f.plane.recoverStale(ctx, scanned, f.now().Add(-DefaultStaleClaim))
	wantErr(t, err, ErrConflict)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning {
		t.Fatalf("a settled service was halted by recovery: %+v, %v", svc, err)
	}
	got, err := f.plane.Recover(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("recover = %v, %v", got, err)
	}
}

func TestDeploy_ALostSettlementKeepsEveryGrantForUndeploy(t *testing.T) {
	f := newFixture(t)
	f.launcher.onLaunch = func(context.Context) error {
		// The name's checkpoint is written after the launch; the final
		// write is lost.
		f.guard.setLoseOnce(1)
		return nil
	}
	m := validManifest()
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, m)); err == nil {
		t.Fatal("deploy: want the lost settlement write")
	}
	f.guard.setLoseSwaps(false)
	f.launcher.onLaunch = nil
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateTransitioning || len(svc.Grants) != len(GrantKinds) {
		t.Fatalf("after a lost settlement = %+v, %v", svc, err)
	}

	f.advance(DefaultStaleClaim + time.Second)
	svc, err = f.plane.MarkHalted(ctx, "acme", "web", "claim abandoned")
	if err != nil || svc.State != StateHalted || len(svc.Grants) != len(GrantKinds) {
		t.Fatalf("mark halted = %+v, %v", svc, err)
	}
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatal(err)
	}
	want := "revoke rbac:web:operator,revoke name:web:operator," +
		"revoke certificate:web:operator,revoke identity:web:operator,revoke secrets:web:operator"
	if got := f.ledger.String(); !strings.HasSuffix(got, want) {
		t.Fatalf("ledger = %s, want it to end with %s", got, want)
	}
}

// A name registered at the launch's endpoint whose checkpoint is lost is
// revoked: no record holds it, so no undeploy would.
func TestDeploy_ALostNameCheckpointRevokesTheEndpointName(t *testing.T) {
	f := newFixture(t)
	f.launcher.onLaunch = func(context.Context) error {
		f.guard.setLoseSwaps(true)
		return nil
	}
	if _, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest())); err == nil {
		t.Fatal("deploy: want the lost checkpoint")
	}
	f.guard.setLoseSwaps(false)
	f.launcher.onLaunch = nil
	if got := f.ledger.String(); !strings.HasSuffix(got, "grant name prior=,revoke name:web:operator") {
		t.Fatalf("ledger = %s, want the unrecorded name revoked", got)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || !holdsAllButName(svc) {
		t.Fatalf("after a lost name checkpoint = %+v, %v", svc, err)
	}
}

func TestDeploy_AFailedCheckpointRollsBackTheGrant(t *testing.T) {
	f := newFixture(t)
	// The secrets checkpoint is written; the identity's is lost.
	f.guard.setLoseAfter(1)
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
	wantErr(t, err, ErrGrant)
	want := "grant secrets prior=,grant identity prior=," +
		"revoke identity:web:operator,revoke secrets:web:operator"
	if got := f.ledger.String(); got != want {
		t.Fatalf("ledger = %s, want %s", got, want)
	}
	f.guard.setLoseAfter(0)
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the name is released: get = %v", err)
	}
	f.deploy(t, "web")
}

// TestRedeploy_AFailedCheckpointRestoresAReplacedGrant checks a redeploy
// that fails after replacing held grants (operator to admin) gives the prior
// manifest's grants back, so the record holds what is in force.
func TestRedeploy_AFailedCheckpointRestoresAReplacedGrant(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.ledger.reset()
	m := validManifest()
	m.Role = "admin"
	// The claim and the secrets, identity and certificate checkpoints are
	// written; the RBAC one is lost. The name is registered only after
	// the launch, so the failed redeploy never moved it.
	f.guard.setLoseOnce(4)
	_, err := f.plane.replace(ctx, "acme", f.sign(t, m))
	wantErr(t, err, ErrGrant)
	want := "grant secrets prior=secrets:web:operator," +
		"grant identity prior=identity:web:operator,grant certificate prior=certificate:web:operator," +
		"grant rbac prior=rbac:web:operator," +
		"grant rbac prior=rbac:web:admin," +
		"grant certificate prior=certificate:web:admin,grant identity prior=identity:web:admin," +
		"grant secrets prior=secrets:web:admin"
	if got := f.ledger.String(); got != want {
		t.Fatalf("ledger = %s, want %s", got, want)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted || svc.Cleanup || svc.Grants[GrantRBAC] != "rbac:web:operator" ||
		svc.Grants[GrantName] != "name:web:operator" || len(svc.Grants) != len(GrantKinds) {
		t.Fatalf("after a failed redeploy = %+v, %v", svc, err)
	}
	if _, err := f.plane.Resume(ctx, "acme", "web"); err != nil {
		t.Fatalf("resume the restored service: %v", err)
	}
}

// TestRedeploy_AFailedRestoreKeepsTheReplacementForUndeploy checks a
// replacement grant whose restore fails stays recorded, so undeploy revokes
// it, and the record is not launched with it.
func TestRedeploy_AFailedRestoreKeepsTheReplacementForUndeploy(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	m := validManifest()
	m.Role = "admin"
	// The RBAC checkpoint is lost, and giving the operator certificate back
	// fails.
	f.guard.setLoseOnce(4)
	f.grants[GrantCertificate].failRole = "operator"
	_, err := f.plane.replace(ctx, "acme", f.sign(t, m))
	wantErr(t, err, ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted || !svc.Cleanup || svc.Grants[GrantCertificate] != "certificate:web:admin" ||
		svc.Grants[GrantRBAC] != "rbac:web:operator" || svc.Grants[GrantName] != "name:web:operator" {
		t.Fatalf("after a failed restore = %+v, %v", svc, err)
	}
	f.launcher.calls = nil
	for name, verb := range map[string]func(context.Context, string, string) (*Service, error){
		"resume": f.plane.Resume, "restart": f.plane.Restart,
	} {
		_, err := verb(ctx, "acme", "web")
		wantErr(t, err, ErrGrant)
		if got, _ := f.plane.Get(ctx, "acme", "web"); got.State != StateHalted {
			t.Fatalf("a refused %s left the record %s", name, got.State)
		}
	}
	if len(f.launcher.calls) != 0 {
		t.Fatalf("launched a record whose grants are part way: %v", f.launcher.calls)
	}
	f.ledger.reset()
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatal(err)
	}
	if got := f.ledger.String(); !strings.Contains(got, "revoke certificate:web:admin") ||
		!strings.Contains(got, "revoke name:web:operator") {
		t.Fatalf("undeploy ledger = %s, want the replacement certificate and the name revoked", got)
	}
}

// TestRelaunch_RefusesARecordWithGrantsMissingOrPartlyRevoked checks start,
// resume and restart refuse a record left by a rollback or an undeploy that
// failed part way, and that undeploy still finishes it.
func TestRelaunch_RefusesARecordWithGrantsMissingOrPartlyRevoked(t *testing.T) {
	t.Run("deploy rollback", func(t *testing.T) {
		f := newFixture(t)
		f.grants[GrantRBAC].fail = errors.New("role store down")
		// The name is not registered before a launch; the certificate
		// is the grant the rollback fails to revoke.
		f.grants[GrantCertificate].revoked = errors.New("CA unreachable")
		_, err := f.plane.Deploy(ctx, "acme", f.sign(t, validManifest()))
		wantErr(t, err, ErrGrant)
		f.grants[GrantRBAC].fail = nil
		_, err = f.plane.Resume(ctx, "acme", "web")
		wantErr(t, err, ErrGrant)
		if len(f.launcher.calls) != 0 {
			t.Fatalf("launched without its grants: %v", f.launcher.calls)
		}
		f.grants[GrantCertificate].revoked = nil
		if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("partial undeploy", func(t *testing.T) {
		f := newFixture(t)
		f.deploy(t, "web")
		f.grants[GrantIdentity].revoked = errors.New("CA unreachable")
		wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrGrant)
		f.launcher.calls = nil
		_, err := f.plane.Resume(ctx, "acme", "web")
		wantErr(t, err, ErrGrant)
		_, err = f.plane.Restart(ctx, "acme", "web")
		wantErr(t, err, ErrGrant)
		if len(f.launcher.calls) != 0 {
			t.Fatalf("launched with revoked grants: %v", f.launcher.calls)
		}
		f.grants[GrantIdentity].revoked = nil
		if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("redeploy grants anew", func(t *testing.T) {
		f := newFixture(t)
		f.deploy(t, "web")
		f.grants[GrantIdentity].revoked = errors.New("CA unreachable")
		wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrGrant)
		svc, err := f.plane.replace(ctx, "acme", f.sign(t, validManifest()))
		if err != nil || svc.State != StateRunning || svc.Cleanup {
			t.Fatalf("redeploy = %+v, %v", svc, err)
		}
	})
}

// TestStop_ACancelledRequestStillSettlesStopped checks a request cancelled
// after the containers halted still leaves the service stopped.
func TestStop_ACancelledRequestStillSettlesStopped(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	f.launcher.onHalt = cancel
	if _, err := f.plane.Stop(sctx, "acme", "web"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateStopped {
		t.Fatalf("after a cancelled stop = %+v, %v", svc, err)
	}
}

func TestStopStartRestart(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	steps := []struct {
		verb  func(context.Context, string, string) (*Service, error)
		state State
	}{
		{f.plane.Stop, StateStopped},
		{f.plane.Start, StateRunning},
		{f.plane.Restart, StateRunning},
	}
	for i, s := range steps {
		svc, err := s.verb(ctx, "acme", "web")
		if err != nil || svc.State != s.state {
			t.Fatalf("step %d = %+v, %v", i, svc, err)
		}
	}
	svc, _ := f.plane.Get(ctx, "acme", "web")
	if svc.Restarts != 1 || svc.Revision != 1 {
		t.Fatalf("restarts %d revision %d", svc.Restarts, svc.Revision)
	}
	want := "launch web,halt web,launch web,halt web,launch web"
	if got := strings.Join(f.launcher.calls, ","); got != want {
		t.Fatalf("launcher = %s, want %s", got, want)
	}
}

func TestRedeploy_ReplacesTheManifestAndReappliesGrants(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	m := validManifest()
	m.Role = "user"
	m.Containers[0].Image.Digest = "sha256:" + strings.Repeat("cd", 32)
	svc, err := f.plane.replace(ctx, "acme", f.sign(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if svc.Revision != 2 || svc.Manifest.Containers[0].Image.Digest != m.Containers[0].Image.Digest || svc.Grants[GrantRBAC] != "rbac:web:user" {
		t.Fatalf("redeployed = %+v", svc)
	}
	if !strings.Contains(f.ledger.String(), "grant rbac prior=rbac:web:operator") {
		t.Fatalf("redeploy did not pass the prior grant: %s", f.ledger.String())
	}
	other := validManifest()
	other.Name = "api"
	_, err = f.plane.replace(ctx, "acme", f.sign(t, other))
	wantErr(t, err, ErrNotFound)
}

// Replace refuses a service a release rollout switched to a slot: the
// record's release would otherwise revert the replaced manifest.
func TestRedeploy_RefusedAfterAReleaseRollout(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	rm := *validManifest()
	rm.Containers[0].Image.Digest = "sha256:" + strings.Repeat("cd", 32)
	rel := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: rm}
	if err := f.plane.FillSlot(ctx, 1, "a", rel); err != nil {
		t.Fatalf("fill slot a: %v", err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatalf("switch to a: %v", err)
	}
	f.launcher.mu.Lock()
	calls := len(f.launcher.calls)
	f.launcher.mu.Unlock()

	m := validManifest()
	m.Containers[0].Image.Digest = "sha256:" + strings.Repeat("ef", 32)
	_, err := f.plane.replace(ctx, "acme", f.sign(t, m))
	wantErr(t, err, ErrTransition)

	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != StateRunning || svc.Slot != "a" {
		t.Errorf("state %s slot %q, want running in a", svc.State, svc.Slot)
	}
	if svc.Release == nil || svc.Release.Version != "2.0.0" {
		t.Errorf("release = %+v, want 2.0.0", svc.Release)
	}
	if svc.Manifest.Containers[0].Image.Digest != rm.Containers[0].Image.Digest {
		t.Errorf("digest = %s, want the release's %s", svc.Manifest.Containers[0].Image.Digest, rm.Containers[0].Image.Digest)
	}
	f.launcher.mu.Lock()
	after := len(f.launcher.calls)
	f.launcher.mu.Unlock()
	if after != calls {
		t.Errorf("launcher calls %d -> %d: a refused replace launched or halted", calls, after)
	}
}

func TestUndeploy_HaltsRevokesInReverseAndRemoves(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(f.ledger.String(), "revoke rbac:web:operator,"+
		"revoke name:web:operator,revoke certificate:web:operator,revoke identity:web:operator,revoke secrets:web:operator") {
		t.Fatalf("ledger = %s", f.ledger.String())
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("undeployed service still stored: %v", err)
	}
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrNotFound)
}

func TestUndeploy_StaleHolderDoesNotDeleteNewerRecord(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	// Between Undeploy's load and its final delete another holder rewrites
	// the record: the stale holder's delete must leave the newer one.
	var newer []byte
	f.guard.beforeDelete = func(ctx context.Context, key string) {
		f.guard.beforeDelete = nil
		if key != serviceKey("acme", "web") {
			t.Errorf("delete of %q, want the service record", key)
		}
		raw, err := f.guard.kv.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		newer = append(append([]byte(nil), raw...), ' ')
		if err := f.guard.kv.Put(ctx, key, newer); err != nil {
			t.Fatal(err)
		}
	}
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrConflict)
	got, err := f.guard.kv.Get(ctx, serviceKey("acme", "web"))
	if err != nil {
		t.Fatalf("newer record was deleted: %v", err)
	}
	if !bytes.Equal(got, newer) {
		t.Fatalf("record = %q, want the newer holder's %q", got, newer)
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); err != nil {
		t.Fatalf("Get after a stale delete = %v", err)
	}
}

func TestUndeploy_SlowRevokesDoNotSpendTheNextWritesBound(t *testing.T) {
	prev := settleTimeout
	settleTimeout = 50 * time.Millisecond
	t.Cleanup(func() { settleTimeout = prev })

	f := newFixture(t)
	f.deploy(t, "web")
	for _, k := range GrantKinds {
		f.grants[k].revokeDelay = 2 * settleTimeout
	}
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy with revokes slower than the settle bound: %v", err)
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("undeployed service still stored: %v", err)
	}
}

func TestUndeploy_AFailedRevokeKeepsTheServiceHalted(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.grants[GrantSecrets].revoked = errors.New("vault sealed")
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted {
		t.Fatalf("after a failed revoke = %+v, %v", svc, err)
	}
}

func TestUndeploy_AFailedRevokeDropsTheRevokedGrants(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.grants[GrantCertificate].revoked = errors.New("ca unavailable")
	wantErr(t, f.plane.Undeploy(ctx, "acme", "web"), ErrGrant)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || !svc.Cleanup || len(svc.Grants) != 1 || svc.Grants[GrantCertificate] == "" {
		t.Fatalf("after a failed revoke = %+v, %v; want only the certificate kept", svc, err)
	}
	f.grants[GrantCertificate].revoked = nil
	f.ledger.reset()
	if _, err := f.plane.replace(ctx, "acme", f.sign(t, validManifest())); err != nil {
		t.Fatalf("redeploy: %v", err)
	}
	// The name is registered afresh after the relaunch.
	want := "grant secrets prior=,grant identity prior=,grant certificate prior=certificate:web:operator,grant rbac prior=,grant name prior="
	if got := f.ledger.String(); got != want {
		t.Fatalf("redeploy grants = %s, want %s", got, want)
	}
}

func TestUndeploy_ARevokeLeftToExpireSettlesAndFreesTheName(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	// The identity's and the certificate's issuer is gone from this node.
	f.grants[GrantIdentity].revoked = errors.Join(errors.New("issuer old"), ErrLeftToExpire)
	f.grants[GrantCertificate].revoked = errors.Join(errors.New("issuer old"), ErrLeftToExpire)
	if err := f.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("undeploy with credentials left to expire: %v", err)
	}
	if _, err := f.plane.Get(ctx, "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after undeploy Get = %v, want ErrNotFound", err)
	}
	f.grants[GrantIdentity].revoked = nil
	f.grants[GrantCertificate].revoked = nil
	f.deploy(t, "web")
}

// An undeploy interrupted between revokes (a crash: every later write is
// lost) leaves a record that stale recovery settles halted but never
// launchable: resume and restart refuse it, redeploy grants it anew.
func TestUndeploy_AnInterruptedRevocationIsNotLaunchedAfterRecovery(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.deploy(t, "api")
	f.guard.setLoseAfter(2) // the claim and the Cleanup mark, then the crash
	if err := f.plane.Undeploy(ctx, "acme", "web"); err == nil {
		t.Fatal("undeploy: want the lost writes")
	}
	f.guard.setLoseAfter(0)
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateTransitioning || !svc.Cleanup {
		t.Fatalf("after an interrupted undeploy = %+v, %v", svc, err)
	}

	got, err := f.plane.Recover(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("recover a fresh claim = %+v, %v; want none", got, err)
	}
	f.advance(DefaultStaleClaim + time.Second)
	got, err = f.plane.Recover(ctx)
	if err != nil || len(got) != 1 || got[0].Name != "web" || got[0].State != StateHalted || !got[0].Cleanup {
		t.Fatalf("recover = %+v, %v; want web halted for cleanup", got, err)
	}
	_, err = f.plane.Resume(ctx, "acme", "web")
	wantErr(t, err, ErrGrant)
	_, err = f.plane.Restart(ctx, "acme", "web")
	wantErr(t, err, ErrGrant)
	if svc, err := f.plane.Get(ctx, "acme", "api"); err != nil || svc.State != StateRunning {
		t.Fatalf("a running service is untouched by recovery = %+v, %v", svc, err)
	}
	m := validManifest()
	if svc, err := f.plane.replace(ctx, "acme", f.sign(t, m)); err != nil || svc.State != StateRunning || svc.Cleanup {
		t.Fatalf("redeploy after recovery = %+v, %v", svc, err)
	}
}

func TestVerbs_TheStateMachine(t *testing.T) {
	verbs := map[Verb]func(f *fixture) error{
		VerbUndeploy: func(f *fixture) error { return f.plane.Undeploy(ctx, "acme", "web") },
		VerbRedeploy: func(f *fixture) error {
			_, err := f.plane.replace(ctx, "acme", f.sign(t, validManifest()))
			return err
		},
		VerbStart:   func(f *fixture) error { _, err := f.plane.Start(ctx, "acme", "web"); return err },
		VerbStop:    func(f *fixture) error { _, err := f.plane.Stop(ctx, "acme", "web"); return err },
		VerbResume:  func(f *fixture) error { _, err := f.plane.Resume(ctx, "acme", "web"); return err },
		VerbRestart: func(f *fixture) error { _, err := f.plane.Restart(ctx, "acme", "web"); return err },
	}
	into := map[State]func(f *fixture){
		StateRunning: func(*fixture) {},
		StateStopped: func(f *fixture) { _, _ = f.plane.Stop(ctx, "acme", "web") },
		StateHalted:  func(f *fixture) { _, _ = f.plane.MarkHalted(ctx, "acme", "web", "node lost") },
		StateTransitioning: func(f *fixture) {
			if _, err := f.plane.claim(ctx, VerbRestart, "acme", "web"); err != nil {
				t.Fatal(err)
			}
		},
	}
	for state, enter := range into {
		for verb, run := range verbs {
			f := newFixture(t)
			f.deploy(t, "web")
			enter(f)
			if svc, _ := f.plane.Get(ctx, "acme", "web"); svc.State != state {
				t.Fatalf("setup: state %s, want %s", svc.State, state)
			}
			legal := false
			for _, s := range allowed[verb] {
				legal = legal || s == state
			}
			err := run(f)
			if legal && err != nil {
				t.Errorf("%s from %s: %v", verb, state, err)
			}
			if !legal {
				wantErr(t, err, ErrTransition)
			}
		}
	}
}

func TestVerbs_ALostClaimActsOnNothing(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.launcher.calls = nil
	f.guard.loseSwaps = true
	_, err := f.plane.Stop(ctx, "acme", "web")
	wantErr(t, err, ErrConflict)
	if len(f.launcher.calls) != 0 {
		t.Fatalf("a verb that lost its claim acted: %v", f.launcher.calls)
	}
}

func TestNewPlane_RequiresEveryGrantKindOnce(t *testing.T) {
	f := newFixture(t)
	base := Config{Store: f.plane.store, Verifier: Keyring{}, Launcher: f.launcher}
	var four, six []Grant
	for _, k := range GrantKinds {
		six = append(six, f.grants[k])
		if k != GrantSecrets {
			four = append(four, f.grants[k])
		}
	}
	six = append(six, f.grants[GrantName])
	for name, gs := range map[string][]Grant{"missing": four, "duplicate": six, "nil": {nil}} {
		cfg := base
		cfg.Grants = gs
		if _, err := NewPlane(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewPlane(Config{}); !errors.Is(err, ErrConfig) {
		t.Errorf("empty config: %v", err)
	}
	if _, err := NewStore(nil, nil); !errors.Is(err, ErrConfig) {
		t.Errorf("empty store: %v", err)
	}
}

func TestList_IsScopedToTheTenant(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	f.deploy(t, "api")
	other := validManifest()
	other.Tenant = "acme2"
	if _, err := f.plane.Deploy(ctx, "acme2", f.sign(t, other)); err != nil {
		t.Fatal(err)
	}
	got, err := f.plane.List(ctx, "acme")
	if err != nil || len(got) != 2 || got[0].Name != "api" || got[1].Name != "web" {
		t.Fatalf("list = %v, %v", got, err)
	}
	_, err = f.plane.List(ctx, "")
	wantErr(t, err, ErrNotFound)
}

// renewEvery sets how often a plane renews a held claim.
func renewEvery(d time.Duration) func(*Config) {
	return func(c *Config) { c.RenewClaim = d }
}

// blockedLaunch is a Launch hook that closes entered, then blocks until
// release closes (answering nil) or its context ends (closing cancelled and
// answering the context's error).
type blockedLaunch struct {
	entered, release, cancelled chan struct{}
	enter, cancel               sync.Once
}

func blockLaunches(f *fixture) *blockedLaunch {
	b := &blockedLaunch{entered: make(chan struct{}), release: make(chan struct{}), cancelled: make(chan struct{})}
	f.launcher.onLaunch = func(lctx context.Context) error {
		b.enter.Do(func() { close(b.entered) })
		select {
		case <-b.release:
			return nil
		case <-lctx.Done():
			b.cancel.Do(func() { close(b.cancelled) })
			return lctx.Err()
		}
	}
	return b
}

func (b *blockedLaunch) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-b.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the launch never started")
	}
}

// waitFor polls cond every 5ms for at most 5s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type verbResult struct {
	svc *Service
	err error
}

// restartAsync runs Restart of acme/web in a goroutine.
func restartAsync(f *fixture) <-chan verbResult {
	done := make(chan verbResult, 1)
	go func() {
		svc, err := f.plane.Restart(ctx, "acme", "web")
		done <- verbResult{svc, err}
	}()
	return done
}

func TestClaim_ALiveVerbRenewsItsClaim(t *testing.T) {
	f := newFixture(t, renewEvery(5*time.Millisecond))
	f.deploy(t, "web")
	b := blockLaunches(f)
	done := restartAsync(f)
	b.waitEntered(t)
	f.advance(DefaultStaleClaim + time.Second)
	waitFor(t, "the claim renewed", func() bool {
		svc, err := f.plane.Get(ctx, "acme", "web")
		return err == nil && svc.State == StateTransitioning && svc.UpdatedAt.Equal(f.now())
	})
	if got, err := f.plane.Recover(ctx); err != nil || len(got) != 0 {
		t.Fatalf("recover a live claim = %+v, %v", got, err)
	}
	_, err := f.plane.MarkHalted(ctx, "acme", "web", "lost node")
	wantErr(t, err, ErrTransition)
	close(b.release)
	r := <-done
	if r.err != nil || r.svc.State != StateRunning {
		t.Fatalf("restart = %+v, %v", r.svc, r.err)
	}
}

// otherNode is a second plane over f's store whose clock runs past
// f's stale claim, as a node that recovers f's claims would.
func otherNode(t *testing.T, f *fixture) *Plane {
	t.Helper()
	var gs []Grant
	for _, k := range GrantKinds {
		gs = append(gs, f.grants[k])
	}
	p, err := NewPlane(Config{
		Store: f.plane.store, Verifier: f.plane.verifier, Launcher: &launcher{}, Grants: gs,
		Now: func() time.Time { return f.now().Add(DefaultStaleClaim + time.Minute) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaim_ATakenOverClaimCancelsTheCallAndWritesNothing(t *testing.T) {
	f := newFixture(t, renewEvery(5*time.Millisecond))
	f.deploy(t, "web")
	b := blockLaunches(f)
	done := restartAsync(f)
	b.waitEntered(t)
	other := otherNode(t, f)
	waitFor(t, "the other node to recover the claim", func() bool {
		// A renewal racing the recovery is skipped as a conflict.
		got, err := other.Recover(ctx)
		return err == nil && len(got) == 1
	})
	r := <-done
	if !errors.Is(r.err, ErrConflict) || r.svc != nil {
		t.Fatalf("restart after a takeover = %+v, %v; want ErrConflict", r.svc, r.err)
	}
	select {
	case <-b.cancelled:
	default:
		t.Fatal("the launch's context was not cancelled")
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateHalted || !strings.HasPrefix(svc.Reason, "recovered:") {
		t.Fatalf("record after a takeover = %+v, %v; want the other node's halted record", svc, err)
	}
}

func TestClaim_AStoreOutageDuringRenewalKeepsTheClaim(t *testing.T) {
	f := newFixture(t, renewEvery(5*time.Millisecond))
	f.deploy(t, "web")
	b := blockLaunches(f)
	done := restartAsync(f)
	b.waitEntered(t)
	f.guard.setFailSwaps(true)
	waitFor(t, "renewals to meet the outage", func() bool { return f.guard.failedSwaps() >= 3 })
	f.guard.setFailSwaps(false)
	f.advance(DefaultStaleClaim + time.Second)
	waitFor(t, "the claim renewed after the outage", func() bool {
		svc, err := f.plane.Get(ctx, "acme", "web")
		return err == nil && svc.State == StateTransitioning && svc.UpdatedAt.Equal(f.now())
	})
	select {
	case <-b.cancelled:
		t.Fatal("a store outage cancelled the launch")
	default:
	}
	close(b.release)
	r := <-done
	if r.err != nil || r.svc.State != StateRunning {
		t.Fatalf("restart = %+v, %v", r.svc, r.err)
	}
}

func TestClaim_ASlowFillSlotKeepsItsClaim(t *testing.T) {
	f := newFixture(t, renewEvery(5*time.Millisecond))
	f.deploy(t, "web")
	b := blockLaunches(f)
	rel := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: *validManifest()}
	done := make(chan error, 1)
	go func() { done <- f.plane.FillSlot(ctx, 1, "b", rel) }()
	b.waitEntered(t)
	f.advance(DefaultStaleClaim + time.Second)
	waitFor(t, "the slot claim renewed", func() bool {
		svc, err := f.plane.Get(ctx, "acme", "web")
		return err == nil && svc.State == StateTransitioning && svc.UpdatedAt.Equal(f.now())
	})
	if got, err := f.plane.Recover(ctx); err != nil || len(got) != 0 {
		t.Fatalf("recover a live slot claim = %+v, %v", got, err)
	}
	close(b.release)
	if err := <-done; err != nil {
		t.Fatalf("fill slot = %v", err)
	}
	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != StateRunning || svc.Slots["b"].Version != "2.0.0" {
		t.Fatalf("after fill = %+v, %v", svc, err)
	}
}

// A first slot switch whose grants fail relaunches the deployed instance it
// halted, so the service keeps serving on its deployed manifest.
func TestSwitchSlot_AFailedFirstSwitchKeepsTheDeployedInstance(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	m := *validManifest()
	m.Role = "user"
	m.Containers[0].Image.Digest = "sha256:" + strings.Repeat("cd", 32)
	rel := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: m}
	if err := f.plane.FillSlot(ctx, 1, "a", rel); err != nil {
		t.Fatalf("fill slot a: %v", err)
	}
	f.grants[GrantRBAC].failRole = "user"
	err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a")
	wantErr(t, err, ErrGrant)

	svc, err := f.plane.Get(ctx, "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if svc.State != StateRunning {
		t.Errorf("state = %s, want %s", svc.State, StateRunning)
	}
	if svc.Slot != "" {
		t.Errorf("slot = %q, want none", svc.Slot)
	}
	if svc.Manifest.Role != "operator" {
		t.Errorf("role = %q, want the deployed operator", svc.Manifest.Role)
	}
	if got, want := f.launcher.running(), []string{"web@", "web@a"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("running = %v, want %v: the deployed instance is down after a failed switch", got, want)
	}
}

// Stopping a service after two rollouts halts the inactive slot that runs
// beside the active one; start launches only the active slot again.
func TestStop_HaltsEveryFilledSlot(t *testing.T) {
	f := newFixture(t)
	f.deploy(t, "web")
	relA := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: *validManifest()}
	if err := f.plane.FillSlot(ctx, 1, "a", relA); err != nil {
		t.Fatalf("fill slot a: %v", err)
	}
	if err := f.plane.SwitchSlot(ctx, 1, "acme", "web", "a"); err != nil {
		t.Fatalf("switch to a: %v", err)
	}
	relB := &Release{Kind: ReleaseService, Version: "3.0.0", Manifest: *validManifest()}
	if err := f.plane.FillSlot(ctx, 2, "b", relB); err != nil {
		t.Fatalf("fill slot b: %v", err)
	}
	if err := f.plane.SwitchSlot(ctx, 2, "acme", "web", "b"); err != nil {
		t.Fatalf("switch to b: %v", err)
	}
	if got := strings.Join(f.launcher.running(), ","); got != "web@a,web@b" {
		t.Fatalf("running after two rollouts = %s, want web@a,web@b", got)
	}

	svc, err := f.plane.Stop(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if svc.State != StateStopped {
		t.Errorf("state = %s, want %s", svc.State, StateStopped)
	}
	if got := f.launcher.running(); len(got) != 0 {
		t.Errorf("stop left %v running", got)
	}
	if _, ok := svc.Slots["b"]; len(svc.Slots) != 1 || !ok {
		t.Errorf("slots = %v, want only the active slot b", svc.Slots)
	}

	svc, err = f.plane.Start(ctx, "acme", "web")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if svc.State != StateRunning || svc.Slot != "b" {
		t.Errorf("start: state %s slot %q, want running in b", svc.State, svc.Slot)
	}
	if svc.Release == nil || svc.Release.Version != "3.0.0" {
		t.Errorf("start: release = %+v, want 3.0.0", svc.Release)
	}
	if got := strings.Join(f.launcher.running(), ","); got != "web@b" {
		t.Errorf("running after start = %s, want web@b", got)
	}
}

func TestPlane_DeployRefusesStableIdentityUntilSupported(t *testing.T) {
	f := newFixture(t)
	m := validManifest()
	m.Scale = &Scale{StableIdentity: true}
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, m))
	wantErr(t, err, ErrInvalidManifest)
	var me *ManifestError
	if !errors.As(err, &me) || me.Field != "scale.stableIdentity" {
		t.Fatalf("Deploy = %v, want a ManifestError on scale.stableIdentity", err)
	}
	if _, err := f.plane.Get(ctx, "acme", m.Name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after a refused deploy = %v, want ErrNotFound", err)
	}
}

func TestPlane_DeployRefusesMinAvailableUntilSupported(t *testing.T) {
	f := newFixture(t)
	m := validManifest()
	m.Scale = &Scale{Replicas: intp(1), MinAvailable: 1}
	_, err := f.plane.Deploy(ctx, "acme", f.sign(t, m))
	wantErr(t, err, ErrInvalidManifest)
	var me *ManifestError
	if !errors.As(err, &me) || me.Field != "scale.minAvailable" {
		t.Fatalf("Deploy = %v, want a ManifestError on scale.minAvailable", err)
	}
	if _, err := f.plane.Get(ctx, "acme", m.Name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after a refused deploy = %v, want ErrNotFound", err)
	}
}

// TestPlane_SignedRedeployRunsScaleGuard rolls a release out as the
// rollout controller does, through FillSlot, and expects every scale and
// rollout refusal deploy makes.
func TestPlane_SignedRedeployRunsScaleGuard(t *testing.T) {
	zone := []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a"}}}
	cases := []struct {
		name  string
		scale *Scale
		ro    *RolloutSpec
		field string
	}{
		{name: "replicas 2", scale: &Scale{Replicas: intp(2)}, field: "scale.replicas"},
		{name: "replicas 0", scale: &Scale{Replicas: intp(0)}, field: "scale.replicas"},
		{name: "perNode", scale: &Scale{PerNode: &zone}, field: "scale.perNode"},
		{name: "empty perNode", scale: &Scale{PerNode: &[]placement.Constraint{}}, field: "scale.perNode"},
		{name: "perNode minAvailable", scale: &Scale{PerNode: &zone, MinAvailable: 1}, field: "scale.minAvailable"},
		{name: "stableIdentity", scale: &Scale{StableIdentity: true}, field: "scale.stableIdentity"},
		{name: "minAvailable", scale: &Scale{Replicas: intp(1), MinAvailable: 1}, field: "scale.minAvailable"},
		{name: "rolling", ro: &RolloutSpec{Strategy: "rolling"}, field: "rollout.strategy"},
		{name: "maxSurge 2", ro: &RolloutSpec{MaxSurge: intp(2)}, field: "rollout.maxSurge"},
		{name: "maxUnavailable 1", ro: &RolloutSpec{MaxUnavailable: intp(1)}, field: "rollout.maxUnavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validManifest()
			m.Scale, m.Rollout = tc.scale, tc.ro
			var f *fixture
			roller := RollerFunc(func(c context.Context, _ string, _ *SignedRelease) (string, error) {
				rel := &Release{Kind: ReleaseService, Version: "2", Manifest: *m}
				return m.Name, f.plane.FillSlot(c, 1, "b", rel)
			})
			f = newFixture(t, func(c *Config) { c.Rollout = roller })
			f.deploy(t, m.Name)
			_, err := f.plane.Redeploy(ctx, "acme", &SignedRelease{})
			wantErr(t, err, ErrInvalidManifest)
			var me *ManifestError
			if !errors.As(err, &me) || me.Field != tc.field {
				t.Fatalf("Redeploy = %v, want a ManifestError on %s", err, tc.field)
			}
			svc, err := f.plane.Get(ctx, "acme", m.Name)
			if err != nil {
				t.Fatal(err)
			}
			if len(svc.Slots) != 0 {
				t.Fatalf("a refused release filled slots %v", svc.Slots)
			}
		})
	}
}
