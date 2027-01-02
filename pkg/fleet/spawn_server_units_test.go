// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build linux

package fleet

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/security"
)

// procUnit is a unit with a process, and so a pid, of its own.
type procUnit struct {
	cmd *exec.Cmd
	l   *procLauncher
}

func (u *procUnit) PID() int    { return u.cmd.Process.Pid }
func (u *procUnit) Wait() error { return u.cmd.Wait() }

func (u *procUnit) Signal(sig os.Signal) error {
	if sig == syscall.SIGTERM && u.l.holdStop != nil {
		u.l.stopping <- struct{}{}
		<-u.l.holdStop
	}
	return u.cmd.Process.Signal(sig)
}

// procLauncher launches a procUnit for every unit.
type procLauncher struct {
	// holdLaunch, when set, holds every launch until it is closed.
	holdLaunch chan struct{}
	launching  chan struct{}
	// holdStop, when set, holds every SIGTERM until it is closed.
	holdStop chan struct{}
	stopping chan struct{}
	// crashes names the unit whose process exits with status 1 at once.
	crashes string
}

func (l *procLauncher) Launch(_ context.Context, spec unit.Spec) (unit.Child, error) {
	if l.holdLaunch != nil {
		l.launching <- struct{}{}
		<-l.holdLaunch
	}
	cmd := exec.Command("sleep", "600")
	if spec.Definition.Name == l.crashes {
		cmd = exec.Command("false")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &procUnit{cmd: cmd, l: l}, nil
}

// newVerbUnits is a supervisor of the units db, web (after db) and cache,
// none started. It restarts a unit once.
func newVerbUnits(t *testing.T, launcher *procLauncher) *unit.Supervisor {
	t.Helper()
	launcher.launching, launcher.stopping = make(chan struct{}, 8), make(chan struct{}, 8)
	// Not t.TempDir: a notify socket's path has a length limit.
	dir, err := os.MkdirTemp("", "units")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	units := unit.New(unit.Config{
		Units: []unit.Definition{
			{Name: "db", Readiness: unit.ReadyOnStart},
			{Name: "web", Readiness: unit.ReadyOnStart, After: []string{"db"}},
			{Name: "cache", Readiness: unit.ReadyOnStart},
		},
		Launcher:       launcher,
		RestartBackoff: time.Millisecond,
		RestartBudget:  1,
		StopTimeout:    time.Minute,
		RuntimeDir:     dir,
	})
	t.Cleanup(func() { assert.NoError(t, units.Shutdown(context.Background())) })
	return units
}

// startUnitLink is a node link whose server acts on units, and the control
// plane's client of it.
func startUnitLink(t *testing.T, units UnitSupervisor) (*nodeLink, proto.FleetRuntimeClient, *recordingAudit) {
	t.Helper()
	audit := &recordingAudit{}
	l := startNodeLink(t, func(deps *GRPCSpawnServerDeps) { deps.Units, deps.Audit = units, audit })
	return l, proto.NewFleetRuntimeClient(l.dial(t, l.callerTLS(l.controlPlane))), audit
}

// unitVerb is one unit verb called for a tenant and a unit.
type unitVerb struct {
	name string
	call func(ctx context.Context, c proto.FleetRuntimeClient, tenant, name string) error
}

func actingUnitVerbs() []unitVerb {
	return []unitVerb{
		{"StartUnit", func(ctx context.Context, c proto.FleetRuntimeClient, tenant, name string) error {
			_, err := c.StartUnit(ctx, &proto.UnitRequest{TenantId: tenant, Unit: name})
			return err
		}},
		{"StopUnit", func(ctx context.Context, c proto.FleetRuntimeClient, tenant, name string) error {
			_, err := c.StopUnit(ctx, &proto.UnitRequest{TenantId: tenant, Unit: name})
			return err
		}},
		{"RestartUnit", func(ctx context.Context, c proto.FleetRuntimeClient, tenant, name string) error {
			_, err := c.RestartUnit(ctx, &proto.UnitRequest{TenantId: tenant, Unit: name})
			return err
		}},
	}
}

func allUnitVerbs() []unitVerb {
	return append(actingUnitVerbs(), unitVerb{"ListUnits", func(ctx context.Context, c proto.FleetRuntimeClient, tenant, _ string) error {
		_, err := c.ListUnits(ctx, &proto.ListUnitsRequest{TenantId: tenant})
		return err
	}})
}

func unitPID(t *testing.T, units *unit.Supervisor, name string) int {
	t.Helper()
	pid, err := units.PID(name)
	require.NoError(t, err)
	return pid
}

func verbCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// A certificate of the cluster CA that is not the control plane's node-link
// credential calls no unit verb, whatever name it carries; the control
// plane's calls each.
func TestUnitVerbs_RefuseACallerThatIsNotTheControlPlane(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{})
	require.NoError(t, units.Start(verbCtx(t), "db"))
	pid := unitPID(t, units, "db")
	l, controlPlane, _ := startUnitLink(t, units)
	others := map[string]proto.FleetRuntimeClient{
		"another node":                 proto.NewFleetRuntimeClient(l.dial(t, l.callerTLS(l.otherNode))),
		"named like the control plane": proto.NewFleetRuntimeClient(l.dial(t, l.callerTLS(l.namedLikeControlPlane))),
	}
	for _, verb := range allUnitVerbs() {
		for caller, client := range others {
			err := verb.call(verbCtx(t), client, linkTenant, "db")
			assert.Equal(t, codes.Unauthenticated, status.Code(err), "%s as %s: %v", verb.name, caller, err)
		}
		assert.Zero(t, l.accepted.of("/"+proto.FleetRuntime_ServiceDesc.ServiceName+"/"+verb.name), verb.name)
	}
	assert.Equal(t, pid, unitPID(t, units, "db"), "a refused caller touched the unit")

	for _, verb := range allUnitVerbs() {
		assert.NoError(t, verb.call(verbCtx(t), controlPlane, linkTenant, "db"), "%s as the control plane", verb.name)
	}
	assert.NotEqual(t, pid, unitPID(t, units, "db"))
}

