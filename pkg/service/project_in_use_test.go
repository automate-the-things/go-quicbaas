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

package service

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestProjectService_ImportsNoSDLC is engine-profiles R2: the project service
// and its in-use seam name no SDLC type, so a node composed without the SDLC
// profile still builds and checks deletes through the neutral checker.
func TestProjectService_ImportsNoSDLC(t *testing.T) {
	const sdlcPkg = "github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	for _, file := range []string{"project_service.go", "project_in_use.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: import %s: %v", file, spec.Path.Value, err)
			}
			if path == sdlcPkg || strings.HasPrefix(path, sdlcPkg+"/") {
				t.Errorf("%s imports %s; the project service takes a ProjectInUseChecker instead", file, path)
			}
		}
	}
}

// staticInUseChecker answers every project with one fixed verdict and records
// what it was asked.
type staticInUseChecker struct {
	inUse  bool
	tenant string
	asked  string
}

func (c *staticInUseChecker) ProjectInUse(_ context.Context, tenantID, projectID string) (bool, error) {
	c.tenant, c.asked = tenantID, projectID
	return c.inUse, nil
}

func createUnmanagedProject(t *testing.T, svc ProjectService) string {
	t.Helper()
	resp, err := svc.CreateProject(context.Background(), &CreateProjectRequest{
		TenantID: sdlcTestTenant,
		Name:     "in-use-checked",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return resp.Project.ID
}

// TestDeleteProject_InUseCheckerRefuses proves a checker that is not the SDLC
// store (any engine profile's) refuses the delete of a project it reports in
// use, with the same refusal a bound project gets, and leaves the project.
func TestDeleteProject_InUseCheckerRefuses(t *testing.T) {
	ctx := context.Background()
	svc := NewProjectService(orchestration.NewInMemoryProjectStore())
	checker := &staticInUseChecker{inUse: true}
	svc.(*projectServiceImpl).SetInUseChecker(checker)
	projectID := createUnmanagedProject(t, svc)

	_, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID})
	var bound *ProjectBoundError
	if !errors.As(err, &bound) {
		t.Fatalf("DeleteProject of a project in use = %v, want *ProjectBoundError", err)
	}
	if checker.tenant != sdlcTestTenant || checker.asked != projectID {
		t.Fatalf("checker asked tenant %q project %q, want %q %q", checker.tenant, checker.asked, sdlcTestTenant, projectID)
	}
	if _, err := svc.GetProject(ctx, &GetProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err != nil {
		t.Fatalf("a refused delete removed the project: %v", err)
	}

	checker.inUse = false
	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err != nil {
		t.Fatalf("DeleteProject once the project is unused: %v", err)
	}
}

// TestDeleteProject_UnreadableInUseCheckerRefuses proves a checker that cannot
// answer refuses the delete: an error never reads as "not in use".
func TestDeleteProject_UnreadableInUseCheckerRefuses(t *testing.T) {
	ctx := context.Background()
	svc := NewProjectService(orchestration.NewInMemoryProjectStore())
	cause := errors.New("profile store unavailable")
	svc.(*projectServiceImpl).SetInUseChecker(failingInUseChecker{err: cause})
	projectID := createUnmanagedProject(t, svc)

	_, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID})
	var checkErr *ProjectBindingCheckError
	if !errors.As(err, &checkErr) || !errors.Is(err, cause) {
		t.Fatalf("DeleteProject over an unreadable checker = %v, want *ProjectBindingCheckError wrapping the cause", err)
	}
	if _, err := svc.GetProject(ctx, &GetProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err != nil {
		t.Fatalf("a refused delete removed the project: %v", err)
	}
}
