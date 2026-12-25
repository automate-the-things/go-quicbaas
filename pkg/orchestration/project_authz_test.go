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

package orchestration_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// newScopedProject returns a Project with a non-empty FleetNodeRoles map.
func newScopedProject(id, tenantID string, roles map[string]orchestration.ProjectRole) *orchestration.Project {
	return &orchestration.Project{
		ID:       id,
		TenantID: tenantID,
		Name:     "test-project",
		Permissions: orchestration.ProjectPermissions{
			FleetNodeRoles: roles,
		},
	}
}

// seedStore creates a store seeded with the given project.
func seedStore(ctx context.Context, t *testing.T, project *orchestration.Project) orchestration.ProjectStore {
	t.Helper()
	store := orchestration.NewInMemoryProjectStore()
	if err := store.Create(asAPIWriter(ctx), project); err != nil {
		t.Fatalf("seedStore: %v", err)
	}
	return store
}

// ---------------------------------------------------------------------------
// RoleAtLeast
// ---------------------------------------------------------------------------

func TestRoleAtLeast_OrderCorrect(t *testing.T) {
	tests := []struct {
		actual   orchestration.ProjectRole
		required orchestration.ProjectRole
		want     bool
	}{
		{orchestration.ProjectRoleLead, orchestration.ProjectRoleLead, true},
		{orchestration.ProjectRoleLead, orchestration.ProjectRoleWorker, true},
		{orchestration.ProjectRoleLead, orchestration.ProjectRoleObserver, true},
		{orchestration.ProjectRoleLead, orchestration.ProjectRoleDenied, true},
		{orchestration.ProjectRoleWorker, orchestration.ProjectRoleLead, false},
		{orchestration.ProjectRoleWorker, orchestration.ProjectRoleWorker, true},
		{orchestration.ProjectRoleWorker, orchestration.ProjectRoleObserver, true},
		{orchestration.ProjectRoleObserver, orchestration.ProjectRoleWorker, false},
		{orchestration.ProjectRoleObserver, orchestration.ProjectRoleObserver, true},
		{orchestration.ProjectRoleDenied, orchestration.ProjectRoleObserver, false},
		{orchestration.ProjectRoleDenied, orchestration.ProjectRoleDenied, true},
	}
	for _, tt := range tests {
		got := orchestration.RoleAtLeast(tt.actual, tt.required)
		if got != tt.want {
			t.Errorf("RoleAtLeast(%q, %q) = %v, want %v", tt.actual, tt.required, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// ProjectAuthz.AuthorizeFleetNodeForTenant — happy paths
// ---------------------------------------------------------------------------

func TestProjectAuthz_WorkerCanClaimWorkerTask(t *testing.T) {
	ctx := context.Background()
	project := newScopedProject("proj-1", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-A": orchestration.ProjectRoleWorker,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-1", "agent-A", orchestration.ProjectRoleWorker)
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestProjectAuthz_LeadCanClaimLeadTask(t *testing.T) {
	ctx := context.Background()
	project := newScopedProject("proj-2", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-B": orchestration.ProjectRoleLead,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-2", "agent-B", orchestration.ProjectRoleLead)
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

// assertEmptyMatrixDenied checks err is a ProjectAccessDeniedError whose
// actual role is denied: an agent absent from the matrix holds no role.
func assertEmptyMatrixDenied(t *testing.T, err error, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: empty role matrix admitted the agent", label)
	}
	var denied *orchestration.ProjectAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("%s: expected ProjectAccessDeniedError, got %T: %v", label, err, err)
	}
	if denied.ActualRole != orchestration.ProjectRoleDenied {
		t.Errorf("%s: ActualRole = %q, want %q", label, denied.ActualRole, orchestration.ProjectRoleDenied)
	}
}

// TestProjectAuthz_EmptyMatrixDeniesEveryAgent pins owner ruling R10 (row
// #1658, D2): a project with no agent roles has no built-in default, so it
// refuses every agent at every role on both lookup paths.
func TestProjectAuthz_EmptyMatrixDeniesEveryAgent(t *testing.T) {
	ctx := context.Background()
	project := &orchestration.Project{
		ID:       "proj-3",
		TenantID: "tenant-1",
		Name:     "no-roles",
	}
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	for _, role := range []orchestration.ProjectRole{
		orchestration.ProjectRoleObserver,
		orchestration.ProjectRoleWorker,
		orchestration.ProjectRoleLead,
	} {
		err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-3", "agent-X", role)
		assertEmptyMatrixDenied(t, err, "AuthorizeFleetNodeForTenant "+string(role))
		// The by-project-ID path cannot read a project from the in-memory
		// store (it rejects an empty tenant), so it refuses before the
		// matrix; the point here is only that it never admits.
		if err := authz.AuthorizeFleetNode(ctx, "proj-3", "agent-X", role); err == nil {
			t.Fatalf("AuthorizeFleetNode %s: empty role matrix admitted the agent", role)
		}
	}
}

// TestProjectAuthz_EmptyMatrixThenBindingAdmits shows the only way in: an
// explicit per-project binding admits the agent up to its bound role.
func TestProjectAuthz_EmptyMatrixThenBindingAdmits(t *testing.T) {
	ctx := context.Background()
	project := &orchestration.Project{
		ID:       "proj-3b",
		TenantID: "tenant-1",
		Name:     "bound-later",
	}
	store := seedStore(ctx, t, project)
	authz := orchestration.NewProjectAuthz(store)

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-3b", "agent-X", orchestration.ProjectRoleWorker)
	assertEmptyMatrixDenied(t, err, "before binding")

	bound, err := store.Get(ctx, "tenant-1", "proj-3b")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	bound.Permissions.FleetNodeRoles = map[string]orchestration.ProjectRole{
		"agent-X": orchestration.ProjectRoleWorker,
	}
	if err := store.Update(asAPIWriter(ctx), bound); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-3b", "agent-X", orchestration.ProjectRoleWorker); err != nil {
		t.Fatalf("bound worker refused: %v", err)
	}
	err = authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-3b", "agent-X", orchestration.ProjectRoleLead)
	var denied *orchestration.ProjectAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("bound worker asking for lead: expected ProjectAccessDeniedError, got %T: %v", err, err)
	}
	if denied.ActualRole != orchestration.ProjectRoleWorker {
		t.Errorf("ActualRole = %q, want %q", denied.ActualRole, orchestration.ProjectRoleWorker)
	}
}

// TestProjectAuthz_MissingProjectRefused pins the fail-closed half of the
// contract: a project-scoped check whose project the store cannot produce is a
// refusal. Answering "allowed" there is what silently disabled the whole
// boundary once projects moved into a tenant-routed store (go-quicbaas#634).
func TestProjectAuthz_MissingProjectRefused(t *testing.T) {
	ctx := context.Background()
	store := orchestration.NewInMemoryProjectStore()
	authz := orchestration.NewProjectAuthz(store)

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "no-such-project", "agent-A", orchestration.ProjectRoleWorker)
	if err == nil {
		t.Fatal("expected a refusal for a project the store cannot produce, got nil")
	}
	if !errors.Is(err, orchestration.ErrProjectUnresolved) {
		t.Fatalf("expected ErrProjectUnresolved, got %T: %v", err, err)
	}
	var unresolved *orchestration.ProjectUnresolvedError
	if !errors.As(err, &unresolved) {
		t.Fatalf("expected *ProjectUnresolvedError, got %T", err)
	}
	if unresolved.TenantID != "tenant-1" || unresolved.ProjectID != "no-such-project" || unresolved.FleetNodeID != "agent-A" {
		t.Errorf("refusal names tenant=%q project=%q agent=%q, want tenant-1/no-such-project/agent-A",
			unresolved.TenantID, unresolved.ProjectID, unresolved.FleetNodeID)
	}
}

// ---------------------------------------------------------------------------
// ProjectAuthz.AuthorizeFleetNodeForTenant — denial paths
// ---------------------------------------------------------------------------

func TestProjectAuthz_DeniedRoleRejected(t *testing.T) {
	ctx := context.Background()
	project := newScopedProject("proj-4", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-C": orchestration.ProjectRoleDenied,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-4", "agent-C", orchestration.ProjectRoleObserver)
	if err == nil {
		t.Fatal("expected error for denied agent, got nil")
	}
	var denied *orchestration.ProjectAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected ProjectAccessDeniedError, got %T: %v", err, err)
	}
	if denied.ActualRole != orchestration.ProjectRoleDenied {
		t.Errorf("ActualRole = %q, want %q", denied.ActualRole, orchestration.ProjectRoleDenied)
	}
}

