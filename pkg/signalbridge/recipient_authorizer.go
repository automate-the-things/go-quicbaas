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

package signalbridge

import (
	"context"
	"errors"
	"maps"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// recipientResource and recipientAction name the permission a recipient
// must hold in the tenant to receive its notifications: sdlc:read, which
// the Admin and Operator roles hold by default.
const (
	recipientResource = "sdlc"
	recipientAction   = "read"
)

// RecipientRoleResolver reads what a subject's user record grants it in a
// tenant.
type RecipientRoleResolver interface {
	// RecipientGrants returns the role IDs and the attributes stored on
	// subjectID's user record in tenantID now. An unknown subject, and an
	// account that may not log in, return none of either and a nil error.
	RecipientGrants(ctx context.Context, tenantID, subjectID string) (roles []string, attributes map[string]string, err error)
}

// PermissionRecipientAuthorizerConfig configures a
// PermissionRecipientAuthorizer. Both fields are required.
type PermissionRecipientAuthorizerConfig struct {
	// Authorizer is the embedded node's composed RBAC and ABAC authorizer.
	Authorizer qrdbsdk.Authorizer
	// Roles reads the subject's stored roles and attributes in the tenant.
	Roles RecipientRoleResolver
}

// PermissionRecipientAuthorizer is the production RecipientAuthorizer: a
// subject receives a tenant's notifications only when go-qrdb grants it
// sdlc:read in that tenant on its stored roles. The recipient identity
// carries the user record's attributes, so an ABAC policy that denies on a
// user attribute denies the recipient too. A denial answers false, and a
// check that cannot decide answers an error, so NotifyChannel skips the
// target either way.
type PermissionRecipientAuthorizer struct {
	authz qrdbsdk.Authorizer
	roles RecipientRoleResolver
}

var _ notify.RecipientAuthorizer = (*PermissionRecipientAuthorizer)(nil)

// NewPermissionRecipientAuthorizer returns an authorizer over cfg,
// refusing a missing Authorizer or Roles.
func NewPermissionRecipientAuthorizer(cfg PermissionRecipientAuthorizerConfig) (*PermissionRecipientAuthorizer, error) {
	const op = "signalbridge.NewPermissionRecipientAuthorizer"
	if cfg.Authorizer == nil {
		return nil, newError(op, ErrKindInvalidInput, "authorizer is required")
	}
	if cfg.Roles == nil {
		return nil, newError(op, ErrKindInvalidInput, "role resolver is required")
	}
	return &PermissionRecipientAuthorizer{authz: cfg.Authorizer, roles: cfg.Roles}, nil
}

// MayReceive reports whether subjectID holds sdlc:read in tenantID on its
// stored roles and attributes. A subject with no roles, or one go-qrdb denies, answers
// false with a nil error; a failed role lookup or a check that cannot
// decide answers false with an error. The decision is made in tenantID
// whatever tenant ctx carries: tenantID is bound to the context before the
// role lookup and go-qrdb's check.
func (a *PermissionRecipientAuthorizer) MayReceive(ctx context.Context, tenantID, subjectID string) (bool, error) {
	const op = "signalbridge.PermissionRecipientAuthorizer.MayReceive"
	if tenantID == "" {
		return false, newError(op, ErrKindInvalidInput, "tenant id is required")
	}
	if subjectID == "" {
		return false, newError(op, ErrKindInvalidInput, "subject id is required")
	}
	ctx = tenantctx.WithTenant(ctx, tenantID)
	roles, attributes, err := a.roles.RecipientGrants(ctx, tenantID, subjectID)
	if err != nil {
		return false, wrapError(op, ErrKindStorage, err, "grants of the subject could not be read")
	}
	if len(roles) == 0 {
		return false, nil
	}
	err = a.authz.Authorize(ctx, &qrdbsdk.Identity{
		Subject:    subjectID,
		TenantID:   tenantID,
		Roles:      append([]string(nil), roles...),
		Attributes: maps.Clone(attributes),
	}, recipientResource, recipientAction)
	if err == nil {
		return true, nil
	}
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	if errors.As(err, &rbacDenied) || errors.As(err, &abacDenied) {
		return false, nil
	}
	return false, wrapError(op, ErrKindUnauthorized, err, "permission of the subject could not be checked")
}
