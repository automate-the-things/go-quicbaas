// Copyright (c) 2026 Jeremy Hahn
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

package orchestration

import (
	"context"
	"errors"
	"testing"

	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
	networkpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/network"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
)

// TestPromptSession_ResumeAppliesTenantNetworkPolicy pins that a resumed
// session's replacement agent is launched only on a network the tenant's
// signed sandbox-network policy admits, as a spawn's is.
// recordContainerSandbox marks a session's durable record as launched in a
// container, working in a host directory the daemon's mount policy admits:
// the sandbox-network decision governs only a launch that starts one, and the
// harnesses' backends run without a container runtime.
func recordContainerSandbox(t *testing.T, svc *agentServiceImpl, tenantID, sessionID string) {
	t.Helper()
	root := t.TempDir()
	svc.SetMountPolicy(&mountpolicy.MountPolicy{AllowedRoots: []string{root}})
	ctx := context.Background()
	record, err := svc.store.GetSession(ctx, tenantID, sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	record.SandboxMode = sandboxpolicy.SandboxModeRequired
	record.WorkDir = root
	if err := svc.store.PutSession(ctx, record); err != nil {
		t.Fatalf("PutSession: %v", err)
	}
}

func TestPromptSession_ResumeAppliesTenantNetworkPolicy(t *testing.T) {
	t.Parallel()

	first := newResumeHarness(t, nil)
	sessionID := first.spawnAndConverse(t, "tenant-a", "/work/repo", true)
	recordContainerSandbox(t, first.service, "tenant-a", sessionID)

	second := first.restart(t)
	second.service.SetMountPolicy(first.service.mountPolicy)
	policies := &networkLookupPolicies{decision: &SandboxNetworkDecision{Reason: "the default network is not kept"}}
	second.service.SetTenantPolicyProvider(policies)

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	_, err := second.service.PromptSession(ctx, &PromptSessionRequest{SessionID: sessionID, Prompt: "again"})
	var denied *TenantSandboxNetworkDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("PromptSession error = %v, want *TenantSandboxNetworkDeniedError", err)
	}
	if policies.gotTenant != "tenant-a" {
		t.Fatalf("network policy asked for tenant %q, want tenant-a", policies.gotTenant)
	}
	if len(second.backend.resumeCalls) != 0 {
		t.Fatalf("Resume called %d times, want none after the refusal", len(second.backend.resumeCalls))
	}
}

// TestPromptSession_ResumeAppliesTenantMountPolicy pins that a resumed
// session's host mounts are authorized again against the tenant's signed mount
// policy before the replacement agent is launched with them.
func TestPromptSession_ResumeAppliesTenantMountPolicy(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	daemon := &mountpolicy.MountPolicy{AllowedRoots: []string{root}}
	mounts := []container.ContainerMount{{Source: root, Target: "/data", ReadOnly: true}}

	first := newResumeHarness(t, nil)
	first.service.SetMountPolicy(daemon)
	ctx := ContextWithTenant(context.Background(), "tenant-a")
	spawn, err := first.service.SpawnSession(ctx, &SpawnSessionRequest{
		Backend:      "mock",
		WorkDir:      "/work/repo",
		SystemPrompt: "you are a careful engineer",
		Persistent:   true,
		ExtraMounts:  mounts,
	})
	if err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	if _, err := first.service.PromptSession(ctx, &PromptSessionRequest{SessionID: spawn.SessionID, Prompt: "hello"}); err != nil {
		t.Fatalf("PromptSession: %v", err)
	}

	second := first.restart(t)
	second.service.SetMountPolicy(daemon)
	policies := &mountLookupPolicies{decision: &MountDecision{Reason: "the root is not kept"}}
	second.service.SetTenantPolicyProvider(policies)

	_, err = second.service.PromptSession(ctx, &PromptSessionRequest{SessionID: spawn.SessionID, Prompt: "again"})
	var denied *TenantMountDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("PromptSession error = %v, want *TenantMountDeniedError", err)
	}
	if denied.Field != MountFieldExtraMounts {
		t.Fatalf("denied field = %q, want %q", denied.Field, MountFieldExtraMounts)
	}
	if len(second.backend.resumeCalls) != 0 {
		t.Fatalf("Resume called %d times, want none after the refusal", len(second.backend.resumeCalls))
	}
}

