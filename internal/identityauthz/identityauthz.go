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

// Package identityauthz carries one question between the packages of this
// project: may a verified identity, as it stands, perform an action on a
// resource. The server, the service and the embedded SDK transport pass the
// question on by asserting Authorizer, so none of them exports a name for it.
package identityauthz

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// Authorizer decides for a verified identity with everything it carries: its
// attributes and scope permissions too.
type Authorizer interface {
	// AuthorizeIdentity returns nil when identity may perform action on
	// resource in the tenant bound to ctx, and the denial or the failure to
	// decide otherwise.
	AuthorizeIdentity(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error
}

// UnavailableError reports that nothing can decide for an identity. The
// caller is refused.
type UnavailableError struct{}

// Error implements the error interface.
func (e *UnavailableError) Error() string {
	return "no authorizer can decide for an identity"
}

// RequiredError refuses an identity that is nil or names no subject: nobody
// can be granted anything.
type RequiredError struct{}

// Error implements the error interface.
func (e *RequiredError) Error() string {
	return "an identity with a subject is required"
}

// Ask puts the question to next, the part that is asked after the caller. An
// identity without a subject is refused with RequiredError and next is not
// asked; a next that is nil or no Authorizer is UnavailableError.
func Ask(ctx context.Context, next any, identity *qrdbsdk.Identity, resource, action string) error {
	if identity == nil || identity.Subject == "" {
		return &RequiredError{}
	}
	authorizer, ok := next.(Authorizer)
	if !ok {
		return &UnavailableError{}
	}
	return authorizer.AuthorizeIdentity(ctx, identity, resource, action)
}
