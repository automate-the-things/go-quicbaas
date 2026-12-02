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
	"errors"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// cancellingQRDBProvisioner is an engine provisioner whose quota or
// entitlement step, when set to fail, first cancels the creation's context,
// as a request that times out mid-step would. It records the context state
// each DeleteTenant saw.
type cancellingQRDBProvisioner struct {
	cancel          context.CancelFunc
	quotasErr       error
	entitlementsErr error

	mu          sync.Mutex
	deleteCalls int
	deleteErrs  []error
}

func (p *cancellingQRDBProvisioner) CreateTenant(context.Context, string, string, string) error {
	return nil
}

func (p *cancellingQRDBProvisioner) DeleteTenant(ctx context.Context, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleteCalls++
	p.deleteErrs = append(p.deleteErrs, ctx.Err())
	return ctx.Err()
}

func (p *cancellingQRDBProvisioner) UpdateQuotas(context.Context, string, qrdbsdk.Quotas) error {
	if p.quotasErr != nil {
		p.cancel()
		return p.quotasErr
	}
	return nil
}

func (p *cancellingQRDBProvisioner) UpdateEntitlements(context.Context, string, qrdbsdk.Entitlements) error {
	if p.entitlementsErr != nil {
		p.cancel()
		return p.entitlementsErr
	}
	return nil
}

// cancellingCreateStorage fails the catalog write after cancelling the
// creation's context.
type cancellingCreateStorage struct {
	TenantStorage
	cancel context.CancelFunc
	err    error
}

func (s cancellingCreateStorage) CreateTenant(context.Context, *Tenant) error {
	s.cancel()
	return s.err
}

// TestCreateTenant_EngineRollbackOnEarlyFailure proves an early creation
// failure (engine quotas, engine entitlements, or the catalog write) removes
// the engine tenant on a context the request's cancellation does not reach.
// Otherwise the engine tenant outlives a creation that has no catalog record,
// which startup recovery cannot find.
func TestCreateTenant_EngineRollbackOnEarlyFailure(t *testing.T) {
	quotasErr := errors.New("quotas refused")
	entitlementsErr := errors.New("entitlements refused")
	catalogErr := errors.New("catalog write refused")

	cases := []struct {
		name    string
		stepErr error
		setup   func(mgr *DefaultTenantManager, prov *cancellingQRDBProvisioner, cancel context.CancelFunc, opts *CreateTenantOptions)
	}{
		{
			name:    "quotas",
			stepErr: quotasErr,
			setup: func(_ *DefaultTenantManager, prov *cancellingQRDBProvisioner, _ context.CancelFunc, opts *CreateTenantOptions) {
				prov.quotasErr = quotasErr
				opts.EngineQuotas = &qrdbsdk.Quotas{}
			},
		},
		{
			name:    "entitlements",
			stepErr: entitlementsErr,
			setup: func(_ *DefaultTenantManager, prov *cancellingQRDBProvisioner, _ context.CancelFunc, opts *CreateTenantOptions) {
				prov.entitlementsErr = entitlementsErr
				opts.EngineEntitlements = &qrdbsdk.Entitlements{}
			},
		},
		{
			name:    "catalog write",
			stepErr: catalogErr,
			setup: func(mgr *DefaultTenantManager, _ *cancellingQRDBProvisioner, cancel context.CancelFunc, _ *CreateTenantOptions) {
				mgr.storage = cancellingCreateStorage{TenantStorage: mgr.storage, cancel: cancel, err: catalogErr}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			mgr := newTestTenantManager()
			prov := &cancellingQRDBProvisioner{cancel: cancel}
			mgr.SetQRDBTenantProvisioner(prov)
			opts := CreateTenantOptions{ID: "acme-rollback", Name: "Acme"}
			tc.setup(mgr, prov, cancel, &opts)

			_, err := mgr.CreateTenant(ctx, opts)
			if !errors.Is(err, tc.stepErr) {
				t.Fatalf("CreateTenant error = %v, want it to wrap %v", err, tc.stepErr)
			}

			prov.mu.Lock()
			defer prov.mu.Unlock()
			if prov.deleteCalls != 1 {
				t.Fatalf("engine DeleteTenant called %d times, want 1", prov.deleteCalls)
			}
			if prov.deleteErrs[0] != nil {
				t.Fatalf("engine DeleteTenant ran on a done context (%v); the rollback must not follow the request's cancellation", prov.deleteErrs[0])
			}
		})
	}
}
