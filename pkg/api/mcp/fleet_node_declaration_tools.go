//go:build mcp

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

package mcp

import (
	"context"
	"fmt"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Fleet node declarations over MCP (SPEC row fleet-node-enrolment,
// go-quicbaas#3550). The service enforces the tenant (empty is the caller's)
// and validates the names; these tools only decode arguments. There is no
// update tool: every field is replace-only.

func (r *ToolRegistry) registerFleetNodeDeclarationTools() {
	tenant := map[string]interface{}{"type": "string", "description": "Tenant; empty is the caller's"}
	byID := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"tenant_id": tenant,
			"id":        map[string]interface{}{"type": "string", "description": "Declaration id"},
		},
		"required": []string{"id"},
	}
	r.addTool(ToolDefinition{
		Name:        "quicbaas_fleet_node_declare",
		Description: "Declare a fleet node that may exist in the tenant and reserve its names. The id is assigned and never reused. No field can be changed later: delete the declaration and declare the node again.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": tenant,
				"name":      map[string]interface{}{"type": "string", "description": "Node name, a lower-case DNS label"},
				"dns_names": map[string]interface{}{
					"type": "array", "items": map[string]interface{}{"type": "string"},
					"description": "Extra DNS names, reserved with the name",
				},
			},
			"required": []string{"name"},
		},
	})
	r.addTool(ToolDefinition{
		Name:        "quicbaas_fleet_node_declaration_get",
		Description: "Get a fleet node declaration by its id.",
		InputSchema: byID,
	})
	r.addTool(ToolDefinition{
		Name:        "quicbaas_fleet_node_declaration_list",
		Description: "List a tenant's fleet node declarations sorted by name, or the one of a name.",
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{
			"tenant_id": tenant,
			"name":      map[string]interface{}{"type": "string", "description": "Only the declaration of this name; a name that is not declared is an error"},
		}},
	})
	r.addTool(ToolDefinition{
		Name:        "quicbaas_fleet_node_declaration_delete",
		Description: "Delete a fleet node declaration and free its names. It does not revoke a node's certificate.",
		InputSchema: byID,
	})
}

func isFleetNodeDeclarationTool(name string) bool {
	switch name {
	case "quicbaas_fleet_node_declare", "quicbaas_fleet_node_declaration_get",
		"quicbaas_fleet_node_declaration_list", "quicbaas_fleet_node_declaration_delete":
		return true
	}
	return false
}

func (r *ToolRegistry) executeFleetNodeDeclarationTool(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	provider, ok := r.service.(service.FleetNodeDeclarationProvider)
	if !ok || provider.FleetNodeDeclarations() == nil {
		return nil, api.NewServiceUnavailableError("fleet-node-declarations")
	}
	svc := provider.FleetNodeDeclarations()
	tenant, id := getString(args, "tenant_id"), getString(args, "id")
	switch name {
	case "quicbaas_fleet_node_declare":
		dnsNames, err := fleetNodeDNSNamesArg(args)
		if err != nil {
			return nil, err
		}
		return svc.DeclareFleetNode(ctx, tenant, &service.DeclareFleetNodeRequest{Name: getString(args, "name"), DNSNames: dnsNames})
	case "quicbaas_fleet_node_declaration_get":
		return svc.GetFleetNodeDeclaration(ctx, tenant, id)
	case "quicbaas_fleet_node_declaration_list":
		declarations, err := listFleetNodeDeclarations(ctx, svc, tenant, args)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{"declarations": declarations}, nil
	case "quicbaas_fleet_node_declaration_delete":
		if err := svc.DeleteFleetNodeDeclaration(ctx, tenant, id); err != nil {
			return nil, err
		}
		return map[string]interface{}{"id": id, "deleted": true}, nil
	}
	return nil, api.NewUnknownToolError(name)
}

// listFleetNodeDeclarations answers as the REST list does: with a name
// argument the one declaration of that name, or the service's not found
// error. The list is never nil.
func listFleetNodeDeclarations(ctx context.Context, svc service.FleetNodeDeclarationService, tenant string, args map[string]interface{}) ([]service.FleetNodeDeclaration, error) {
	if raw, named := args["name"]; named {
		name, ok := raw.(string)
		if !ok {
			return nil, api.NewInvalidFormatMessageError("name", fmt.Sprintf("want a string, got %T", raw))
		}
		one, err := svc.GetFleetNodeDeclarationByName(ctx, tenant, name)
		if err != nil {
			return nil, err
		}
		return []service.FleetNodeDeclaration{*one}, nil
	}
	declarations, err := svc.ListFleetNodeDeclarations(ctx, tenant)
	if err != nil {
		return nil, err
	}
	if declarations == nil {
		declarations = []service.FleetNodeDeclaration{}
	}
	return declarations, nil
}

// fleetNodeDNSNamesArg decodes dns_names. A value that is not an array of
// strings is refused: a dropped name would not be reserved.
func fleetNodeDNSNamesArg(args map[string]interface{}) ([]string, error) {
	raw, ok := args["dns_names"]
	if !ok {
		return nil, nil
	}
	switch names := raw.(type) {
	case []string:
		return names, nil
	case []interface{}:
		out := make([]string, 0, len(names))
		for i, item := range names {
			name, ok := item.(string)
			if !ok {
				return nil, api.NewInvalidFormatMessageError("dns_names", fmt.Sprintf("want an array of strings, item %d is %T", i, item))
			}
			out = append(out, name)
		}
		return out, nil
	}
	return nil, api.NewInvalidFormatMessageError("dns_names", fmt.Sprintf("want an array of strings, got %T", raw))
}
