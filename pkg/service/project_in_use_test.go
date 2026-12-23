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

// fakeInUseChecker is a project-in-use checker that is not the SDLC store:
// the engine asks it, and nothing of the SDLC, whether a project is in use.
type fakeInUseChecker struct {
	inUse bool
	err   error

	asked []string // "tenant/project" of each check
}

func (f *fakeInUseChecker) ProjectInUse(_ context.Context, tenantID, projectID string) (bool, error) {
	f.asked = append(f.asked, tenantID+"/"+projectID)
	return f.inUse, f.err
}

// fakeInUseSealer adds the seal to the checker.
type fakeInUseSealer struct {
	fakeInUseChecker
	sealInUse bool
	sealErr   error
}

func (f *fakeInUseSealer) SealProjectInUse(context.Context, string, string) (bool, error) {
	return f.sealInUse, f.sealErr
}

// fakeDeleteFence adds a delete fence whose placement fails with fenceErr.
type fakeDeleteFence struct {
	fakeInUseChecker
	fenceErr error
}

func (f *fakeDeleteFence) FenceProjectDelete(context.Context, string, string) (string, error) {
	return "", f.fenceErr
}
func (f *fakeDeleteFence) ClearProjectDeleteFence(context.Context, string, string, string) error {
	return nil
}
func (f *fakeDeleteFence) MarkProjectDeleted(context.Context, string, string, string) error {
	return nil
}
func (f *fakeDeleteFence) RenewProjectDeleteFence(context.Context, string, string, string) error {
	return nil
}
func (f *fakeDeleteFence) PendProjectDelete(context.Context, string, string, string) error {
	return nil
}
func (f *fakeDeleteFence) ReleaseProjectDeleteFence(context.Context, string, string, string) error {
	return nil
}

