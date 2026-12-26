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

package embedded

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// Fleet node declarations (go-quicbaas#3550) in process. The service's errors
// go back unchanged.

func fleetNodeDeclarationsOf(svc service.QuicBaaS, method string) (service.FleetNodeDeclarationService, error) {
	provider, ok := svc.(service.FleetNodeDeclarationProvider)
	if !ok || provider.FleetNodeDeclarations() == nil {
		return nil, NewUnknownMethodError("quicbaas.Orchestrator", method)
	}
	return provider.FleetNodeDeclarations(), nil
}

// sdkFleetNodeDeclaration copies d. The two types have the same fields, so a
// field added on one side only does not compile.
func sdkFleetNodeDeclaration(d *service.FleetNodeDeclaration) *orchestratorSDK.FleetNodeDeclaration {
	out := orchestratorSDK.FleetNodeDeclaration(*d)
	return &out
}

func handleOrchestratorDeclareFleetNode(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	const method = "DeclareFleetNode"
	r, ok := req.(*orchestratorSDK.DeclareFleetNodeRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Orchestrator", method,
			"*orchestrator.DeclareFleetNodeRequest", typeNameOf(req))
	}
	declarations, err := fleetNodeDeclarationsOf(svc, method)
	if err != nil {
		return nil, err
	}
	declared, err := declarations.DeclareFleetNode(ctx, r.TenantID, &service.DeclareFleetNodeRequest{Name: r.Name, DNSNames: r.DNSNames})
	if err != nil {
		return nil, err
	}
	return sdkFleetNodeDeclaration(declared), nil
}

func handleOrchestratorGetFleetNodeDeclaration(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	const method = "GetFleetNodeDeclaration"
	r, ok := req.(*orchestratorSDK.GetFleetNodeDeclarationRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Orchestrator", method,
			"*orchestrator.GetFleetNodeDeclarationRequest", typeNameOf(req))
	}
	declarations, err := fleetNodeDeclarationsOf(svc, method)
	if err != nil {
		return nil, err
	}
	declaration, err := declarations.GetFleetNodeDeclaration(ctx, r.TenantID, r.ID)
	if err != nil {
		return nil, err
	}
	return sdkFleetNodeDeclaration(declaration), nil
}

func handleOrchestratorListFleetNodeDeclarations(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	const method = "ListFleetNodeDeclarations"
	r, ok := req.(*orchestratorSDK.ListFleetNodeDeclarationsRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Orchestrator", method,
			"*orchestrator.ListFleetNodeDeclarationsRequest", typeNameOf(req))
	}
	declarations, err := fleetNodeDeclarationsOf(svc, method)
	if err != nil {
		return nil, err
	}
	if r.Name != "" {
		one, err := declarations.GetFleetNodeDeclarationByName(ctx, r.TenantID, r.Name)
		if err != nil {
			return nil, err
		}
		return &orchestratorSDK.ListFleetNodeDeclarationsResponse{
			Declarations: []*orchestratorSDK.FleetNodeDeclaration{sdkFleetNodeDeclaration(one)},
		}, nil
	}
	list, err := declarations.ListFleetNodeDeclarations(ctx, r.TenantID)
	if err != nil {
		return nil, err
	}
	out := &orchestratorSDK.ListFleetNodeDeclarationsResponse{Declarations: make([]*orchestratorSDK.FleetNodeDeclaration, 0, len(list))}
	for i := range list {
		out.Declarations = append(out.Declarations, sdkFleetNodeDeclaration(&list[i]))
	}
	return out, nil
}

func handleOrchestratorDeleteFleetNodeDeclaration(ctx context.Context, svc service.QuicBaaS, req interface{}) (interface{}, error) {
	const method = "DeleteFleetNodeDeclaration"
	r, ok := req.(*orchestratorSDK.DeleteFleetNodeDeclarationRequest)
	if !ok {
		return nil, NewInvalidRequestTypeError("quicbaas.Orchestrator", method,
			"*orchestrator.DeleteFleetNodeDeclarationRequest", typeNameOf(req))
	}
	declarations, err := fleetNodeDeclarationsOf(svc, method)
	if err != nil {
		return nil, err
	}
	if err := declarations.DeleteFleetNodeDeclaration(ctx, r.TenantID, r.ID); err != nil {
		return nil, err
	}
	return &orchestratorSDK.DeleteFleetNodeDeclarationResponse{ID: r.ID, Deleted: true}, nil
}
