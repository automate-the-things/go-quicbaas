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

package iam

import (
	"encoding/json"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// AdminLimits is the part of AdminConstraints a server stores with an admin
// assignment, under the names the server uses. A nil field was not set.
type AdminLimits struct {
	// DeniedPermissions are the permissions the assignment never grants.
	DeniedPermissions []string `json:"denied_permissions,omitempty"`

	// ResourceScopes are the resources the assignment is limited to.
	ResourceScopes []AdminResourceScope `json:"resource_scopes,omitempty"`
}

// AdminResourceScope limits an admin assignment to the resources of one type
// that match a pattern.
type AdminResourceScope struct {
	ResourceType    string `json:"resource_type"`
	ResourcePattern string `json:"resource_pattern"`
}

// Limits returns the denied permissions and resource scopes c asks for. It is
// the one mapping every transport uses. A constraint no server stores is
// refused with an AdminAssignmentFieldNotStoredError: leaving it out would
// store a limit weaker than the one the caller asked for.
func (c *AdminConstraints) Limits() (*AdminLimits, error) {
	if fields := c.unstoredFields(); len(fields) > 0 {
		return nil, &AdminAssignmentFieldNotStoredError{Fields: fields}
	}
	limits := &AdminLimits{}
	if c == nil {
		return limits, nil
	}
	for _, op := range c.DeniedOperations {
		if op != "" {
			limits.DeniedPermissions = append(limits.DeniedPermissions, op)
		}
	}
	for _, f := range c.ResourceFilters {
		limits.ResourceScopes = append(limits.ResourceScopes, AdminResourceScope{
			ResourceType:    f.Type,
			ResourcePattern: f.Pattern,
		})
	}
	return limits, nil
}

// unstoredFields names the constraints set on c that no server stores.
func (c *AdminConstraints) unstoredFields() []string {
	if c == nil {
		return nil
	}
	var fields []string
	if len(c.TimeWindows) > 0 {
		fields = append(fields, "constraints.time_windows")
	}
	if len(c.IPAllowlist) > 0 {
		fields = append(fields, "constraints.ip_allowlist")
	}
	if c.MaxDailyOperations != 0 {
		fields = append(fields, "constraints.max_daily_operations")
	}
	if c.RequireTicket {
		fields = append(fields, "constraints.require_ticket")
	}
	if len(c.AllowedOperations) > 0 {
		fields = append(fields, "constraints.allowed_operations")
	}
	for _, f := range c.ResourceFilters {
		if len(f.Tags) > 0 {
			fields = append(fields, "constraints.resource_filters.tags")
			break
		}
	}
	return fields
}

// DecodeAdminLimits is Limits for a transport that holds the request as a
// decoded JSON object: constraints is the value of its "constraints" field,
// nil when the request has none.
func DecodeAdminLimits(op string, constraints interface{}) (*AdminLimits, error) {
	if constraints == nil {
		return &AdminLimits{}, nil
	}
	raw, err := json.Marshal(constraints)
	if err != nil {
		return nil, errors.NewInvalidInput(op, "constraints cannot be encoded")
	}
	var c *AdminConstraints
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.NewInvalidInput(op, "constraints is not an admin constraints object")
	}
	return c.Limits()
}

// ApplyAdminLimits is DecodeAdminLimits for a transport that sends body itself:
// it replaces the "constraints" field with the fields the server reads,
// denied_permissions and resource_scopes. A body without constraints is left
// as it is.
func ApplyAdminLimits(op string, body map[string]interface{}) error {
	limits, err := DecodeAdminLimits(op, body["constraints"])
	if err != nil {
		return err
	}
	delete(body, "constraints")
	if len(limits.DeniedPermissions) > 0 {
		denied := make([]interface{}, len(limits.DeniedPermissions))
		for i, p := range limits.DeniedPermissions {
			denied[i] = p
		}
		body["denied_permissions"] = denied
	}
	if len(limits.ResourceScopes) > 0 {
		scopes := make([]interface{}, len(limits.ResourceScopes))
		for i, s := range limits.ResourceScopes {
			scopes[i] = map[string]interface{}{
				"resource_type":    s.ResourceType,
				"resource_pattern": s.ResourcePattern,
			}
		}
		body["resource_scopes"] = scopes
	}
	return nil
}

// checkAdminAssignmentFieldsStored refuses an admin assignment create or
// update that asks for a limit no server stores. It returns nil when there is
// none, and otherwise an AdminAssignmentFieldNotStoredError naming the fields.
func checkAdminAssignmentFieldsStored(requiresMFA, requiresApproval bool, approverIDs []string, c *AdminConstraints) error {
	var fields []string
	if requiresMFA {
		fields = append(fields, "requires_mfa")
	}
	if requiresApproval {
		fields = append(fields, "requires_approval")
	}
	if len(approverIDs) > 0 {
		fields = append(fields, "approver_ids")
	}
	fields = append(fields, c.unstoredFields()...)
	if len(fields) == 0 {
		return nil
	}
	return &AdminAssignmentFieldNotStoredError{Fields: fields}
}