// newInUseRig is a project service over an in-memory store, with one project
// and checker wired as its project-in-use checker.
func newInUseRig(t *testing.T, checker ProjectInUseChecker) (ProjectService, string) {
	t.Helper()
	svc := NewProjectService(orchestration.NewInMemoryProjectStore())
	resp, err := svc.CreateProject(context.Background(), &CreateProjectRequest{
		TenantID: sdlcTestTenant,
		Name:     "in-use",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svc.(*projectServiceImpl).SetInUseChecker(checker)
	return svc, resp.Project.ID
}

func deleteInUseRigProject(svc ProjectService, projectID string) error {
	_, err := svc.DeleteProject(context.Background(), &DeleteProjectRequest{
		TenantID:  sdlcTestTenant,
		ProjectID: projectID,
	})
	return err
}

func assertInUseRigProjectKept(t *testing.T, svc ProjectService, projectID string) {
	t.Helper()
	if _, err := svc.GetProject(context.Background(), &GetProjectRequest{
		TenantID:  sdlcTestTenant,
		ProjectID: projectID,
	}); err != nil {
		t.Fatalf("a refused delete removed the project: %v", err)
	}
}

// TestProjectService_InUseCheckerRefusesDelete: a project the checker
// reports in use is refused and kept; the checker is asked for the delete's
// own tenant and project.
func TestProjectService_InUseCheckerRefusesDelete(t *testing.T) {
	checker := &fakeInUseChecker{inUse: true}
	svc, projectID := newInUseRig(t, checker)

	err := deleteInUseRigProject(svc, projectID)
	var bound *ProjectBoundError
	if !errors.As(err, &bound) {
		t.Fatalf("DeleteProject of a project in use = %v, want *ProjectBoundError", err)
	}
	if bound.TenantID != sdlcTestTenant || bound.ProjectID != projectID {
		t.Fatalf("ProjectBoundError = %+v, want tenant %q project %q", bound, sdlcTestTenant, projectID)
	}
	if want := sdlcTestTenant + "/" + projectID; len(checker.asked) != 1 || checker.asked[0] != want {
		t.Fatalf("checker asked %v, want exactly [%s]", checker.asked, want)
	}
	assertInUseRigProjectKept(t, svc, projectID)
}

// TestProjectService_InUseCheckerFreeAllowsDelete: a project the checker
// reports free is deleted.
func TestProjectService_InUseCheckerFreeAllowsDelete(t *testing.T) {
	checker := &fakeInUseChecker{}
	svc, projectID := newInUseRig(t, checker)

	if err := deleteInUseRigProject(svc, projectID); err != nil {
		t.Fatalf("DeleteProject of a free project: %v", err)
	}
	if len(checker.asked) != 1 {
		t.Fatalf("checker asked %d times, want 1", len(checker.asked))
	}
	var notFound *ProjectNotFoundError
	if _, err := svc.GetProject(context.Background(), &GetProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); !errors.As(err, &notFound) {
		t.Fatalf("GetProject after the delete = %v, want *ProjectNotFoundError", err)
	}
}

// TestProjectService_InUseCheckerErrorRefusesDelete: a checker that cannot
// tell refuses the delete with its cause; it is never read as free.
func TestProjectService_InUseCheckerErrorRefusesDelete(t *testing.T) {
	cause := errors.New("checker store sealed")
	svc, projectID := newInUseRig(t, &fakeInUseChecker{err: cause})

	err := deleteInUseRigProject(svc, projectID)
	var checkErr *ProjectBindingCheckError
	if !errors.As(err, &checkErr) || !errors.Is(err, cause) {
		t.Fatalf("DeleteProject with an unreadable checker = %v, want *ProjectBindingCheckError wrapping its cause", err)
	}
	assertInUseRigProjectKept(t, svc, projectID)
}

// TestProjectService_InUseSealerRefusesDelete: a checker that seals reports a
// project in use at the seal, or a seal it could not make, and either
// refuses the delete.
func TestProjectService_InUseSealerRefusesDelete(t *testing.T) {
	t.Run("in use at the seal", func(t *testing.T) {
		svc, projectID := newInUseRig(t, &fakeInUseSealer{sealInUse: true})
		var bound *ProjectBoundError
		if err := deleteInUseRigProject(svc, projectID); !errors.As(err, &bound) {
			t.Fatalf("DeleteProject sealed in use = %v, want *ProjectBoundError", err)
		}
		assertInUseRigProjectKept(t, svc, projectID)
	})
	t.Run("seal fails", func(t *testing.T) {
		cause := errors.New("seal lost")
		svc, projectID := newInUseRig(t, &fakeInUseSealer{sealErr: cause})
		var checkErr *ProjectBindingCheckError
		if err := deleteInUseRigProject(svc, projectID); !errors.As(err, &checkErr) || !errors.Is(err, cause) {
			t.Fatalf("DeleteProject with a failed seal = %v, want *ProjectBindingCheckError wrapping its cause", err)
		}
		assertInUseRigProjectKept(t, svc, projectID)
	})
}

// TestProjectService_DeleteFenceRefusals: a fence another delete holds
// refuses with the neutral *ProjectDeleteInProgressError, a tombstone is the
// project's not found, and a fence that cannot be placed refuses as an
// unreadable checker does. None deletes the project.
func TestProjectService_DeleteFenceRefusals(t *testing.T) {
	t.Run("another delete holds the fence", func(t *testing.T) {
		fence := &fakeDeleteFence{fenceErr: &ProjectDeleteInProgressError{TenantID: sdlcTestTenant, ProjectID: "p"}}
		svc, projectID := newInUseRig(t, fence)
		var inProgress *ProjectDeleteInProgressError
		err := deleteInUseRigProject(svc, projectID)
		if !errors.As(err, &inProgress) || !errors.Is(err, orchestration.ErrProjectDeleteInProgress) {
			t.Fatalf("DeleteProject under another delete's fence = %v, want *ProjectDeleteInProgressError", err)
		}
		if len(fence.asked) != 0 {
			t.Fatal("the in-use check ran without the fence")
		}
		assertInUseRigProjectKept(t, svc, projectID)
	})
	t.Run("tombstone", func(t *testing.T) {
		svc, projectID := newInUseRig(t, &fakeDeleteFence{fenceErr: &orchestration.ProjectStoreNotFoundError{TenantID: sdlcTestTenant, ProjectID: "p"}})
		var notFound *ProjectNotFoundError
		if err := deleteInUseRigProject(svc, projectID); !errors.As(err, &notFound) {
			t.Fatalf("DeleteProject over a tombstone = %v, want *ProjectNotFoundError", err)
		}
	})
	t.Run("fence fails", func(t *testing.T) {
		cause := errors.New("fence store down")
		svc, projectID := newInUseRig(t, &fakeDeleteFence{fenceErr: cause})
		var checkErr *ProjectBindingCheckError
		if err := deleteInUseRigProject(svc, projectID); !errors.As(err, &checkErr) || !errors.Is(err, cause) {
			t.Fatalf("DeleteProject with a failed fence = %v, want *ProjectBindingCheckError wrapping its cause", err)
		}
		assertInUseRigProjectKept(t, svc, projectID)
	})
}

// TestProjectService_DeletingProjectIsDeleteInProgress: a project the store
// has marked deleting answers as the neutral delete-in-progress conflict.
func TestProjectService_DeletingProjectIsDeleteInProgress(t *testing.T) {
	svc := &projectServiceImpl{}
	err := svc.convertStoreError(&orchestration.ProjectDeletingError{TenantID: "t", ProjectID: "p"})
	var inProgress *ProjectDeleteInProgressError
	if !errors.As(err, &inProgress) || inProgress.TenantID != "t" || inProgress.ProjectID != "p" {
		t.Fatalf("convertStoreError(ProjectDeletingError) = %v, want *ProjectDeleteInProgressError for t/p", err)
	}
}

// TestProjectServiceImportsNoSDLC is engine-profiles R2: the project service
// and its in-use seam name no SDLC type, so a project layer other than the
// SDLC can hold a project.
func TestProjectServiceImportsNoSDLC(t *testing.T) {
	for _, file := range []string{"project_service.go", "project_in_use.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, imp := range parsed.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: import %s: %v", file, imp.Path.Value, err)
			}
			if strings.HasSuffix(path, "/pkg/sdlc") || strings.Contains(path, "/pkg/sdlc/") {
				t.Errorf("%s imports %s", file, path)
			}
		}
	}
}
