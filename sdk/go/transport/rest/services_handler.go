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
	"net/http"
	"net/url"
	"strings"

	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The service plane over REST (and QUIC, this REST dialect over HTTP/3). The
// routes are quicbaasd's /api/v1/services mount
// (pkg/api/rest/handlers_services.go).

// isServicesService reports whether the service name targets the service
// plane.
func isServicesService(service string) bool {
	return strings.HasPrefix(service, servicesclient.ServiceName)
}

// servicesJobsPath is the mount of the job verbs.
const servicesJobsPath = "/api/v1/services/jobs"

// servicesNamedRoutes maps the verbs that address a service by name to their
// HTTP method and the path suffix after /api/v1/services/{name}.
var servicesNamedRoutes = map[string]struct{ method, suffix string }{
	"Undeploy": {http.MethodDelete, ""},
	"Start":    {http.MethodPost, "/start"},
	"Stop":     {http.MethodPost, "/stop"},
	"Resume":   {http.MethodPost, "/resume"},
	"Restart":  {http.MethodPost, "/restart"},
}

// handleServicesRequest dispatches a service plane verb.
func (t *Transport) handleServicesRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	op := "rest.services." + method
	switch method {
	case "Deploy":
		r, ok := req.(*servicesclient.DeployRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.DeployRequest")
		}
		var rec servicesclient.Record
		if err := t.doJSONRequest(ctx, http.MethodPost, "/api/v1/services", r, &rec); err != nil {
			return nil, err
		}
		return &rec, nil
	case "Redeploy":
		r, ok := req.(*servicesclient.RedeployRequest)
		if !ok || r == nil || r.Release == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.RedeployRequest with a release")
		}
		var rec servicesclient.Record
		if err := t.doJSONRequest(ctx, http.MethodPut, "/api/v1/services", r, &rec); err != nil {
			return nil, err
		}
		return &rec, nil
	case "DeployJob":
		r, ok := req.(*servicesclient.DeployJobRequest)
		if !ok || r == nil || r.Job == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.DeployJobRequest with a job")
		}
		var rec servicesclient.JobRecord
		if err := t.doJSONRequest(ctx, http.MethodPost, servicesJobsPath, r, &rec); err != nil {
			return nil, err
		}
		return &rec, nil
	case "ListJobs":
		jobs := []*servicesclient.JobRecord{}
		if err := t.doJSONRequest(ctx, http.MethodGet, servicesJobsPath, nil, &jobs); err != nil {
			return nil, err
		}
		return jobs, nil
	case "GetJob", "UndeployJob":
		r, ok := req.(*servicesclient.NameRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.NameRequest")
		}
		path := servicesJobsPath + "/" + url.PathEscape(r.Name)
		if method == "UndeployJob" {
			return nil, t.doJSONRequest(ctx, http.MethodDelete, path, nil, nil)
		}
		var rec servicesclient.JobRecord
		if err := t.doJSONRequest(ctx, http.MethodGet, path, nil, &rec); err != nil {
			return nil, err
		}
		return &rec, nil
	}
	route, ok := servicesNamedRoutes[method]
	if !ok {
		return nil, errors.NewUnimplemented(op, "method not exposed by the services REST surface")
	}
	r, ok := req.(*servicesclient.NameRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.NameRequest")
	}
	path := "/api/v1/services/" + url.PathEscape(r.Name) + route.suffix
	if method == "Undeploy" {
		return nil, t.doJSONRequest(ctx, route.method, path, nil, nil)
	}
	var rec servicesclient.Record
	if err := t.doJSONRequest(ctx, route.method, path, nil, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}
