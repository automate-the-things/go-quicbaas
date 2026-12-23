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

// RecipientRoleResolver reads the roles a subject holds in a tenant.
type RecipientRoleResolver interface {
	// RecipientRoles returns the role IDs subjectID holds in tenantID now,
	// as stored on its user record. An unknown subject returns no roles and
	// a nil error.
	RecipientRoles(ctx context.Context, tenantID, subjectID string) ([]string, error)
}

// PermissionRecipientAuthorizerConfig configures a
// PermissionRecipientAuthorizer. Both fields are required.
type PermissionRecipientAuthorizerConfig struct {
	// Authorizer is the embedded node's composed RBAC and ABAC authorizer.
	Authorizer qrdbsdk.Authorizer
	// Roles reads the subject's stored roles in the tenant.
	Roles RecipientRoleResolver
}

// PermissionRecipientAuthorizer is the production RecipientAuthorizer: a
// subject receives a tenant's notifications only when go-qrdb grants it
// sdlc:read in that tenant on its stored roles. A denial answers false, and
// a check that cannot decide answers an error, so NotifyChannel skips the
// target either way. The recipient identity carries no user-id mark, so
// ABAC policies that match user-record attributes do not see them.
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
// stored roles. A subject with no roles, or one go-qrdb denies, answers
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
	roles, err := a.roles.RecipientRoles(ctx, tenantID, subjectID)
	if err != nil {
		return false, wrapError(op, ErrKindStorage, err, "roles of the subject could not be read")
	}
	if len(roles) == 0 {
		return false, nil
	}
	err = a.authz.Authorize(ctx, &qrdbsdk.Identity{
		Subject:  subjectID,
		TenantID: tenantID,
		Roles:    append([]string(nil), roles...),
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
