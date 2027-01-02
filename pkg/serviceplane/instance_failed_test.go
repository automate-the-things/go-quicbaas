// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package serviceplane

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// restartingLauncher is the fake launcher on a node that restarts containers
// and answers how they stand.
type restartingLauncher struct {
	*launcher
	// exits holds the containers that have exited, gone those removed.
	exits map[string]int
	gone  map[string]bool
	// exitErr is what ContainerExit answers when set.
	exitErr error
	// restartErr is what RestartContainer answers when set.
	restartErr error
	// onRestart, when set, runs in RestartContainer.
	onRestart func()
}

func (l *restartingLauncher) Running(context.Context, *Service) (bool, error) {
	return len(l.exits)+len(l.gone) == 0, nil
}

func (l *restartingLauncher) ContainerExit(_ context.Context, _ *Service, container string) (ExitStatus, error) {
	if l.exitErr != nil {
		return ExitStatus{}, l.exitErr
	}
	if l.gone[container] {
		return ExitStatus{}, ErrInstanceGone
	}
	code, exited := l.exits[container]
	return ExitStatus{Exited: exited, Code: code}, nil
}

func (l *restartingLauncher) RestartContainer(_ context.Context, _ *Service, container string) error {
	l.mu.Lock()
	l.calls = append(l.calls, "restart "+container)
	l.mu.Unlock()
	if l.onRestart != nil {
		l.onRestart()
	}
	if l.restartErr != nil {
		return l.restartErr
	}
	delete(l.exits, container)
	delete(l.gone, container)
	return nil
}

// newRestarting is a fixture over a restartingLauncher with m deployed.
func newRestarting(t *testing.T, m *Manifest) (*fixture, *restartingLauncher) {
	t.Helper()
	l := &restartingLauncher{exits: map[string]int{}, gone: map[string]bool{}}
	f := newFixture(t, func(c *Config) {
		base, ok := c.Launcher.(*launcher)
		if !ok {
			t.Fatalf("launcher is %T", c.Launcher)
		}
		l.launcher = base
		c.Launcher = l
	})
	deployManifest(t, f, m)
	return f, l
}

// callsAfterDeploy are the launcher's calls since the deploy's launch.
func callsAfterDeploy(l *restartingLauncher) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls[1:])
}

func TestPlane_FailedInstanceFollowsRestartPolicy(t *testing.T) {
	const probe = "liveness probe: exit 1"
	clean, failed := 0, 3
	for _, policy := range []RestartPolicy{"", RestartAlways, RestartOnFailure, RestartNever} {
		for _, tc := range []struct {
			name string
			// exit is the code the container exited with, nil while it runs.
			exit   *int
			gone   bool
			reason string
		}{
			{name: "probe failure", reason: probe},
			{name: "exit zero", exit: &clean, reason: `container "web" exited with code 0`},
			{name: "exit non-zero", exit: &failed, reason: `container "web" exited with code 3`},
			{name: "gone", gone: true, reason: `container "web" is gone from its node`},
		} {
			// An exit is found by the recovery pass, or reported by the
			// probe that fails on the exited container.
			for _, reported := range []bool{true, false} {
				if !reported && tc.exit == nil && !tc.gone {
					continue
				}
				name := "policy " + string(policy) + "/" + tc.name + "/recovered"
				if reported {
					name = "policy " + string(policy) + "/" + tc.name + "/reported"
				}
				t.Run(name, func(t *testing.T) {
					m := validManifest()
					m.RestartPolicy = policy
					f, l := newRestarting(t, m)
					if tc.exit != nil {
						l.exits["web"] = *tc.exit
					}
					if tc.gone {
						l.gone["web"] = true
					}
					reason := tc.reason
					if reported {
						reason = probe
						if err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", probe); err != nil {
							t.Fatalf("InstanceFailed: %v", err)
						}
					} else if got, err := f.plane.Recover(callertest.APIContext()); err != nil || len(got) != 1 {
						t.Fatalf("Recover = %v, %v, want the one service", got, err)
					}

					restarts := policy == "" || policy == RestartAlways ||
						(policy == RestartOnFailure && (tc.exit == nil || *tc.exit != 0))
					svc, calls := getWeb(t, f), callsAfterDeploy(l)
					if restarts {
						if svc.State != StateRunning || svc.Restarts != 1 || svc.Unready != "" || svc.Grants[GrantName] == "" {
							t.Fatalf("service = %s, restarts %d, unready %q, grants %v; want it restarted and registered",
								svc.State, svc.Restarts, svc.Unready, svc.Grants)
						}
						if !slices.Equal(calls, []string{"restart web"}) {
							t.Fatalf("calls = %v, want only the container restarted", calls)
						}
						return
					}
					if svc.State != StateHalted || svc.Reason != reason || svc.Restarts != 0 || svc.Grants[GrantName] != "" {
						t.Fatalf("service = %s (%q), restarts %d, grants %v; want it halted for %q without a name",
							svc.State, svc.Reason, svc.Restarts, svc.Grants, reason)
					}
					if !slices.Equal(calls, []string{"halt web"}) {
						t.Fatalf("calls = %v, want only the halt", calls)
					}
				})
			}
		}
	}
}

