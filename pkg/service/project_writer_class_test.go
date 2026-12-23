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
	stderrors "errors"
	"testing"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// TestProjectService_VerbsWriteAsAPI: a project the create verb stores
// records class api, and the read verbs give the record back.
func TestProjectService_VerbsWriteAsAPI(t *testing.T) {
	store := orchestration.NewInMemoryProjectStore()
	svc := NewProjectService(store)
	ctx := context.Background()

	created, err := svc.CreateProject(ctx, &CreateProjectRequest{TenantID: "tenant-1", Name: "alpha"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	api := writerclass.Record{Class: writerclass.ClassAPI}
	if created.Project.Writer != api {
		t.Fatalf("created writer = %+v, want api", created.Project.Writer)
	}
	got, err := svc.GetProject(ctx, &GetProjectRequest{TenantID: "tenant-1", ProjectID: created.Project.ID})
	if err != nil || got.Project.Writer != api {
		t.Fatalf("GetProject writer = %+v (%v), want api", got, err)
	}
	if _, err := svc.UpdateProject(ctx, &UpdateProjectRequest{TenantID: "tenant-1", ProjectID: created.Project.ID, Description: "by api"}); err != nil {
		t.Fatalf("UpdateProject of an api project: %v", err)
	}
	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: "tenant-1", ProjectID: created.Project.ID}); err != nil {
		t.Fatalf("DeleteProject of an api project: %v", err)
	}
}

// TestProjectService_RefusesAProjectAnotherClassManages: the project verbs
// write as class api, so an update, a fleet-node grant or a delete of a
// project a descriptor applied is the typed refusal, a conflict, and the
// project is left as it was.
func TestProjectService_RefusesAProjectAnotherClassManages(t *testing.T) {
	store := orchestration.NewInMemoryProjectStore()
	svc := NewProjectService(store)
	descriptor := writerclass.Record{Class: writerclass.ClassDescriptor}
	p := &orchestration.Project{ID: "p1", TenantID: "tenant-1", Name: "alpha", Description: "applied"}
	if err := store.Create(writerclass.WithWriter(context.Background(), descriptor), p); err != nil {
		t.Fatalf("Create as descriptor: %v", err)
	}
	ctx := context.Background()

	verbs := map[string]func() error{
		"update": func() error {
			_, err := svc.UpdateProject(ctx, &UpdateProjectRequest{TenantID: "tenant-1", ProjectID: "p1", Description: "by api"})
			return err
		},
		"grant": func() error {
			_, err := svc.GrantFleetNodeRole(ctx, &GrantFleetNodeRoleRequest{TenantID: "tenant-1", ProjectID: "p1", FleetNodeID: "node-1", Role: orchestration.ProjectRoleWorker})
			return err
		},
		"delete": func() error {
			_, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: "tenant-1", ProjectID: "p1"})
			return err
		},
	}
	for name, verb := range verbs {
		t.Run(name, func(t *testing.T) {
			err := verb()
			var qb *qerrors.QBError
			if !stderrors.As(err, &qb) || qb.Code != qerrors.ErrConflict {
				t.Fatalf("err = %v, want an ErrConflict QBError", err)
			}
			var refused *writerclass.RefusedError
			if !stderrors.As(err, &refused) || refused.Kind != orchestration.ProjectWriterKind ||
				refused.Name != "alpha" || refused.Held != descriptor || refused.Writer.Class != writerclass.ClassAPI {
				t.Fatalf("err = %v, want the refusal naming project alpha, descriptor and api", err)
			}
			got, gerr := store.Get(context.Background(), "tenant-1", "p1")
			if gerr != nil || got.Description != "applied" || got.Writer != descriptor ||
				len(got.Permissions.FleetNodeRoles) != 0 || got.Provisioning.State == orchestration.ProvisioningStateDeleting {
				t.Fatalf("a refused %s changed the project: %+v (%v)", name, got, gerr)
			}
		})
	}
}

// TestProjectProvisioner_StatusWriteKeepsTheClass: the provisioner's state
// transitions are platform status writes: they land on a project whatever
// class manages it and leave its class as it was.
func TestProjectProvisioner_StatusWriteKeepsTheClass(t *testing.T) {
	store := orchestration.NewInMemoryProjectStore()
	descriptor := writerclass.Record{Class: writerclass.ClassDescriptor}
	p := &orchestration.Project{ID: "p1", TenantID: "tenant-1", Name: "alpha"}
	if err := store.Create(writerclass.WithWriter(context.Background(), descriptor), p); err != nil {
		t.Fatalf("Create as descriptor: %v", err)
	}
	prov := &ProjectWorkspaceProvisioner{store: store}
	prov.transition(context.Background(), "tenant-1", "p1", func(p *orchestration.Project) {
		p.Provisioning.State = orchestration.ProvisioningStateReady
	})
	got, err := store.Get(context.Background(), "tenant-1", "p1")
	if err != nil || got.Provisioning.State != orchestration.ProvisioningStateReady || got.Writer != descriptor {
		t.Fatalf("after the transition: %+v (%v), want state ready held by descriptor", got, err)
	}
}
