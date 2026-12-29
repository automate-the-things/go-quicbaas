//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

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

// TestProjectREST_WriterRefusalIsAConflict: the project verbs write as class
// api, so a write to a project a descriptor manages answers 409 with the
// conflict code and names the project and both classes. A refused delete
// re-stamps the update time; nothing else changes.
func TestProjectREST_WriterRefusalIsAConflict(t *testing.T) {
	const (
		project    = "/projects/p1?tenant_id=tenant-1"
		permission = "/projects/p1/permissions/node-1?tenant_id=tenant-1"
	)
	cases := []struct {
		name, method, path, body string
		// settled is true where the refused call stamps a new update time.
		settled bool
	}{
		{"update", http.MethodPut, project, `{"description":"by api"}`, false},
		{"delete", http.MethodDelete, project, "", true},
		{"grant", http.MethodPut, permission, `{"role":"worker"}`, false},
		{"revoke", http.MethodDelete, permission, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := descriptorProjectStore(t)
			srv := newProjectTestServer(service.NewProjectService(store))
			r := chi.NewRouter()
			r.Put("/projects/{id}", srv.HandleUpdateProject)
			r.Delete("/projects/{id}", srv.HandleDeleteProject)
			r.Put("/projects/{id}/permissions/{node_id}", srv.HandleGrantFleetNodeRole)
			r.Delete("/projects/{id}/permissions/{node_id}", srv.HandleRevokeFleetNodeRole)
			before := storedDescriptorProject(t, store)

			code, raw := doStorageREST(t, r, tc.method, tc.path, tc.body)

			require.Equal(t, http.StatusConflict, code, "body: %s", raw)
			var body struct {
				Error     string `json:"error"`
				Code      string `json:"code"`
				Retryable bool   `json:"retryable"`
			}
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Equal(t, "conflict", body.Code)
			require.False(t, body.Retryable)
			for _, want := range []string{"alpha", "descriptor", "api"} {
				require.Contains(t, body.Error, want)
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
