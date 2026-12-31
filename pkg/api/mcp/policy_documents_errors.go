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
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy/documents"
)

// policyDocumentErrorClasses classifies the policy documents service's
// sentinels, in order: the first match wins. They are the classes the
// embedded SDK transport gives the same sentinels, so a caller sees one
// answer on every transport.
var policyDocumentErrorClasses = []struct {
	err  error
	code qberrors.ErrorCode
}{
	{documents.ErrUnavailable, qberrors.ErrUnavailable},
	{policy.ErrNotFound, qberrors.ErrNotFound},
	{policy.ErrStaleVersion, qberrors.ErrPreconditionFailed},
	{policy.ErrWrongTenant, qberrors.ErrForbidden},
	{policy.ErrOwnedKind, qberrors.ErrForbidden},
	{policy.ErrSystemKind, qberrors.ErrForbidden},
	{policy.ErrTenantRequired, qberrors.ErrInvalidInput},
	{policy.ErrUnknownKind, qberrors.ErrInvalidInput},
	{policy.ErrIAMKind, qberrors.ErrInvalidInput},
	{policy.ErrInvalidSpec, qberrors.ErrInvalidInput},
	{policy.ErrInvalidDoc, qberrors.ErrInvalidInput},
	{policy.ErrEmptyKind, qberrors.ErrInvalidInput},
}

// policyDocumentErrorClass reports the class of a policy documents error.
func policyDocumentErrorClass(err error) (qberrors.ErrorCode, bool) {
	for _, class := range policyDocumentErrorClasses {
		if stderrors.Is(err, class.err) {
			return class.code, true
		}
	}
	return 0, false
}
