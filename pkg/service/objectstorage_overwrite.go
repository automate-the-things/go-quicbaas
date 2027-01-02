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

package service

import (
	"context"
	"errors"
	"fmt"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// Permission a caller needs, besides the one of the call itself, to replace
// an object that exists. Replacing removes the object's content for good, so
// it is the permission to delete it; go-qrdb, which owns the object
// permissions, has none of its own for an overwrite.
const (
	objectOverwriteResource = "objstore"
	objectOverwriteAction   = "delete"
)

// ObjectStorageOption configures the object storage service.
type ObjectStorageOption func(*objectStorageService)

// WithObjectOverwriteAuthorizer sets the authorizer that decides whether a
// caller may replace an existing object. A caller it denies can still create
// objects. With none, as in a process that checks no permissions, every
// caller the transport admitted may replace its tenant's objects.
func WithObjectOverwriteAuthorizer(authz qrdbsdk.Authorizer) ObjectStorageOption {
	return func(s *objectStorageService) { s.overwriteAuthz = authz }
}

// mayOverwrite reports whether the caller bound to ctx may replace an object
// of tenantID. The state backend and the OCI registry authorize their own
// writes, and a system context is the process itself. A caller with no
// identity may only create: a transport can pass on a remote caller without
// one. A decision that could not be made is an unavailable error.
func (s *objectStorageService) mayOverwrite(ctx context.Context, op, tenantID string) (bool, error) {
	if s.overwriteAuthz == nil || auth.IsSystemContext(ctx) ||
		objectscope.IsStateScope(ctx) || objectscope.IsRegistryScope(ctx) {
		return true, nil
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return false, nil
	}
	if tenantID == "" {
		tenantID = tenantctx.SystemTenantID
	}
	err := s.overwriteAuthz.Authorize(tenantctx.WithTenant(ctx, tenantID), identity, objectOverwriteResource, objectOverwriteAction)
	if err == nil {
		return true, nil
	}
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	if errors.As(err, &rbacDenied) || errors.As(err, &abacDenied) {
		return false, nil
	}
	return false, &dberrors.QBError{Code: dberrors.ErrUnavailable, Op: op,
		Err: fmt.Errorf("%s:%s could not be checked: %w", objectOverwriteResource, objectOverwriteAction, err)}
}

// refuseOverwrite is the answer to a create-only put of a key that holds an
// object.
func (s *objectStorageService) refuseOverwrite(op, key string) error {
	if s.metrics != nil && s.metrics.operationErrors != nil {
		s.metrics.operationErrors.WithLabelValues("put_object", "already_exists").Inc()
	}
	return api.NewAlreadyExistsError(op, "object", key)
}
