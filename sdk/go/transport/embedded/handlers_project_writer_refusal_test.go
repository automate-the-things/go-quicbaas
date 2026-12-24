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

package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
	projectSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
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

// TestEmbeddedProject_WriterRefusalIsAlreadyExists: the project verbs write as
// class api, so a write to a project a descriptor manages reaches an in-process
// caller as CodeAlreadyExists, the code a gRPC caller reads, with the typed
// refusal in its chain. A refused delete re-stamps the update time; nothing else
// changes.
func TestEmbeddedProject_WriterRefusalIsAlreadyExists(t *testing.T) {
	cases := []struct {
		name string
		call func(context.Context, projectSDK.Client) error
		// settled is true where the refused call stamps a new update time.
		settled bool
	}{
		{"Update", func(ctx context.Context, c projectSDK.Client) error {
			_, err := c.Update(ctx, &projectSDK.UpdateProjectRequest{TenantID: "tenant-1", ProjectID: "p1", Description: "by api"})
			return err
		}, false},
		{"Delete", func(ctx context.Context, c projectSDK.Client) error {
			return c.Delete(ctx, "tenant-1", "p1")
		}, true},
		{"GrantFleetNodeRole", func(ctx context.Context, c projectSDK.Client) error {
			_, err := c.GrantFleetNodeRole(ctx, &projectSDK.GrantFleetNodeRoleRequest{TenantID: "tenant-1", ProjectID: "p1", FleetNodeID: "node-1", Role: "worker"})
			return err
		}, false},
		{"RevokeFleetNodeRole", func(ctx context.Context, c projectSDK.Client) error {
			_, err := c.RevokeFleetNodeRole(ctx, &projectSDK.RevokeFleetNodeRoleRequest{TenantID: "tenant-1", ProjectID: "p1", FleetNodeID: "node-1"})
			return err
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := descriptorProjectStore(t)
			svc := service.NewProjectService(store)
			facade := mocks.NewMockQuicBaaS()
			facade.ProjectServiceFunc = func() service.ProjectService { return svc }
			tr, err := New(facade)
			require.NoError(t, err)
			before := storedDescriptorProject(t, store)

			err = tc.call(context.Background(), projectSDK.NewClient(tr))

			require.Error(t, err)
			require.Equal(t, sdkerrors.CodeAlreadyExists, sdkerrors.Code(err), "err: %v", err)
			var refused *writerclass.RefusedError
			require.True(t, errors.As(err, &refused), "%v lost its type", err)
			require.Equal(t, "alpha", refused.Name)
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
