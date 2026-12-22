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
	stderrors "errors"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// RoleCeilingDeniedError is returned when a role definition or a user write
// naming roles would grant a permission the caller does not hold in the target
// tenant (#2866). Cause is the pkg/iam role-ceiling error; its text is fixed
// and names no permission. It carries no build tag: toolErrorCode, which every
// build compiles, classifies it.
type RoleCeilingDeniedError struct {
	Cause error
}

func (e *RoleCeilingDeniedError) Error() string {
	if e.Cause == nil {
		return "role ceiling denied"
	}
	return e.Cause.Error()
}

// Unwrap returns the pkg/iam role-ceiling error.
func (e *RoleCeilingDeniedError) Unwrap() error { return e.Cause }

// ErrorCode classifies the refusal for toolErrorCode (ClassifiedError): a
// refusal is forbidden, no identity unauthorized, and no authorizer or one
// that could not decide unavailable. Anything else is forbidden, so the check
// never fails open.
func (e *RoleCeilingDeniedError) ErrorCode() qberrors.ErrorCode {
	var unauthenticated *iam.RoleCeilingUnauthenticatedError
	var unavailable *iam.RoleCeilingUnavailableError
	switch {
	case stderrors.As(e.Cause, &unauthenticated):
		return qberrors.ErrUnauthorized
	case stderrors.As(e.Cause, &unavailable):
		return qberrors.ErrUnavailable
	case iam.RoleCeilingUndecided(e.Cause):
		// The authorizer could not decide (RoleAssignmentDeniedError
		// classifies its cause alike): unavailable, never forbidden.
		return qberrors.ErrUnavailable
	default:
		return qberrors.ErrForbidden
	}
}