// TestRotateSessionAccount_ResumeAppliesTenantNetworkPolicy pins that account
// rotation's relaunch is authorized against the tenant's current signed
// policies before the old session is closed: a network the tenant has stopped
// admitting refuses the rotation and the session keeps serving.
func TestRotateSessionAccount_ResumeAppliesTenantNetworkPolicy(t *testing.T) {
	backend := &poolResumeBackend{autoPick: "acct-a"}
	h := newRotationHarness(t, backend)
	ctx := ContextWithTenant(context.Background(), "tenant-a")

	sessionID := spawnRotatableSession(t, h, ctx, nil)
	if _, err := h.service.PromptSession(ctx, &PromptSessionRequest{SessionID: sessionID, Prompt: "hi"}); err != nil {
		t.Fatalf("PromptSession: %v", err)
	}
	recordContainerSandbox(t, h.service, "tenant-a", sessionID)
	backend.setAutoPick("acct-b")
	policies := &networkLookupPolicies{decision: &SandboxNetworkDecision{Reason: "the default network is not kept"}}
	h.service.SetTenantPolicyProvider(policies)

	_, err := h.service.RotateSessionAccount(ctx, &RotateSessionAccountRequest{SessionID: sessionID, Reason: "usage limit reached"})
	var denied *TenantSandboxNetworkDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("RotateSessionAccount error = %v, want *TenantSandboxNetworkDeniedError", err)
	}
	if policies.gotTenant != "tenant-a" {
		t.Fatalf("network policy asked for tenant %q, want tenant-a", policies.gotTenant)
	}
	backend.mu.Lock()
	resumes := len(backend.resumeCalls)
	live := len(backend.live)
	backend.mu.Unlock()
	if resumes != 0 {
		t.Fatalf("Resume called %d times, want none after the refusal", resumes)
	}
	if live != 1 {
		t.Fatalf("live sessions = %d, want 1: a refused rotation must not close the session", live)
	}
}

// TestAuthorizeSandboxLaunch_NoSandboxSkipsTenantNetwork pins that the
// tenant's sandbox-network decision applies only to a launch that starts a
// container, while a request for host networking is refused in every mode.
func TestAuthorizeSandboxLaunch_NoSandboxSkipsTenantNetwork(t *testing.T) {
	t.Parallel()

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	deny := func() (*agentServiceImpl, *networkLookupPolicies) {
		policies := &networkLookupPolicies{decision: &SandboxNetworkDecision{Reason: "the bridge is not kept"}}
		svc := &agentServiceImpl{}
		svc.tenantPolicies = policies
		return svc, policies
	}

	svc, policies := deny()
	if _, err := svc.authorizeSandboxLaunch(ctx, nil, sandboxLaunch{mode: sandboxpolicy.SandboxModeNone}); err != nil {
		t.Fatalf("SandboxModeNone launch: %v, want no network decision", err)
	}
	if policies.gotTenant != "" {
		t.Fatalf("network policy asked for tenant %q on a launch with no container", policies.gotTenant)
	}

	svc, _ = deny()
	_, err := svc.authorizeSandboxLaunch(ctx, nil, sandboxLaunch{mode: sandboxpolicy.SandboxModeNone, requestedNetwork: "host"})
	var hostRefused *networkpolicy.SandboxNetworkNotAllowedError
	if !errors.As(err, &hostRefused) {
		t.Fatalf("SandboxModeNone host request error = %v, want *networkpolicy.SandboxNetworkNotAllowedError", err)
	}

	svc, policies = deny()
	_, err = svc.authorizeSandboxLaunch(ctx, nil, sandboxLaunch{mode: sandboxpolicy.SandboxModeRequired})
	var denied *TenantSandboxNetworkDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("SandboxModeRequired launch error = %v, want *TenantSandboxNetworkDeniedError", err)
	}
	if policies.gotTenant != "tenant-a" {
		t.Fatalf("network policy asked for tenant %q, want tenant-a", policies.gotTenant)
	}
}

// TestAuthorizeSandboxLaunch_FleetSpawnDecidesTheLaunchNodeNetwork pins that a
// fleet spawn's network is decided on the network its launch node reports, not
// the control plane's default: a node running host networking is decided as
// host, and a node that reports nothing is decided as the widest network.
func TestAuthorizeSandboxLaunch_FleetSpawnDecidesTheLaunchNodeNetwork(t *testing.T) {
	t.Parallel()

	ctx := ContextWithTenant(context.Background(), "tenant-a")
	for name, tc := range map[string]struct {
		metadata map[string]string
		want     container.SandboxNetwork
	}{
		"host node":       {map[string]string{FleetNodeSandboxNetworkMetadataKey: "host"}, container.SandboxNetworkHost},
		"named network":   {map[string]string{FleetNodeSandboxNetworkMetadataKey: "agents"}, container.SandboxNetwork("agents")},
		"unreported":      {nil, container.SandboxNetworkHost},
		"invalid network": {map[string]string{FleetNodeSandboxNetworkMetadataKey: "no such/net"}, container.SandboxNetworkHost},
	} {
		policies := &networkLookupPolicies{decision: &SandboxNetworkDecision{Reason: "only bridge is kept"}}
		svc := &agentServiceImpl{}
		svc.tenantPolicies = policies
		backend := &RemoteACPBackend{registration: &fleetregistry.FleetNode{ID: "agent-01", Metadata: tc.metadata}}

		_, err := svc.authorizeSandboxLaunch(ctx, backend, sandboxLaunch{mode: sandboxpolicy.SandboxModeRequired})
		var denied *TenantSandboxNetworkDeniedError
		if !errors.As(err, &denied) {
			t.Fatalf("%s: error = %v, want *TenantSandboxNetworkDeniedError", name, err)
		}
		if policies.gotNet != tc.want || denied.Network != tc.want {
			t.Fatalf("%s: decided network %s (denied %s), want %s", name, policies.gotNet, denied.Network, tc.want)
		}
	}
}
