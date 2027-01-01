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

package orchestrator

import (
	"context"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// FleetNodeDeclaration says that a tenant's fleet node may exist. It holds no
// credential, and its ID is never reused.
type FleetNodeDeclaration struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	Name     string `json:"name"`
	// DNSNames are the names reserved with Name in the tenant.
	DNSNames  []string  `json:"dns_names,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// DeclareFleetNodeRequest declares a fleet node. Name is a lower-case DNS
// label. An empty TenantID is the caller's tenant, here and in the requests
// below.
type DeclareFleetNodeRequest struct {
	TenantID string   `json:"tenant_id,omitempty"`
	Name     string   `json:"name"`
	DNSNames []string `json:"dns_names,omitempty"`
}

// GetFleetNodeDeclarationRequest names one declaration by its ID.
type GetFleetNodeDeclarationRequest struct {
	TenantID string `json:"tenant_id,omitempty"`
	ID       string `json:"id"`
}

// ListFleetNodeDeclarationsRequest asks for a tenant's declarations. With
// Name set the answer is the one declaration of that name, or a not found
// error.
type ListFleetNodeDeclarationsRequest struct {
	TenantID string `json:"tenant_id,omitempty"`
	Name     string `json:"name,omitempty"`
}

// ListFleetNodeDeclarationsResponse is the declarations sorted by name.
type ListFleetNodeDeclarationsResponse struct {
	Declarations []*FleetNodeDeclaration `json:"declarations"`
}

// DeleteFleetNodeDeclarationRequest names the declaration to delete by its ID.
type DeleteFleetNodeDeclarationRequest struct {
	TenantID string `json:"tenant_id,omitempty"`
	ID       string `json:"id"`
}

// DeleteFleetNodeDeclarationResponse names the deleted declaration.
type DeleteFleetNodeDeclarationResponse struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// fleetNodeDeclarationCall sends one declaration verb to the transport and
// types its answer.
func fleetNodeDeclarationCall[T any](ctx context.Context, c *client, method string, req interface{}) (*T, error) {
	op := "orchestrator." + method
	if ctx == nil {
		return nil, errors.NewInvalidInput(op, "context is required")
	}
	resp, err := c.transport.Request(ctx, serviceName, method, req)
	if err != nil {
		return nil, err
	}
	out, ok := resp.(*T)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	return out, nil
}

// DeclareFleetNode declares a fleet node and reserves its names. See
// Client.DeclareFleetNode.
func (c *client) DeclareFleetNode(ctx context.Context, req *DeclareFleetNodeRequest) (*FleetNodeDeclaration, error) {
	if req == nil || req.Name == "" {
		return nil, errors.NewInvalidInput("orchestrator.DeclareFleetNode", "node name is required")
	}
	return fleetNodeDeclarationCall[FleetNodeDeclaration](ctx, c, "DeclareFleetNode", req)
}

// GetFleetNodeDeclaration returns one declaration. See
// Client.GetFleetNodeDeclaration.
func (c *client) GetFleetNodeDeclaration(ctx context.Context, req *GetFleetNodeDeclarationRequest) (*FleetNodeDeclaration, error) {
	if req == nil || req.ID == "" {
		return nil, errors.NewInvalidInput("orchestrator.GetFleetNodeDeclaration", "declaration ID is required")
	}
	return fleetNodeDeclarationCall[FleetNodeDeclaration](ctx, c, "GetFleetNodeDeclaration", req)
}

// ListFleetNodeDeclarations returns a tenant's declarations. See
// Client.ListFleetNodeDeclarations.
func (c *client) ListFleetNodeDeclarations(ctx context.Context, req *ListFleetNodeDeclarationsRequest) (*ListFleetNodeDeclarationsResponse, error) {
	if req == nil {
		req = &ListFleetNodeDeclarationsRequest{}
	}
	return fleetNodeDeclarationCall[ListFleetNodeDeclarationsResponse](ctx, c, "ListFleetNodeDeclarations", req)
}

// DeleteFleetNodeDeclaration deletes one declaration. See
// Client.DeleteFleetNodeDeclaration.
func (c *client) DeleteFleetNodeDeclaration(ctx context.Context, req *DeleteFleetNodeDeclarationRequest) (*DeleteFleetNodeDeclarationResponse, error) {
	if req == nil || req.ID == "" {
		return nil, errors.NewInvalidInput("orchestrator.DeleteFleetNodeDeclaration", "declaration ID is required")
	}
	return fleetNodeDeclarationCall[DeleteFleetNodeDeclarationResponse](ctx, c, "DeleteFleetNodeDeclaration", req)
}
