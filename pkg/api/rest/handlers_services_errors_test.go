//go:build rest

// Copyright (c) 2026 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestHandleServices_RedeployAndUndeployRefusals: a redeploy with a body that
// is not JSON is a bad request, a redeploy with no release is refused, and a
// redeploy or undeploy of a service the tenant does not hold is not found.
func TestHandleServices_RedeployAndUndeployRefusals(t *testing.T) {
	rt := serviceplanetest.NewRuntime(t)
	h := servicesRouter(t, service.NewServicesService(rt.Resolver(t)))
	require.Equal(t, http.StatusCreated, serveServices(t, h, "acme", http.MethodPost, "/api/v1/services",
		&service.DeployServiceRequest{Manifest: rt.Sign(t, "acme", "web")}).Code)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/services", bytes.NewReader([]byte("{")))
	req = req.WithContext(tenantctx.WithTenant(req.Context(), "acme"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, "redeploy with a body that is not JSON")

	assert.Equal(t, http.StatusBadRequest,
		serveServices(t, h, "acme", http.MethodPut, "/api/v1/services", map[string]any{}).Code,
		"redeploy with no release")
	assert.Equal(t, http.StatusNotFound,
		serveServices(t, h, "other", http.MethodPut, "/api/v1/services",
			&service.RedeployServiceRequest{Release: rt.SignRelease(t, "other", "web")}).Code,
		"redeploy of a service the tenant does not hold")
	assert.Equal(t, http.StatusNotFound,
		serveServices(t, h, "acme", http.MethodDelete, "/api/v1/services/missing", nil).Code,
		"undeploy of an unknown service")
	assert.Equal(t, http.StatusNotFound,
		serveServices(t, h, "other", http.MethodDelete, "/api/v1/services/web", nil).Code,
		"undeploy of another tenant's service")
}