func TestUnitVerbs_AuthorizeTheTenantAndTheScope(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{})
	l, client, _ := startUnitLink(t, units)
	identityWith := func(scopes ...string) *orchestration.AgentIdentity {
		id := newTestIdentity()
		id.Scopes = scopes
		return id
	}
	for _, verb := range allUnitVerbs() {
		own, other := orchestration.AgentScopeRuntimeSpawn, orchestration.AgentScopeRuntimeStatus
		if verb.name == "ListUnits" {
			own, other = other, own
		}
		l.srv.SetIdentity(identityWith(own))
		for _, tenant := range []string{"", "tenant-b"} {
			err := verb.call(verbCtx(t), client, tenant, "db")
			assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s for tenant %q: %v", verb.name, tenant, err)
		}
		l.srv.SetIdentity(identityWith(other))
		err := verb.call(verbCtx(t), client, linkTenant, "db")
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%s without its scope: %v", verb.name, err)
	}
	for _, report := range units.Reports() {
		assert.Equal(t, "stopped", report.State, report.Unit)
		assert.Nil(t, report.LastExit, "a refused call launched %s", report.Unit)
	}
}

func TestUnitVerbs_RefuseWhatTheyCannotDo(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{})
	_, client, _ := startUnitLink(t, units)
	for _, verb := range actingUnitVerbs() {
		err := verb.call(verbCtx(t), client, linkTenant, "")
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s of no unit: %v", verb.name, err)
		err = verb.call(verbCtx(t), client, linkTenant, "mail")
		assert.Equal(t, codes.NotFound, status.Code(err), "%s of an unknown unit: %v", verb.name, err)
	}
	// web starts after db, which no verb on web starts.
	_, err := client.StartUnit(verbCtx(t), &proto.UnitRequest{TenantId: linkTenant, Unit: "web"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
	_, err = client.RestartUnit(verbCtx(t), &proto.UnitRequest{TenantId: linkTenant, Unit: "web"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
	assert.Zero(t, unitPID(t, units, "db"))
}

func TestUnitVerbs_WithoutASupervisor(t *testing.T) {
	_, client, _ := startUnitLink(t, nil)
	for _, verb := range actingUnitVerbs() {
		err := verb.call(verbCtx(t), client, linkTenant, "db")
		assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%s: %v", verb.name, err)
	}
	list, err := client.ListUnits(verbCtx(t), &proto.ListUnitsRequest{TenantId: linkTenant})
	require.NoError(t, err)
	assert.Empty(t, list.GetUnits())
}

// Each verb answers the unit's report after it, and acts on that unit alone.
func TestUnitVerbs_ActOnOneUnitAndAnswerItsReport(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{})
	_, client, audit := startUnitLink(t, units)
	db := &proto.UnitRequest{TenantId: linkTenant, Unit: "db"}
	started, err := client.StartUnit(verbCtx(t), db)
	require.NoError(t, err)
	assert.Equal(t, "db", started.GetUnit().GetUnit())
	assert.Equal(t, "running", started.GetUnit().GetState())
	assert.Nil(t, started.GetUnit().GetLastExit())
	_, err = client.StartUnit(verbCtx(t), &proto.UnitRequest{TenantId: linkTenant, Unit: "cache"})
	require.NoError(t, err)
	dbPID, cachePID := unitPID(t, units, "db"), unitPID(t, units, "cache")

	restarted, err := client.RestartUnit(verbCtx(t), db)
	require.NoError(t, err)
	assert.Equal(t, "running", restarted.GetUnit().GetState())
	assert.EqualValues(t, dbPID, restarted.GetUnit().GetLastExit().GetPid())
	assert.Empty(t, restarted.GetUnit().GetLastExit().GetCause())
	assert.True(t, restarted.GetUnit().GetLastExit().GetAt().IsValid())
	assert.NotEqual(t, dbPID, unitPID(t, units, "db"))
	assert.Equal(t, cachePID, unitPID(t, units, "cache"), "the restart of one unit touched another")

	stopped, err := client.StopUnit(verbCtx(t), db)
	require.NoError(t, err)
	assert.Equal(t, "stopped", stopped.GetUnit().GetState())
	list, err := client.ListUnits(verbCtx(t), &proto.ListUnitsRequest{TenantId: linkTenant})
	require.NoError(t, err)
	var got []string
	for _, report := range list.GetUnits() {
		got = append(got, report.GetUnit()+" "+report.GetState())
	}
	assert.Equal(t, []string{"cache running", "db stopped", "web stopped"}, got)

	var audited []string
	for _, event := range audit.snapshot() {
		assert.Equal(t, security.ResultSuccess, event.Result)
		assert.Equal(t, linkTenant, event.Details["tenant_id"])
		audited = append(audited, event.Action+" "+event.Details["unit"])
	}
	assert.Equal(t, []string{
		"agent.runtime.start_unit db", "agent.runtime.start_unit cache", "agent.runtime.restart_unit db",
		"agent.runtime.stop_unit db", "agent.runtime.list_units ",
	}, audited)
}

// A draining node starts no unit and still stops and lists them.
func TestUnitVerbs_WhileTheServerDrains(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{})
	require.NoError(t, units.Start(verbCtx(t), "db"))
	l, client, _ := startUnitLink(t, units)
	l.srv.draining.Store(true)

	_, spawnErr := client.Spawn(verbCtx(t), &proto.SpawnSessionRequest{TenantId: linkTenant, Backend: "acp"})
	require.Equal(t, codes.Unavailable, status.Code(spawnErr))
	for _, verb := range actingUnitVerbs() {
		if verb.name != "StopUnit" {
			assert.Equal(t, spawnErr.Error(), verb.call(verbCtx(t), client, linkTenant, "db").Error(), verb.name)
		}
	}
	assert.NotZero(t, unitPID(t, units, "db"), "a refused restart stopped the unit")
	list, err := client.ListUnits(verbCtx(t), &proto.ListUnitsRequest{TenantId: linkTenant})
	require.NoError(t, err)
	assert.Len(t, list.GetUnits(), 3)
	_, err = client.StopUnit(verbCtx(t), &proto.UnitRequest{TenantId: linkTenant, Unit: "db"})
	require.NoError(t, err)
	assert.Zero(t, unitPID(t, units, "db"))
}

// A caller that hangs up while RestartUnit is stopping the unit finds it
// running again.
func TestUnitVerbs_ACallerThatHangsUpLeavesNoUnitHalfRestarted(t *testing.T) {
	launcher := &procLauncher{holdStop: make(chan struct{})}
	units := newVerbUnits(t, launcher)
	require.NoError(t, units.Start(verbCtx(t), "db"))
	pid := unitPID(t, units, "db")
	_, client, audit := startUnitLink(t, units)

	ctx, hangUp := context.WithCancel(verbCtx(t))
	answered := make(chan error, 1)
	go func() {
		_, err := client.RestartUnit(ctx, &proto.UnitRequest{TenantId: linkTenant, Unit: "db"})
		answered <- err
	}()
	<-launcher.stopping
	hangUp()
	require.Equal(t, codes.Canceled, status.Code(<-answered))
	close(launcher.holdStop)

	require.Eventually(t, func() bool { return len(audit.snapshot()) == 1 }, 30*time.Second, time.Millisecond)
	assert.Equal(t, security.ResultSuccess, audit.snapshot()[0].Result)
	state, err := units.Status("db")
	require.NoError(t, err)
	assert.Equal(t, unit.Running, state)
	assert.NotEqual(t, pid, unitPID(t, units, "db"))
}

// A verb that is still waiting for its unit does not hold the server's stop
// past the drain's bound.
func TestUnitVerbs_DoNotHoldTheServersStop(t *testing.T) {
	launcher := &procLauncher{holdLaunch: make(chan struct{})}
	units := newVerbUnits(t, launcher)
	t.Cleanup(func() { close(launcher.holdLaunch) }) // before the units' shutdown
	l, client, _ := startUnitLink(t, units)
	go func() {
		_, _ = client.StartUnit(context.Background(), &proto.UnitRequest{TenantId: linkTenant, Unit: "db"})
	}()
	<-launcher.launching

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- l.srv.Stop(ctx) }()
	select {
	case err := <-stopped:
		assert.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("a unit verb held the server's stop")
	}
}