// A gated instance that never became ready, whose startup probe fails, is a
// failed instance: it is restarted, and holds no name until it is ready.
func TestPlane_StartupFailureIsAFailedInstance(t *testing.T) {
	m := gatedManifest()
	m.Containers[0].StartupProbe, m.Containers[0].ReadinessProbe = m.Containers[0].ReadinessProbe, nil
	f, l := newRestarting(t, m)
	if err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "startup probe: exit 1"); err != nil {
		t.Fatalf("InstanceFailed: %v", err)
	}
	svc := getWeb(t, f)
	if svc.State != StateRunning || svc.Restarts != 1 || svc.Unready != unreadyWaiting || svc.Grants[GrantName] != "" {
		t.Fatalf("service = %s, restarts %d, unready %q, grants %v; want it restarted and waiting",
			svc.State, svc.Restarts, svc.Unready, svc.Grants)
	}
	if calls := callsAfterDeploy(l); !slices.Equal(calls, []string{"restart web"}) {
		t.Fatalf("calls = %v, want the container restarted", calls)
	}
	if n := nameGrants(f); n != 0 {
		t.Fatalf("the name was granted %d times before the instance was ready", n)
	}
}

func TestPlane_FailedInstanceIsUnregisteredFirst(t *testing.T) {
	f, l := newRestarting(t, validManifest())
	revoke := "revoke " + string(GrantName)
	if strings.Contains(f.ledger.String(), revoke) {
		t.Fatalf("ledger before the failure: %s", f.ledger)
	}
	var during *Service
	revoked := false
	l.onRestart = func() {
		revoked = strings.Contains(f.ledger.String(), revoke)
		during = getWeb(t, f)
	}
	if err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "liveness probe: exit 1"); err != nil {
		t.Fatalf("InstanceFailed: %v", err)
	}
	if during == nil || !revoked || during.Grants[GrantName] != "" || during.Unready == "" {
		t.Fatalf("at the restart: revoked %t, record %+v; want the name withdrawn", revoked, during)
	}

	// A registry that keeps the name keeps the instance from being touched.
	before := len(callsAfterDeploy(l))
	f.grants[GrantName].revoked = errors.New("registry down")
	err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "liveness probe: exit 1")
	if !errors.Is(err, ErrGrant) {
		t.Fatalf("InstanceFailed = %v, want ErrGrant", err)
	}
	svc := getWeb(t, f)
	if svc.State != StateRunning || svc.Grants[GrantName] == "" || svc.Restarts != 1 {
		t.Fatalf("service = %s, grants %v, restarts %d; want it running with its name kept for a retry", svc.State, svc.Grants, svc.Restarts)
	}
	if got := len(callsAfterDeploy(l)); got != before {
		t.Fatalf("the launcher was called with the name still registered: %v", callsAfterDeploy(l))
	}
}

// A restart that fails leaves the service running and unregistered, and the
// next pass restarts it, also under OnFailure when the failed restart
// stopped the container with code zero.
func TestPlane_AFailedRestartIsRetried(t *testing.T) {
	m := validManifest()
	m.RestartPolicy = RestartOnFailure
	f, l := newRestarting(t, m)
	l.restartErr = errors.New("registry unreachable")
	err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "liveness probe: exit 1")
	if !errors.Is(err, ErrLaunch) || !errors.Is(err, l.restartErr) {
		t.Fatalf("InstanceFailed = %v, want ErrLaunch over the cause", err)
	}
	if svc := getWeb(t, f); svc.State != StateRunning || svc.Unready == "" || svc.Grants[GrantName] != "" {
		t.Fatalf("service = %s, unready %q, grants %v; want it running without a name", svc.State, svc.Unready, svc.Grants)
	}
	l.exits["web"], l.restartErr = 0, nil
	if _, err := f.plane.Recover(callertest.APIContext()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if svc := getWeb(t, f); svc.State != StateRunning || svc.Unready != "" || svc.Grants[GrantName] == "" {
		t.Fatalf("service = %s (%q), unready %q, grants %v; want it restarted", svc.State, svc.Reason, svc.Unready, svc.Grants)
	}
}

