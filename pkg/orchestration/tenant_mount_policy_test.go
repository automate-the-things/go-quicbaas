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

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	mountpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/mount"
)

// mountLookupPolicies adds the mount decision to lookupPolicies and records
// what the orchestrator asked.
type mountLookupPolicies struct {
	lookupPolicies
	decision  *MountDecision
	err       error
	fields    []string
	gotTenant string
	gotDaemon *mountpolicy.MountPolicy
}

func (l *mountLookupPolicies) DecideMounts(_ context.Context, tenantID string, daemon *mountpolicy.MountPolicy, _ string, field string, _ []container.ContainerMount) (*MountDecision, error) {
	l.fields = append(l.fields, field)
	l.gotTenant, l.gotDaemon = tenantID, daemon
	return l.decision, l.err
}

func sandboxedWorkspaceSpawn(h spawnMountHarness) *SpawnSessionRequest {
	return &SpawnSessionRequest{
		Backend:        "mock",
		Sandboxed:      true,
		ContainerImage: "ghcr.io/example/agent:v1",
		WorkDir:        h.workspacePath(),
	}
}

func TestSpawnSession_TenantMountPolicyDeniesRefuses(t *testing.T) {
	t.Parallel()

	h := newSpawnMountHarness(t)
	policies := &mountLookupPolicies{decision: &MountDecision{Reason: "the projects root is not kept"}}
	h.svc.(*agentServiceImpl).SetTenantPolicyProvider(policies)

	_, err := h.svc.SpawnSession(h.ctx(), sandboxedWorkspaceSpawn(h))
	var denied *TenantMountDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("SpawnSession error = %v, want *TenantMountDeniedError", err)
	}
	if !IsPolicyDenial(err) {
		t.Fatalf("SpawnSession error %v is not classified as a policy denial", err)
	}
	if denied.Field != MountFieldWorkDir {
		t.Fatalf("denied field = %q, want %q", denied.Field, MountFieldWorkDir)
	}
	if policies.gotTenant != h.tenant || policies.gotDaemon == nil {
		t.Fatalf("lookup asked for tenant %q with daemon policy %v, want %q and the daemon's", policies.gotTenant, policies.gotDaemon, h.tenant)
	}
	h.assertNoSideEffects(t)
}

// TestSpawnSession_DaemonMountPolicyDecidesFirst pins the order: a mount the
// operator's policy refuses is refused with its own error, and the tenant
// policy is not asked, since it can only narrow.
func TestSpawnSession_DaemonMountPolicyDecidesFirst(t *testing.T) {
	t.Parallel()

	h := newSpawnMountHarness(t)
	policies := &mountLookupPolicies{decision: &MountDecision{Allow: true}}
	h.svc.(*agentServiceImpl).SetTenantPolicyProvider(policies)

	req := sandboxedWorkspaceSpawn(h)
	req.WorkDir = "/etc"
	_, err := h.svc.SpawnSession(h.ctx(), req)
	var denied *mountpolicy.MountNotAllowedError
	if !errors.As(err, &denied) {
		t.Fatalf("SpawnSession error = %v, want *mountpolicy.MountNotAllowedError", err)
	}
	if len(policies.fields) != 0 {
		t.Fatalf("tenant mount policy asked for %v, want no question", policies.fields)
	}
	h.assertNoSideEffects(t)
}

func TestSpawnSession_TenantMountPolicyErrorRefuses(t *testing.T) {
	t.Parallel()

	h := newSpawnMountHarness(t)
	sentinel := errors.New("store unavailable")
	h.svc.(*agentServiceImpl).SetTenantPolicyProvider(&mountLookupPolicies{err: sentinel})

	_, err := h.svc.SpawnSession(h.ctx(), sandboxedWorkspaceSpawn(h))
	if !errors.Is(err, sentinel) {
		t.Fatalf("SpawnSession error = %v, want the lookup error", err)
	}
	if IsPolicyDenial(err) {
		t.Fatalf("SpawnSession error %v is classified as a policy denial; an unreadable policy is not a decision", err)
	}
	h.assertNoSideEffects(t)
}

func TestSpawnSession_TenantMountPolicyAllowsOrDefers(t *testing.T) {
	t.Parallel()

	for name, decision := range map[string]*MountDecision{
		"allowed":   {Allow: true, Reason: "1 mount(s) authorized"},
		"no policy": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newSpawnMountHarness(t)
			policies := &mountLookupPolicies{decision: decision}
			h.svc.(*agentServiceImpl).SetTenantPolicyProvider(policies)

			if _, err := h.svc.SpawnSession(h.ctx(), sandboxedWorkspaceSpawn(h)); err != nil {
				t.Fatalf("SpawnSession error: %v", err)
			}
			if len(h.runtime.runCalls) != 1 {
				t.Fatalf("container runtime run calls = %d, want 1", len(h.runtime.runCalls))
			}
			if len(policies.fields) != 1 || policies.fields[0] != MountFieldWorkDir {
				t.Fatalf("tenant mount policy asked for %v, want [%s]", policies.fields, MountFieldWorkDir)
			}
		})
	}
}
