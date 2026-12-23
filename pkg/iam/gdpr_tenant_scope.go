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

package iam

import (
	"context"
	"strings"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// idNamesOtherTenant reports whether id is tenant-encoded for a tenant other
// than caller. An id with no tenant prefix returns false: whose it is, is
// decided on the stored record.
func idNamesOtherTenant(id, caller string) bool {
	if !strings.Contains(id, tenantIDSeparator) {
		return false
	}
	tenantID, _ := decodeTenantID(id)
	return tenantID != caller
}

// exportInCallerTenant reads the export request exportID for the caller's
// authenticated tenant, taken from ctx. A context with no tenant is refused
// as forbidden. A request of any other tenant answers with the error storage
// gives for an unknown ID, so a caller cannot tell another tenant's record
// from one that does not exist. The caller holds m.mu.
func (m *GDPRManager) exportInCallerTenant(ctx context.Context, op, exportID string) (*DataExportRequest, error) {
	caller, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return nil, err
	}
	notFound := &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.export.get"}
	if idNamesOtherTenant(exportID, caller) {
		return nil, notFound
	}
	request, err := m.deps.DataExportStorage.GetExportRequest(ctx, exportID)
	if err != nil {
		return nil, err
	}
	if request.TenantID != caller {
		return nil, notFound
	}
	return request, nil
}

// deletionInCallerTenant reads the deletion request deletionID for the
// caller's authenticated tenant, taken from ctx. A context with no tenant is
// refused as forbidden. A request of any other tenant answers with the error
// storage gives for an unknown ID, so a caller cannot tell another tenant's
// record from one that does not exist. The caller holds m.mu.
func (m *GDPRManager) deletionInCallerTenant(ctx context.Context, op, deletionID string) (*DataDeletionRequest, error) {
	caller, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return nil, err
	}
	notFound := &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.deletion.get"}
	if idNamesOtherTenant(deletionID, caller) {
		return nil, notFound
	}
	request, err := m.deps.DeletionStorage.GetDeletionRequest(ctx, deletionID)
	if err != nil {
		return nil, err
	}
	if request.TenantID != caller {
		return nil, notFound
	}
	return request, nil
}
