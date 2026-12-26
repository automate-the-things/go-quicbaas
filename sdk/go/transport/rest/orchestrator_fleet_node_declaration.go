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
	neturl "net/url"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// fleetNodeDeclarationPath is /api/v1/fleet/declared-nodes[/{id}] with the
// tenant and the name as query parameters when they are given.
func fleetNodeDeclarationPath(tenantID, id, name string) string {
	path := "/api/v1/fleet/declared-nodes"
	if id != "" {
		path += "/" + neturl.PathEscape(id)
	}
	query := neturl.Values{}
	if tenantID != "" {
		query.Set("tenant_id", tenantID)
	}
	if name != "" {
		query.Set("name", name)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}

func (h *orchestratorHandler) handleDeclareFleetNode(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*orchestrator.DeclareFleetNodeRequest)
	if !ok {
		return nil, errors.NewInvalidInput("orchestrator.DeclareFleetNode", "invalid request type")
	}
	// The tenant is a query parameter, so the body leaves it out.
	body := struct {
		Name     string   `json:"name"`
		DNSNames []string `json:"dns_names,omitempty"`
	}{Name: sdkReq.Name, DNSNames: sdkReq.DNSNames}
	var resp orchestrator.FleetNodeDeclaration
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, fleetNodeDeclarationPath(sdkReq.TenantID, "", ""), body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (h *orchestratorHandler) handleGetFleetNodeDeclaration(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*orchestrator.GetFleetNodeDeclarationRequest)
	if !ok {
		return nil, errors.NewInvalidInput("orchestrator.GetFleetNodeDeclaration", "invalid request type")
	}
	var resp orchestrator.FleetNodeDeclaration
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, fleetNodeDeclarationPath(sdkReq.TenantID, sdkReq.ID, ""), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (h *orchestratorHandler) handleListFleetNodeDeclarations(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*orchestrator.ListFleetNodeDeclarationsRequest)
	if !ok {
		return nil, errors.NewInvalidInput("orchestrator.ListFleetNodeDeclarations", "invalid request type")
	}
	var resp orchestrator.ListFleetNodeDeclarationsResponse
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, fleetNodeDeclarationPath(sdkReq.TenantID, "", sdkReq.Name), nil, &resp); err != nil {
		return nil, err
	}
	if resp.Declarations == nil {
		resp.Declarations = []*orchestrator.FleetNodeDeclaration{}
	}
	return &resp, nil
}

func (h *orchestratorHandler) handleDeleteFleetNodeDeclaration(ctx context.Context, req interface{}) (interface{}, error) {
	sdkReq, ok := req.(*orchestrator.DeleteFleetNodeDeclarationRequest)
	if !ok {
		return nil, errors.NewInvalidInput("orchestrator.DeleteFleetNodeDeclaration", "invalid request type")
	}
	// The server answers 204 with no body.
	if err := h.transport.doJSONRequest(ctx, http.MethodDelete, fleetNodeDeclarationPath(sdkReq.TenantID, sdkReq.ID, ""), nil, nil); err != nil {
		return nil, err
	}
	return &orchestrator.DeleteFleetNodeDeclarationResponse{ID: sdkReq.ID, Deleted: true}, nil
}
