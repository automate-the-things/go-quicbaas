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

package service

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantReads is a tenant manager that answers GetTenant with err and records
// the tenant each read is bound to.
type tenantReads struct {
	iam.TenantManager

	err   error
	bound []string
}

func (r *tenantReads) GetTenant(ctx context.Context, id string) (*iam.Tenant, error) {
	bound, _ := tenantctx.Lookup(ctx)
	r.bound = append(r.bound, bound)
	if r.err != nil {
		return nil, r.err
	}
	return &iam.Tenant{ID: id}, nil
}

// createCounter counts the projects written to the store.
type createCounter struct {
	orchestration.ProjectStore

	creates int
}

func (s *createCounter) Create(ctx context.Context, p *orchestration.Project) error {
	s.creates++
	return s.ProjectStore.Create(ctx, p)
}

// createManagedProject creates a project with a managed workspace in tenantID
// on a service whose IAM components hold tenants. It returns the number of
// projects stored and of entries under the workspace root.
func createManagedProject(t *testing.T, tenants iam.TenantManager, tenantID string) (stored, workspaces int, err error) {
	t.Helper()
	store := &createCounter{ProjectStore: orchestration.NewInMemoryProjectStore()}
	root := t.TempDir()
	manager, err := orchestration.NewWorkspaceManager(root)
	require.NoError(t, err)
	provisioner, err := NewProjectWorkspaceProvisioner(ProjectWorkspaceProvisionerConfig{Workspaces: manager, Store: store})
	require.NoError(t, err)
	before, err := os.ReadDir(root)
	require.NoError(t, err)

	projects := NewProjectService(store).(*projectServiceImpl)
	projects.SetWorkspaceProvisioner(provisioner)
	svc := &quicBaaS{projectService: projects}
	svc.SetIAMProvider(&mockIAMComponents{tenantManager: tenants})

	_, createErr := projects.CreateProject(context.Background(), &CreateProjectRequest{
		TenantID: tenantID, Name: "api", WorkspaceManaged: true,
	})
	after, err := os.ReadDir(root)
	require.NoError(t, err)
	return store.creates, len(after) - len(before), createErr
}

// TestCreateProject_RefusesAnUnfinishedTenant: a tenant whose creation has not
// finished may be rolled back, so nothing is made in it. The refusal is the
// tenant manager's own error, read in the system namespace.
func TestCreateProject_RefusesAnUnfinishedTenant(t *testing.T) {
	refusal := &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.GetTenant", Err: &iam.TenantUnfinishedError{TenantID: "acme"}}
	reads := &tenantReads{err: refusal}

	stored, workspaces, err := createManagedProject(t, reads, "acme")

	require.Same(t, refusal, err)
	require.Zero(t, stored)
	require.Zero(t, workspaces)
	require.Equal(t, []string{qrdbsdk.SystemTenantID}, reads.bound)
}

// TestCreateProject_ReturnsATenantReadFailure: a tenant that cannot be read is
// not known to be finished, so nothing is made in it.
func TestCreateProject_ReturnsATenantReadFailure(t *testing.T) {
	down := errors.New("tenant catalog unavailable")

	stored, workspaces, err := createManagedProject(t, &tenantReads{err: down}, "acme")

	require.ErrorIs(t, err, down)
	require.Zero(t, stored)
	require.Zero(t, workspaces)
}

func TestCreateProject_AcceptsATenantThatIsNotUnfinished(t *testing.T) {
	unfinished := &iam.TenantUnfinishedError{TenantID: qrdbsdk.SystemTenantID}
	tests := []struct {
		name     string
		tenantID string
		tenants  iam.TenantManager
	}{
		{"finished", "acme", &tenantReads{}},
		{"native directory only", "acme", &tenantReads{err: iam.NewTenantNotFoundError("acme")}},
		{"an ID IAM refuses", "acme", &tenantReads{err: dberrors.InvalidInput("iam.GetTenant", "malformed")}},
		{"system tenant", qrdbsdk.SystemTenantID, &tenantReads{err: unfinished}},
		{"no tenant manager", "acme", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored, workspaces, err := createManagedProject(t, tt.tenants, tt.tenantID)
			require.NoError(t, err)
			require.Equal(t, 1, stored)
			require.Equal(t, 1, workspaces)
		})
	}
}
