// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// lookupPolicies implements TenantPolicyLookup; its legacy provider methods
// panic, so a test passing with it proves the orchestrator asked the lookup.
type lookupPolicies struct {
	sandbox    *sandboxpolicy.SandboxPolicy
	trust      *container.TrustPolicy
	sandboxErr error
	trustErr   error
}

func (l *lookupPolicies) LookupSandboxPolicy(context.Context, string) (*sandboxpolicy.SandboxPolicy, error) {
	return l.sandbox, l.sandboxErr
}

func (l *lookupPolicies) LookupTrustPolicy(context.Context, string) (*container.TrustPolicy, error) {
	return l.trust, l.trustErr
}

// networkLookupPolicies adds the sandbox-network decision to lookupPolicies.
type networkLookupPolicies struct {
	lookupPolicies
	decision  *SandboxNetworkDecision
	err       error
	gotTenant string
	gotNet    container.SandboxNetwork
}

func (l *networkLookupPolicies) DecideSandboxNetwork(_ context.Context, tenantID string, effective container.SandboxNetwork, _ string) (*SandboxNetworkDecision, error) {
	l.gotTenant, l.gotNet = tenantID, effective
	return l.decision, l.err
}

func (l *lookupPolicies) SandboxPolicy(string) *sandboxpolicy.SandboxPolicy {
	panic("legacy provider method called")
}

func (l *lookupPolicies) TrustPolicy(string) *container.TrustPolicy {
	panic("legacy provider method called")
}

func TestSpawnSession_TenantPolicyLookupTightensTrust(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
	pinned := container.TrustPolicyPinned
	impl.SetTenantPolicyProvider(&lookupPolicies{trust: &pinned})

	if _, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{
		Backend: "mock",
	}); err != nil {
		t.Fatalf("SpawnSession error: %v", err)
	}
	if got := (*spawns)[0].TrustLevel; got != container.TrustLevelPinned {
		t.Fatalf("backend TrustLevel = %s, want the tenant floor %s", got, container.TrustLevelPinned)
	}
}

func TestSpawnSession_TenantPolicyLookupTrustErrorRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
	sentinel := errors.New("store unavailable")
	impl.SetTenantPolicyProvider(&lookupPolicies{trustErr: sentinel})

	_, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{
		Backend: "mock",
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("SpawnSession error = %v, want the lookup error", err)
	}
	if len(*spawns) != 0 {
		t.Fatalf("backend spawned %d sessions, want none", len(*spawns))
	}
}

func TestSpawnSession_TenantSandboxNetworkPolicyDeniesRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
	policies := &networkLookupPolicies{decision: &SandboxNetworkDecision{Reason: "bridge is not listed"}}
	impl.SetTenantPolicyProvider(policies)

	ctx := ContextWithTenant(context.Background(), "acme")
	_, err := svc.SpawnSession(ctx, &SpawnSessionRequest{Backend: "mock", SandboxMode: sandboxpolicy.SandboxModeRequired})
	var denied *TenantSandboxNetworkDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("SpawnSession error = %v, want *TenantSandboxNetworkDeniedError", err)
	}
	if !IsPolicyDenial(err) {
		t.Fatalf("SpawnSession error %v is not classified as a policy denial", err)
	}
	if denied.Network != container.SandboxNetworkDefault {
		t.Fatalf("denied network = %s, want the operator's %s", denied.Network, container.SandboxNetworkDefault)
	}
	if policies.gotTenant != "acme" || policies.gotNet != container.SandboxNetworkDefault {
		t.Fatalf("lookup asked for %q/%s, want acme/%s", policies.gotTenant, policies.gotNet, container.SandboxNetworkDefault)
	}
	if len(*spawns) != 0 {
		t.Fatalf("backend spawned %d sessions, want none", len(*spawns))
	}
}

func TestSpawnSession_TenantSandboxNetworkPolicyErrorRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
	sentinel := errors.New("store unavailable")
	impl.SetTenantPolicyProvider(&networkLookupPolicies{err: sentinel})

	_, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{Backend: "mock", SandboxMode: sandboxpolicy.SandboxModeRequired})
	if !errors.Is(err, sentinel) {
		t.Fatalf("SpawnSession error = %v, want the lookup error", err)
	}
	if IsPolicyDenial(err) {
		t.Fatalf("SpawnSession error %v is classified as a policy denial; an unreadable policy is not a decision", err)
	}
	if len(*spawns) != 0 {
		t.Fatalf("backend spawned %d sessions, want none", len(*spawns))
	}
}

