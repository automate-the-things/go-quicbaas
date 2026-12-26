//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/rbac"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"

	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement/placementtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

const jobsPath = "/api/v1/services/jobs"

// jobServicesOf serves the verbs over a plane of rt that runs jobs.
func jobServicesOf(t *testing.T, rt *serviceplanetest.Runtime) service.ServicesService {
	t.Helper()
	plane := rt.JobPlane(t, placement.New(placementtest.New()), "node-a")
	return service.NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
}

func jobBody(t *testing.T, rt *serviceplanetest.Runtime, tenant, name string) *service.DeployJobRequest {
	t.Helper()
	return &service.DeployJobRequest{Job: rt.SignJob(t, serviceplanetest.JobManifest(tenant, name))}
}

func TestServicesJob_TheFourVerbsOverTheRouteTable(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	h := servicesRouter(t, jobServicesOf(t, rt))

	w := serveServices(t, h, "acme", http.MethodGet, jobsPath, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "[]", strings.TrimSpace(w.Body.String()))

	w = serveServices(t, h, "acme", http.MethodPost, jobsPath, jobBody(t, rt, "acme", "report"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var rec service.JobRecord
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rec))
	assert.Equal(t, "acme", rec.Tenant)
	assert.Equal(t, "report", rec.Name)
	assert.Equal(t, "identity:acme/report", rec.Grants["identity"])
	assert.Equal(t, serviceplanetest.KeyID, rec.KeyID)
	require.NotNil(t, rec.Manifest)
	assert.Equal(t, "report", rec.Manifest.Name)

	w = serveServices(t, h, "acme", http.MethodGet, jobsPath+"/report", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got service.JobRecord
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, rec.Generation, got.Generation)

	w = serveServices(t, h, "acme", http.MethodGet, jobsPath, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list []service.JobRecord
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.Equal(t, "report", list[0].Name)

	// Another tenant neither sees the job nor removes it.
	assert.Equal(t, http.StatusNotFound, serveServices(t, h, "other", http.MethodGet, jobsPath+"/report", nil).Code)
	assert.Equal(t, http.StatusNotFound, serveServices(t, h, "other", http.MethodDelete, jobsPath+"/report", nil).Code)
	w = serveServices(t, h, "other", http.MethodGet, jobsPath, nil)
	assert.Equal(t, "[]", strings.TrimSpace(w.Body.String()))

	require.Equal(t, http.StatusNoContent, serveServices(t, h, "acme", http.MethodDelete, jobsPath+"/report", nil).Code)
	assert.Equal(t, http.StatusNotFound, serveServices(t, h, "acme", http.MethodGet, jobsPath+"/report", nil).Code)
}

func TestServicesJob_Refusals(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	h := servicesRouter(t, jobServicesOf(t, rt))
	deploy := func(body any) int {
		return serveServices(t, h, "acme", http.MethodPost, jobsPath, body).Code
	}

	assert.Equal(t, http.StatusBadRequest, deploy(map[string]any{}))
	assert.Equal(t, http.StatusBadRequest, deploy("not an object"))
	assert.Equal(t, http.StatusForbidden, deploy(jobBody(t, rt, "other", "report")))
	tampered := jobBody(t, rt, "acme", "report")
	tampered.Job.Signature[0] ^= 0xff
	assert.Equal(t, http.StatusForbidden, deploy(tampered))
	require.Equal(t, http.StatusCreated, deploy(jobBody(t, rt, "acme", "report")))
	assert.Equal(t, http.StatusConflict, deploy(jobBody(t, rt, "acme", "report")))

	// A plane with no placer runs no jobs.
	h = servicesRouter(t, service.NewServicesService(rt.Resolver(t)))
	assert.Equal(t, http.StatusPreconditionFailed, deploy(jobBody(t, rt, "acme", "report")))
}

func TestServicesJob_ServiceUnavailable(t *testing.T) {
	h := servicesRouter(t, nil)
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, jobsPath},
		{http.MethodGet, jobsPath},
		{http.MethodGet, jobsPath + "/report"},
		{http.MethodDelete, jobsPath + "/report"},
	} {
		assert.Equal(t, http.StatusServiceUnavailable, serveServices(t, h, "acme", c.method, c.path, map[string]any{}).Code, c.method+" "+c.path)
	}
}

// A service named jobs is still addressed by the service verbs.
func TestServicesJob_AServiceNamedJobs(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	h := servicesRouter(t, jobServicesOf(t, rt))
	w := serveServices(t, h, "acme", http.MethodPost, "/api/v1/services",
		&service.DeployServiceRequest{Manifest: rt.Sign(t, "acme", "jobs")})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.Equal(t, http.StatusCreated,
		serveServices(t, h, "acme", http.MethodPost, jobsPath, jobBody(t, rt, "acme", "stop")).Code)

	w = serveServices(t, h, "acme", http.MethodPost, jobsPath+"/stop", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	rec := decodeServiceRecord(t, w)
	assert.Equal(t, "jobs", rec.Name)
	assert.Equal(t, "stopped", rec.State)

	w = serveServices(t, h, "acme", http.MethodDelete, jobsPath, nil)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, http.StatusNotFound,
		serveServices(t, h, "acme", http.MethodPost, jobsPath+"/start", nil).Code)
	assert.Equal(t, http.StatusOK, serveServices(t, h, "acme", http.MethodGet, jobsPath+"/stop", nil).Code,
		"the job named stop outlives the service named jobs")
}

// Each caller holds one permission, and go-qrdb's RBAC authorizer decides the
// permission the route table freezes for the route, as the unified server
// does before the handler runs.
func TestServicesJob_Permissions(t *testing.T) {
	quicbaaspermission.Register()
	rt := serviceplanetest.NewRuntime(t)
	h := servicesRouter(t, jobServicesOf(t, rt))

	serve := func(granted permission.Permission, method, path string, body any) int {
		t.Helper()
		resource, action, ok := routePermissionForPath(path, method)
		require.True(t, ok, "%s %s has no route permission", method, path)
		authorizer := rbac.New(&singleGrantRoleServicer{granted: granted})
		identity := &qrdbauth.Identity{Subject: "caller", TenantID: "acme", Roles: []string{"operator"}}
		gate := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := authorizer.Authorize(tenant.WithTenantID(r.Context(), "acme"), identity, resource, action); err != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			h.ServeHTTP(w, r)
		})
		var w *httptest.ResponseRecorder = serveServices(t, gate, "acme", method, path, body)
		return w.Code
	}
	const read, control, deploy = quicbaaspermission.ServiceRegistryRead, quicbaaspermission.ServicesControl, quicbaaspermission.ServicesDeploy

	for _, granted := range []permission.Permission{read, control} {
		assert.Equal(t, http.StatusForbidden, serve(granted, http.MethodPost, jobsPath, jobBody(t, rt, "acme", "report")), granted)
	}
	require.Equal(t, http.StatusCreated, serve(deploy, http.MethodPost, jobsPath, jobBody(t, rt, "acme", "report")))
	for _, path := range []string{jobsPath, jobsPath + "/report"} {
		assert.Equal(t, http.StatusForbidden, serve(read, http.MethodGet, path, nil), path)
		assert.Equal(t, http.StatusForbidden, serve(deploy, http.MethodGet, path, nil), path)
		assert.Equal(t, http.StatusOK, serve(control, http.MethodGet, path, nil), path)
	}
	assert.Equal(t, http.StatusForbidden, serve(control, http.MethodDelete, jobsPath+"/report", nil))
	assert.Equal(t, http.StatusNoContent, serve(deploy, http.MethodDelete, jobsPath+"/report", nil))
}
