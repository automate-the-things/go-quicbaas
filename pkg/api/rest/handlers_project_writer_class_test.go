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

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

const (
	writerClassAPIJSON        = `{"class":"api"}`
	writerClassControllerJSON = `{"class":"controller","owner":{"kind":"Fleet","name":"blue"}}`
)

// writerClassRESTRouter serves the project verbs over the real project service
// on the given store.
func writerClassRESTRouter(store orchestration.ProjectStore) http.Handler {
	srv := newProjectTestServer(service.NewProjectService(store))
	r := chi.NewRouter()
	r.Post("/projects", srv.HandleCreateProject)
	r.Get("/projects", srv.HandleListProjects)
	r.Get("/projects/by-name/{name}", srv.HandleGetProjectByName)
	r.Get("/projects/{id}", srv.HandleGetProject)
	r.Put("/projects/{id}", srv.HandleUpdateProject)
	return r
}

// projectOverREST sends one request, requires the status and returns the
// project of the answer as its raw wire keys.
func projectOverREST(t *testing.T, h http.Handler, method, path, body string, want int) map[string]json.RawMessage {
	t.Helper()
	code, raw := doStorageREST(t, h, method, path, body)
	if code != want {
		t.Fatalf("%s %s: %d %s", method, path, code, raw)
	}
	return flatProject(t, raw)
}

// listedProjectOverREST returns the only project of the list answer.
func listedProjectOverREST(t *testing.T, h http.Handler) map[string]json.RawMessage {
	t.Helper()
	code, raw := doStorageREST(t, h, http.MethodGet, "/projects?tenant_id=tenant-1", "")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, raw)
	}
	var env struct {
		Projects []map[string]json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode list: %v (%s)", err, raw)
	}
	if len(env.Projects) != 1 {
		t.Fatalf("list holds %d projects, want 1: %s", len(env.Projects), raw)
	}
	return env.Projects[0]
}

func projectRESTID(t *testing.T, p map[string]json.RawMessage) string {
	t.Helper()
	var id string
	if err := json.Unmarshal(p["id"], &id); err != nil {
		t.Fatalf("decode id: %v", err)
	}
	return id
}

func assertRESTWriter(t *testing.T, verb string, p map[string]json.RawMessage, want string) {
	t.Helper()
	if got := string(p["writer"]); got != want {
		t.Errorf("%s: writer = %q, want %s", verb, got, want)
	}
}

// TestProjectREST_WriterClassOnEveryRead: every answer that carries a project
// carries the class the store recorded for it.
func TestProjectREST_WriterClassOnEveryRead(t *testing.T) {
	h := writerClassRESTRouter(orchestration.NewInMemoryProjectStore())

	created := projectOverREST(t, h, http.MethodPost, "/projects",
		`{"tenant_id": "tenant-1", "name": "alpha"}`, http.StatusCreated)
	path := "/projects/" + projectRESTID(t, created) + "?tenant_id=tenant-1"

	assertRESTWriter(t, "create", created, writerClassAPIJSON)
	assertRESTWriter(t, "get", projectOverREST(t, h, http.MethodGet, path, "", http.StatusOK), writerClassAPIJSON)
	assertRESTWriter(t, "get by name",
		projectOverREST(t, h, http.MethodGet, "/projects/by-name/alpha?tenant_id=tenant-1", "", http.StatusOK), writerClassAPIJSON)
	assertRESTWriter(t, "update",
		projectOverREST(t, h, http.MethodPut, path, `{"description": "renamed"}`, http.StatusOK), writerClassAPIJSON)
	assertRESTWriter(t, "list", listedProjectOverREST(t, h), writerClassAPIJSON)
}

// TestProjectREST_WriterClassCarriesTheOwner: a project a controller manages
// is read back with the controller's own record as its owner.
func TestProjectREST_WriterClassCarriesTheOwner(t *testing.T) {
	store := orchestration.NewInMemoryProjectStore()
	ctx := writerclass.WithWriter(context.Background(), writerclass.Record{
		Class: writerclass.ClassController,
		Owner: writerclass.OwnerReference{Kind: "Fleet", Name: "blue"},
	})
	p := &orchestration.Project{ID: "p1", TenantID: "tenant-1", Name: "alpha"}
	if err := store.Create(ctx, p); err != nil {
		t.Fatalf("Create as controller: %v", err)
	}
	h := writerClassRESTRouter(store)

	assertRESTWriter(t, "get",
		projectOverREST(t, h, http.MethodGet, "/projects/p1?tenant_id=tenant-1", "", http.StatusOK), writerClassControllerJSON)
	assertRESTWriter(t, "list", listedProjectOverREST(t, h), writerClassControllerJSON)
}

// TestProjectREST_WriterInARequestIsNotTaken: the class comes from the code
// path, so a writer named in a create or an update body changes nothing.
func TestProjectREST_WriterInARequestIsNotTaken(t *testing.T) {
	h := writerClassRESTRouter(orchestration.NewInMemoryProjectStore())
	const writer = `"writer": {"class": "controller", "owner": {"kind": "Fleet", "name": "blue"}}`

	created := projectOverREST(t, h, http.MethodPost, "/projects",
		`{"tenant_id": "tenant-1", "name": "alpha", `+writer+`}`, http.StatusCreated)
	path := "/projects/" + projectRESTID(t, created) + "?tenant_id=tenant-1"
	assertRESTWriter(t, "get after create", projectOverREST(t, h, http.MethodGet, path, "", http.StatusOK), writerClassAPIJSON)

	projectOverREST(t, h, http.MethodPut, path, `{"description": "renamed", `+writer+`}`, http.StatusOK)
	got := projectOverREST(t, h, http.MethodGet, path, "", http.StatusOK)
	assertRESTWriter(t, "get after update", got, writerClassAPIJSON)
	if desc := string(got["description"]); desc != `"renamed"` {
		t.Errorf("description = %s, want the update applied", desc)
	}
}

// TestProjectToREST_NoWriterKeyWithoutARecord: a project stored before the
// record existed sends no writer key, not an empty object.
func TestProjectToREST_NoWriterKeyWithoutARecord(t *testing.T) {
	raw, err := json.Marshal(projectToREST(&orchestration.Project{ID: "p1"}))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if writer, present := keys["writer"]; present {
		t.Errorf("a project without a record sent writer = %s", writer)
	}
}
