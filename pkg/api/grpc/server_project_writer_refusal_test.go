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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// descriptorProjectStore returns a store that holds project alpha as a
// descriptor applied it, so every api write to the project is refused.
func descriptorProjectStore(t *testing.T) orchestration.ProjectStore {
	t.Helper()
	store := orchestration.NewInMemoryProjectStore()
	ctx := writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassDescriptor})
	require.NoError(t, store.Create(ctx, &orchestration.Project{
		ID: "p1", TenantID: "tenant-1", Name: "alpha", Description: "applied",
	}))
	return store
}

// storedDescriptorProject reads the project back and requires it to be as the
// descriptor applied it.
func storedDescriptorProject(t *testing.T, store orchestration.ProjectStore) *orchestration.Project {
	t.Helper()
	p, err := store.Get(context.Background(), "tenant-1", "p1")
	require.NoError(t, err)
	require.Equal(t, "applied", p.Description)
	require.Equal(t, writerclass.Record{Class: writerclass.ClassDescriptor}, p.Writer)
	require.Empty(t, p.Permissions.FleetNodeRoles)
	require.NotEqual(t, orchestration.ProvisioningStateDeleting, p.Provisioning.State)
	return p
}

// TestProjectServer_WriterRefusalIsAlreadyExists: the project verbs write as
// class api, so a write to a project a descriptor manages answers
// AlreadyExists, the code gRPC gives every conflict, and names the project and
// both classes. A refused delete re-stamps the update time; nothing else
// changes.
func TestProjectServer_WriterRefusalIsAlreadyExists(t *testing.T) {
	cases := []struct {
		name string
		call func(context.Context, *ProjectServer) error
		// settled is true where the refused call stamps a new update time.
		settled bool
	}{
		{"UpdateProject", func(ctx context.Context, srv *ProjectServer) error {
			_, err := srv.UpdateProject(ctx, &pb.UpdateProjectRequest{TenantId: "tenant-1", ProjectId: "p1", Description: "by api"})
			return err
		}, false},
		{"DeleteProject", func(ctx context.Context, srv *ProjectServer) error {
			_, err := srv.DeleteProject(ctx, &pb.DeleteProjectRequest{TenantId: "tenant-1", ProjectId: "p1"})
			return err
		}, true},
		{"GrantFleetNodeRole", func(ctx context.Context, srv *ProjectServer) error {
			_, err := srv.GrantFleetNodeRole(ctx, &pb.GrantFleetNodeRoleRequest{TenantId: "tenant-1", ProjectId: "p1", NodeId: "node-1", Role: "worker"})
			return err
		}, false},
		{"RevokeFleetNodeRole", func(ctx context.Context, srv *ProjectServer) error {
			_, err := srv.RevokeFleetNodeRole(ctx, &pb.RevokeFleetNodeRoleRequest{TenantId: "tenant-1", ProjectId: "p1", NodeId: "node-1"})
			return err
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := descriptorProjectStore(t)
			srv := newProjectServer(t, service.NewProjectService(store))
			before := storedDescriptorProject(t, store)

			err := tc.call(callerContext("tenant-1"), srv)

			require.Equal(t, codes.AlreadyExists, status.Code(err), "err: %v", err)
			for _, want := range []string{"alpha", "descriptor", "api"} {
				require.Contains(t, status.Convert(err).Message(), want)
			}
			after := storedDescriptorProject(t, store)
			if tc.settled {
				// A refused delete is settled: the store stamps the record so that a pending delete can never apply.
				require.True(t, after.UpdatedAt.After(before.UpdatedAt))
				after.UpdatedAt = before.UpdatedAt
			}
			require.Equal(t, before, after)
		})
	}
}