// A restarted instance the registry refuses is registered by a later pass.
func TestPlane_ARefusedNameIsRegisteredByTheNextPass(t *testing.T) {
	f, l := newRestarting(t, validManifest())
	l.onRestart = func() { f.grants[GrantName].fail = errors.New("registry down") }
	if err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "liveness probe: exit 1"); !errors.Is(err, ErrGrant) {
		t.Fatalf("InstanceFailed = %v, want ErrGrant", err)
	}
	if svc := getWeb(t, f); svc.State != StateRunning || svc.Unready != unreadyUnregistered {
		t.Fatalf("service = %s, unready %q; want it running and unregistered", svc.State, svc.Unready)
	}
	f.grants[GrantName].fail = nil
	if _, err := f.plane.Recover(callertest.APIContext()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if svc := getWeb(t, f); svc.Unready != "" || svc.Grants[GrantName] == "" {
		t.Fatalf("unready %q, grants %v; want the name registered", svc.Unready, svc.Grants)
	}
}

// A lost sandbox replaces the instance on a plane whose roller replaces
// none.
func TestPlane_ALostSandboxReplacesTheInstance(t *testing.T) {
	f, l := newRestarting(t, validManifest())
	l.restartErr = ErrSandboxLost
	if err := f.plane.InstanceFailed(callertest.APIContext(), "acme", "web", "web", "liveness probe: exit 1"); err != nil {
		t.Fatalf("InstanceFailed: %v", err)
	}
	if calls := callsAfterDeploy(l); !slices.Equal(calls, []string{"restart web", "halt web", "launch web"}) {
		t.Fatalf("calls = %v, want the instance replaced", calls)
	}
	if svc := getWeb(t, f); svc.State != StateRunning || svc.Restarts != 1 || svc.Grants[GrantName] == "" {
		t.Fatalf("service = %s, restarts %d, grants %v", svc.State, svc.Restarts, svc.Grants)
	}
}

func TestPlane_InstanceFailedRefusals(t *testing.T) {
	haltErr := errors.New("engine down")
	for _, tc := range []struct {
		name      string
		container string
		slot      string
		policy    RestartPolicy
		edit      func(*testing.T, *fixture, *restartingLauncher)
		want      error
		state     State
	}{
		{name: "a container the service does not run", container: "other", want: ErrInvalidManifest, state: StateRunning},
		{name: "another slot", container: "web", slot: "b", want: ErrTransition, state: StateRunning},
		{name: "a stopped service", container: "web", want: ErrTransition, state: StateStopped,
			edit: func(t *testing.T, f *fixture, _ *restartingLauncher) {
				if _, err := f.plane.Stop(callertest.APIContext(), "acme", "web"); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "an engine that does not answer", container: "web", want: haltErr, state: StateRunning,
			edit: func(_ *testing.T, _ *fixture, l *restartingLauncher) { l.exitErr = haltErr }},
		{name: "a halt that fails", container: "web", policy: RestartNever, want: haltErr, state: StateRunning,
			edit: func(_ *testing.T, _ *fixture, l *restartingLauncher) { l.haltErr = haltErr }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := validManifest()
			m.RestartPolicy = tc.policy
			f, l := newRestarting(t, m)
			if tc.edit != nil {
				tc.edit(t, f, l)
			}
			err := f.plane.InstanceFailed(WithSlot(callertest.APIContext(), tc.slot), "acme", "web", tc.container, "")
			if !errors.Is(err, tc.want) {
				t.Fatalf("InstanceFailed = %v, want %v", err, tc.want)
			}
			if svc := getWeb(t, f); svc.State != tc.state || svc.Restarts != 0 {
				t.Fatalf("service = %s, restarts %d; want %s and none", svc.State, svc.Restarts, tc.state)
			}
		})
	}

	f, _ := newRestarting(t, validManifest())
	if err := f.plane.InstanceFailed(callertest.APIContext(), "other", "web", "web", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("InstanceFailed for another tenant = %v, want ErrNotFound", err)
	}
}
