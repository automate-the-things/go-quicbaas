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

package iam

import (
	"context"
	"encoding/json"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// RoleBinding grants a role within a tenant scope. It is go-qrdb's own
// binding type, so a binding read here is the one go-qrdb stores.
type RoleBinding = qrdbsdk.RoleBinding

// Wire method names on the quicbaas.IAM.User service.
const (
	userListRoleBindingsMethod  = "ListRoleBindings"
	userAddRoleBindingMethod    = "AddRoleBinding"
	userRemoveRoleBindingMethod = "RemoveRoleBinding"
)

// UserRoleBindingClient lists, adds and removes a user's tenant-scoped
// role bindings.
type UserRoleBindingClient interface {
	// List returns the user's role bindings.
	List(ctx context.Context, tenantID, userID string) ([]RoleBinding, error)

	// Add grants the user the binding's role. A blank b.TenantID scopes
	// the binding to the user's own tenant.
	Add(ctx context.Context, tenantID, userID string, b RoleBinding) error

	// Remove revokes the binding from the user. A blank b.TenantID names
	// the user's own tenant.
	Remove(ctx context.Context, tenantID, userID string, b RoleBinding) error
}

// userRoleBindingRequest is the request of every role-binding verb.
// RoleID and BindingTenantID are omitted on List; a blank BindingTenantID
// means the user's tenant.
type userRoleBindingRequest struct {
	TenantID        string `json:"tenant_id"`
	UserID          string `json:"user_id"`
	RoleID          string `json:"role_id,omitempty"`
	BindingTenantID string `json:"binding_tenant_id,omitempty"`
}

// userRoleBindingsResponse is the List reply.
type userRoleBindingsResponse struct {
	RoleBindings []RoleBinding `json:"role_bindings"`
}

type userRoleBindingClient struct {
	transport transport.Transport
}

// NewUserRoleBindingClient returns a role-binding client over t, or nil
// for a nil transport.
func NewUserRoleBindingClient(t transport.Transport) UserRoleBindingClient {
	if t == nil {
		return nil
	}
	return &userRoleBindingClient{transport: t}
}

func validateUserRoleBindingTarget(ctx context.Context, op string, tenantID, userID string) error {
	if ctx == nil {
		return errors.NewInvalidInput(op, "context is required")
	}
	if tenantID == "" {
		return errors.NewInvalidInput(op, "tenant ID is required")
	}
	if userID == "" {
		return errors.NewInvalidInput(op, "user ID is required")
	}
	return nil
}

// List returns the user's role bindings.
func (c *userRoleBindingClient) List(ctx context.Context, tenantID, userID string) ([]RoleBinding, error) {
	const op = "iam.user.ListRoleBindings"
	if err := validateUserRoleBindingTarget(ctx, op, tenantID, userID); err != nil {
		return nil, err
	}
	resp, err := c.transport.Request(ctx, userServiceName, userListRoleBindingsMethod, &userRoleBindingRequest{
		TenantID: tenantID,
		UserID:   userID,
	})
	if err != nil {
		return nil, err
	}
	return decodeUserRoleBindings(op, resp)
}

// Add grants the user the binding's role.
func (c *userRoleBindingClient) Add(ctx context.Context, tenantID, userID string, b RoleBinding) error {
	return c.mutate(ctx, "iam.user.AddRoleBinding", userAddRoleBindingMethod, tenantID, userID, b)
}

// Remove revokes the binding from the user.
func (c *userRoleBindingClient) Remove(ctx context.Context, tenantID, userID string, b RoleBinding) error {
	return c.mutate(ctx, "iam.user.RemoveRoleBinding", userRemoveRoleBindingMethod, tenantID, userID, b)
}

func (c *userRoleBindingClient) mutate(ctx context.Context, op, method, tenantID, userID string, b RoleBinding) error {
	if err := validateUserRoleBindingTarget(ctx, op, tenantID, userID); err != nil {
		return err
	}
	if b.RoleID == "" {
		return errors.NewInvalidInput(op, "role ID is required")
	}
	resp, err := c.transport.Request(ctx, userServiceName, method, &userRoleBindingRequest{
		TenantID:        tenantID,
		UserID:          userID,
		RoleID:          b.RoleID,
		BindingTenantID: b.TenantID,
	})
	if err != nil {
		return err
	}
	if !isUserSuccessResponse(resp) {
		return errors.NewInternal(op, "role binding operation failed")
	}
	return nil
}

// decodeUserRoleBindings reads the List reply, typed or a map from REST/MCP.
func decodeUserRoleBindings(op string, resp interface{}) ([]RoleBinding, error) {
	switch r := resp.(type) {
	case nil:
		return []RoleBinding{}, nil
	case *userRoleBindingsResponse:
		if r == nil || r.RoleBindings == nil {
			return []RoleBinding{}, nil
		}
		return r.RoleBindings, nil
	case userRoleBindingsResponse:
		if r.RoleBindings == nil {
			return []RoleBinding{}, nil
		}
		return r.RoleBindings, nil
	case map[string]interface{}:
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, errors.NewInternal(op, "unexpected role bindings response")
		}
		var out userRoleBindingsResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, errors.NewInternal(op, "unexpected role bindings response")
		}
		if out.RoleBindings == nil {
			return []RoleBinding{}, nil
		}
		return out.RoleBindings, nil
	}
	return nil, errors.NewInternal(op, "unexpected role bindings response")
}
