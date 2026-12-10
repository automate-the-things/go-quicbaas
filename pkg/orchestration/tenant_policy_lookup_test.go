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
)

// lookupPolicies implements TenantPolicyLookup; its legacy provider methods
// panic, so a test passing with it proves the orchestrator asked the lookup.
type lookupPolicies struct {
	sandbox    *SandboxPolicy
	trust      *TrustPolicy
	sandboxErr error
	trustErr   error
}

func (l *lookupPolicies) LookupSandboxPolicy(context.Context, string) (*SandboxPolicy, error) {
	return l.sandbox, l.sandboxErr
}

func (l *lookupPolicies) LookupTrustPolicy(context.Context, string) (*TrustPolicy, error) {
	return l.trust, l.trustErr
}

func (l *lookupPolicies) SandboxPolicy(string) *SandboxPolicy {
	panic("legacy provider method called")
}

func (l *lookupPolicies) TrustPolicy(string) *TrustPolicy {
	panic("legacy provider method called")
}

func TestSpawnSession_TenantPolicyLookupTightensTrust(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, TrustPolicyOptIn, runtime)
	pinned := TrustPolicyPinned
	impl.SetTenantPolicyProvider(&lookupPolicies{trust: &pinned})

	if _, err := svc.SpawnSession(context.Background(), &SpawnSessionRequest{
		Backend: "mock",
	}); err != nil {
		t.Fatalf("SpawnSession error: %v", err)
	}
	if got := (*spawns)[0].TrustLevel; got != TrustLevelPinned {
		t.Fatalf("backend TrustLevel = %s, want the tenant floor %s", got, TrustLevelPinned)
	}
}

func TestSpawnSession_TenantPolicyLookupTrustErrorRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, TrustPolicyOptIn, runtime)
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

func TestSpawnSession_TenantPolicyLookupSandboxErrorRefuses(t *testing.T) {
	t.Parallel()

	runtime := &pinningContainerRuntime{mockContainerRuntime: &mockContainerRuntime{available: true}}
	svc, impl, spawns := newTrustHarness(t, TrustPolicyOptIn, runtime)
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
