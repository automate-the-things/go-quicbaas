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
)

// TestPromptSession_ResumeAppliesTenantNetworkPolicy pins that a resumed
// session's replacement agent is launched only on a network the tenant's
// signed sandbox-network policy admits, as a spawn's is.
func TestPromptSession_ResumeAppliesTenantNetworkPolicy(t *testing.T) {
	t.Parallel()

	first := newResumeHarness(t, nil)
	sessionID := first.spawnAndConverse(t, "tenant-a", "/work/repo", true)

	second := first.restart(t)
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
	daemon := &MountPolicy{AllowedRoots: []string{root}}
	mounts := []ContainerMount{{Source: root, Target: "/data", ReadOnly: true}}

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
