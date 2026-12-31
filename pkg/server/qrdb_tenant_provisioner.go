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

package server

import (
	"context"
	"errors"

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// qrdbTenantProvisionerAdapter adapts a qrdb ServiceTenantServicer
// (= tenant.TenantServicer) to the iam.QRDBTenantProvisioner interface.
// It is injected into the iam.DefaultTenantManager so that CreateTenant
// and DeleteTenant in the BaaS IAM layer trigger the corresponding
// engine-side lifecycle (per-tenant barrier init, DEK, quota bootstrap)
// atomically before any BaaS-layer metadata is persisted.
type qrdbTenantProvisionerAdapter struct {
	svc qrdbsdk.ServiceTenantServicer
}

// Compile-time assertion.
var _ iam.QRDBTenantProvisioner = (*qrdbTenantProvisionerAdapter)(nil)
var _ iam.QRDBTenantProber = (*qrdbTenantProvisionerAdapter)(nil)

// newQRDBTenantProvisionerAdapter wraps svc as an iam.QRDBTenantProvisioner.
func newQRDBTenantProvisionerAdapter(svc qrdbsdk.ServiceTenantServicer) iam.QRDBTenantProvisioner {
	return &qrdbTenantProvisionerAdapter{svc: svc}
}

// EngineTenant reports whether the qrdb engine holds a live tenant id, and its
// name.
func (a *qrdbTenantProvisionerAdapter) EngineTenant(ctx context.Context, id string) (string, bool, error) {
	info, err := a.svc.GetTenant(ctx, id)
	if errors.Is(err, qrdbsdk.ErrTenantMissing) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return info.Name, true, nil
}

// RenameEngineTenant gives the qrdb engine tenant id the display name name.
func (a *qrdbTenantProvisionerAdapter) RenameEngineTenant(ctx context.Context, id, name string) error {
	_, err := a.svc.UpdateTenant(ctx, id, qrdbtenant.TenantPatch{Name: name})
	return err
}

// CreateTenant calls the qrdb engine's TenantServicer.CreateTenant,
// initialising the per-tenant barrier, DEK, and quota in the engine.
// isolationType is cast to tenant.IsolationType; an empty string uses the
// engine default (IsolationBarrier).
func (a *qrdbTenantProvisionerAdapter) CreateTenant(ctx context.Context, id, name, isolationType string) error {
	_, err := a.svc.CreateTenant(ctx, id, name, qrdbsdk.TenantIsolationType(isolationType))
	return err
}

// DeleteTenant calls the qrdb engine's TenantServicer.DeleteTenant,
// destroying the per-tenant barrier and purging its DEK.
func (a *qrdbTenantProvisionerAdapter) DeleteTenant(ctx context.Context, id string) error {
	return a.svc.DeleteTenant(ctx, id)
}

// UpdateQuotas updates the engine-side resource quotas for the tenant.
func (a *qrdbTenantProvisionerAdapter) UpdateQuotas(ctx context.Context, id string, quotas qrdbsdk.Quotas) error {
	_, err := a.svc.UpdateQuotas(ctx, id, &quotas)
	return err
}

// UpdateEntitlements updates the engine-side feature entitlements for the tenant.
func (a *qrdbTenantProvisionerAdapter) UpdateEntitlements(ctx context.Context, id string, entitlements qrdbsdk.Entitlements) error {
	_, err := a.svc.UpdateEntitlements(ctx, id, &entitlements)
	return err
}