func TestProjectAuthz_AbsentAgentInScopedProjectRejected(t *testing.T) {
	ctx := context.Background()
	// Scoped project — only "agent-D" has a role; "agent-E" is not in the matrix.
	project := newScopedProject("proj-5", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-D": orchestration.ProjectRoleWorker,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-5", "agent-E", orchestration.ProjectRoleObserver)
	if err == nil {
		t.Fatal("expected error for absent agent, got nil")
	}
	var denied *orchestration.ProjectAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected ProjectAccessDeniedError, got %T", err)
	}
}

func TestProjectAuthz_WorkerCannotClaimLeadTask(t *testing.T) {
	ctx := context.Background()
	project := newScopedProject("proj-6", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-F": orchestration.ProjectRoleWorker,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-6", "agent-F", orchestration.ProjectRoleLead)
	if err == nil {
		t.Fatal("expected denial for worker claiming lead task, got nil")
	}
	var denied *orchestration.ProjectAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("expected ProjectAccessDeniedError, got %T", err)
	}
}

func TestProjectAuthz_ObserverCannotClaimWorkerTask(t *testing.T) {
	ctx := context.Background()
	project := newScopedProject("proj-7", "tenant-1", map[string]orchestration.ProjectRole{
		"agent-G": orchestration.ProjectRoleObserver,
	})
	authz := orchestration.NewProjectAuthz(seedStore(ctx, t, project))

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-7", "agent-G", orchestration.ProjectRoleWorker)
	if err == nil {
		t.Fatal("expected denial for observer claiming worker task, got nil")
	}
}