func TestSpawnSession_TenantSandboxNetworkPolicyAllowsOrDefers(t *testing.T) {
	t.Parallel()

	for name, decision := range map[string]*SandboxNetworkDecision{
		"allowed":   {Allow: true, Reason: "bridge is listed"},
		"no policy": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
			svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
			impl.SetTenantPolicyProvider(&networkLookupPolicies{decision: decision})

			if _, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{Backend: "mock"}); err != nil {
				t.Fatalf("SpawnSession error: %v", err)
			}
			if len(*spawns) != 1 {
				t.Fatalf("backend spawned %d sessions, want 1", len(*spawns))
			}
		})
	}
}

func TestSpawnSession_TenantPolicyLookupSandboxErrorRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, container.TrustPolicyOptIn, runtime)
	sentinel := errors.New("store unavailable")
	impl.SetTenantPolicyProvider(&lookupPolicies{sandboxErr: sentinel})

	_, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{
		Backend: "mock",
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("SpawnSession error = %v, want the lookup error", err)
	}
	if len(*spawns) != 0 {
		t.Fatalf("backend spawned %d sessions, want none", len(*spawns))
	}
}

// noHostNetworkPolicies allows every sandbox network but the host's.
type noHostNetworkPolicies struct{ lookupPolicies }

func (*noHostNetworkPolicies) DecideSandboxNetwork(_ context.Context, _ string, effective container.SandboxNetwork, _ string) (*SandboxNetworkDecision, error) {
	return &SandboxNetworkDecision{Allow: effective != container.SandboxNetworkHost, Reason: "every network but host is listed"}, nil
}

// TestSpawnSession_ReplacementNodeNetworkIsDecidedAgain pins that a spawn
// whose instance was retired before it was sent is authorized on the
// replacement's sandbox network, not on the one the retired instance reported.
func TestSpawnSession_ReplacementNodeNetworkIsDecidedAgain(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		replacement container.SandboxNetwork
		denied      bool
		wantSpawns  int32
	}{
		"replacement on the host network": {replacement: container.SandboxNetworkHost, denied: true},
		"replacement on the same network": {replacement: container.SandboxNetworkDefault, wantSpawns: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			oldDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
			newDaemon := startBufconnDaemon(t, &fakeDaemonServer{})
			impl, resolver := newRetiringService(t)
			impl.SetTenantPolicyProvider(&noHostNetworkPolicies{})
			resolver.arm(t, oldDaemon, newDaemon)
			reportSandboxNetwork(resolver.current.Load(), container.SandboxNetworkDefault)
			reportSandboxNetwork(resolver.next.Load(), tc.replacement)

			ctx := ContextWithTenant(context.Background(), "tenant-a")
			_, err := impl.SpawnSession(ctx, &SpawnSessionRequest{Backend: "claude", SandboxMode: sandboxpolicy.SandboxModeRequired})
			if tc.denied {
				var denied *TenantSandboxNetworkDeniedError
				if !errors.As(err, &denied) {
					t.Errorf("SpawnSession error = %v, want *TenantSandboxNetworkDeniedError", err)
				} else if denied.Network != tc.replacement {
					t.Errorf("denied network = %s, want the replacement's %s", denied.Network, tc.replacement)
				}
			} else if err != nil {
				t.Errorf("SpawnSession: %v", err)
			}
			if got := newDaemon.svc.spawnCalls.Load(); got != tc.wantSpawns {
				t.Errorf("the replacement's daemon received %d spawns, want %d", got, tc.wantSpawns)
			}
			if got := oldDaemon.svc.spawnCalls.Load(); got != 0 {
				t.Errorf("the retired instance's daemon received %d spawns, want none", got)
			}
		})
	}
}

// reportSandboxNetwork makes b's node report network at registration.
func reportSandboxNetwork(b *RemoteACPBackend, network container.SandboxNetwork) {
	if b.registration.Metadata == nil {
		b.registration.Metadata = map[string]string{}
	}
	b.registration.Metadata[FleetNodeSandboxNetworkMetadataKey] = string(network)
}
