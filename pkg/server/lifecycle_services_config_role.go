package server

import (
	"context"
	"fmt"
	"slices"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// serviceRoleAuthorizer asks next about a service's principal with the ID
// of the role its manifest names. The launcher's subject carries that role
// by name, and go-qrdb resolves a role by its ID only.
//
// The role is looked up in the subject's tenant on every call, and the
// principal must hold it at that moment. Only that role is sent to next: the
// principal's other roles never decide a service's read. Anything the
// identity store cannot confirm refuses, and the role's name is never sent
// in place of its ID.
type serviceRoleAuthorizer struct {
	// store answers the identity store, nil while the node has none. It is
	// called on every decision, since IAM attaches after the launcher is
	// composed.
	store func() *iam.IdentityStore
	next  iam.RBACAuthorizer
}

var _ iam.RBACAuthorizer = (*serviceRoleAuthorizer)(nil)

// newServiceRoleAuthorizer resolves roles in s's identity store and leaves
// the decision to next.
func newServiceRoleAuthorizer(s *Server, next iam.RBACAuthorizer) *serviceRoleAuthorizer {
	return &serviceRoleAuthorizer{
		store: func() *iam.IdentityStore {
			// iamReady is stored after s.iamComponents, so loading it
			// first orders the reads.
			if !s.iamReady.Load() || s.iamComponents == nil {
				return nil
			}
			return s.iamComponents.GetIdentityStore()
		},
		next: next,
	}
}

// Authorize implements iam.RBACAuthorizer.
func (a *serviceRoleAuthorizer) Authorize(ctx context.Context, subject *iam.Subject, resource, action string) error {
	roleID, err := a.heldRoleID(ctx, subject)
	if err != nil {
		return err
	}
	resolved := *subject
	resolved.Roles = []string{roleID}
	return a.next.Authorize(ctx, &resolved, resource, action)
}

// heldRoleID answers the ID of the one role subject names, which its
// principal must hold now. Every refusal wraps errServiceUnenforceable.
//
// A lookup's own error is put in as text and never wrapped: noRuleNamesPath
// reads a *qrdbsdk.PermissionDeniedError in the chain as "no rule names the
// path", and a failed lookup must never be read as that.
func (a *serviceRoleAuthorizer) heldRoleID(ctx context.Context, subject *iam.Subject) (string, error) {
	if subject == nil {
		return "", fmt.Errorf("%w: no subject for the service's role", errServiceUnenforceable)
	}
	if len(subject.Roles) != 1 {
		return "", fmt.Errorf("%w: the service's subject names %d roles, want one", errServiceUnenforceable, len(subject.Roles))
	}
	name := subject.Roles[0]
	store := a.store()
	if store == nil {
		return "", fmt.Errorf("%w: no identity store to resolve role %q", errServiceUnenforceable, name)
	}
	role, err := store.GetRoleByName(ctx, subject.TenantID, name)
	if err != nil {
		return "", fmt.Errorf("%w: role %q not resolved: %s", errServiceUnenforceable, name, err.Error())
	}
	if role == nil {
		return "", fmt.Errorf("%w: role %q not resolved", errServiceUnenforceable, name)
	}
	user, err := store.GetUserByUsername(ctx, subject.TenantID, subject.ID)
	if err != nil {
		return "", fmt.Errorf("%w: principal %q not resolved: %s", errServiceUnenforceable, subject.ID, err.Error())
	}
	if user == nil {
		return "", fmt.Errorf("%w: principal %q not resolved", errServiceUnenforceable, subject.ID)
	}
	if role.ID == "" || !slices.Contains(iam.EffectiveRoleIDs(user), role.ID) {
		return "", fmt.Errorf("%w: principal %q does not hold role %q", errServiceUnenforceable, subject.ID, name)
	}
	return role.ID, nil
}