func TestProjectAuthz_InvalidRequiredRoleReturnsError(t *testing.T) {
	ctx := context.Background()
	store := orchestration.NewInMemoryProjectStore()
	authz := orchestration.NewProjectAuthz(store)

	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "proj-1", "agent-A", orchestration.ProjectRole("superuser"))
	if err == nil {
		t.Fatal("expected error for invalid role, got nil")
	}
	var invalid *orchestration.ProjectRoleInvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("expected ProjectRoleInvalidError, got %T", err)
	}
}

func TestProjectAuthz_EmptyProjectIDSkipsCheck(t *testing.T) {
	ctx := context.Background()
	store := orchestration.NewInMemoryProjectStore()
	authz := orchestration.NewProjectAuthz(store)

	// Empty projectID → legacy unscoped path → nil.
	err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", "", "agent-A", orchestration.ProjectRoleLead)
	if err != nil {
		t.Fatalf("empty projectID should be a no-op: %v", err)
	}
}

// TestProjectAuthz_EmptyAgentOnNamedProjectIsDenied: a project-scoped check
// that names no agent is refused, even on a project whose matrix is empty.
func TestProjectAuthz_EmptyAgentOnNamedProjectIsDenied(t *testing.T) {
	ctx := context.Background()
	store := orchestration.NewInMemoryProjectStore()
	projects := []*orchestration.Project{
		newScopedProject("proj-1", "tenant-1", map[string]orchestration.ProjectRole{
			"agent-A": orchestration.ProjectRoleWorker,
		}),
		newScopedProject("proj-2", "tenant-1", map[string]orchestration.ProjectRole{}),
	}
	projects[1].Name = "test-project-empty-matrix"
	for _, p := range projects {
		if err := store.Create(asAPIWriter(ctx), p); err != nil {
			t.Fatalf("create %s: %v", p.ID, err)
		}
	}
	authz := orchestration.NewProjectAuthz(store)

	for _, p := range projects {
		t.Run(p.ID, func(t *testing.T) {
			err := authz.AuthorizeFleetNodeForTenant(ctx, "tenant-1", p.ID, "", orchestration.ProjectRoleObserver)
			var denied *orchestration.ProjectAccessDeniedError
			if !errors.As(err, &denied) {
				t.Fatalf("expected *ProjectAccessDeniedError, got %T: %v", err, err)
			}
			if denied.ActualRole != orchestration.ProjectRoleDenied {
				t.Errorf("ActualRole = %q, want %q", denied.ActualRole, orchestration.ProjectRoleDenied)
			}
			if denied.ProjectID != p.ID {
				t.Errorf("ProjectID = %q, want %q", denied.ProjectID, p.ID)
			}
			if !errors.Is(err, orchestration.ErrProjectAccessDenied) {
				t.Errorf("errors.Is(err, ErrProjectAccessDenied) = false for %v", err)
			}
		})
	}
}
