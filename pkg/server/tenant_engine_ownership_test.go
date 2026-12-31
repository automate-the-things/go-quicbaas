//go:build !integration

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
	"testing"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// racingProvisioner has another caller create the tenant directly in the
// engine just before the IAM creation's engine create.
type racingProvisioner struct {
	iam.QRDBTenantProvisioner
	iam.QRDBTenantProber
	engine qrdbsdk.ServiceTenantServicer
}

func (r racingProvisioner) CreateTenant(ctx context.Context, id, name, isolation string) error {
	if _, err := r.engine.CreateTenant(ctx, id, "Theirs", ""); err != nil {
		return err
	}
	return r.QRDBTenantProvisioner.CreateTenant(ctx, id, name, isolation)
}

// TestTenantEngineOwnership_RealEngine runs the IAM tenant lifecycle on a real
// engine: a created tenant carries the requested name in the engine, and a
// tenant made directly through the engine's service survives an IAM DELETE
// and an IAM create of its ID.
func TestTenantEngineOwnership_RealEngine(t *testing.T) {
	ctx := context.Background()
	_, node := newMigratableABACServer(t)
	engine := node.Services().Tenant
	adapter := newQRDBTenantProvisionerAdapter(engine)
	manager := func(p iam.QRDBTenantProvisioner) *iam.DefaultTenantManager {
		m := iam.NewDefaultTenantManager(iam.NewMemoryStorage())
		m.SetQRDBTenantProvisioner(p)
		return m
	}
	requireTheirs := func(id string) {
		t.Helper()
		info, err := engine.GetTenant(ctx, id)
		require.NoError(t, err, "the engine tenant made through the engine's service is gone")
		require.Equal(t, "Theirs", info.Name)
	}

	t.Run("created tenant carries the requested name", func(t *testing.T) {
		m := manager(adapter)
		_, err := m.CreateTenant(ctx, iam.CreateTenantOptions{ID: "acme", Name: "Acme"})
		require.NoError(t, err)
		info, err := engine.GetTenant(ctx, "acme")
		require.NoError(t, err)
		require.Equal(t, "Acme", info.Name)

		require.NoError(t, m.DeleteTenant(ctx, "acme"))
		_, err = engine.GetTenant(ctx, "acme")
		require.ErrorIs(t, err, qrdbsdk.ErrTenantMissing, "the IAM tenant's engine tenant was not deleted")
	})

	t.Run("engine-made tenant survives IAM DELETE and create", func(t *testing.T) {
		m := manager(adapter)
		_, err := engine.CreateTenant(ctx, "direct", "Theirs", "")
		require.NoError(t, err)

		err = m.DeleteTenant(ctx, "direct")
		require.True(t, dberrors.IsNotFound(err), "DeleteTenant error = %v, want not found", err)
		requireTheirs("direct")

		_, err = m.CreateTenant(ctx, iam.CreateTenantOptions{ID: "direct", Name: "Mine"})
		require.Equal(t, dberrors.ErrAlreadyExists, dberrors.Code(err), "CreateTenant error = %v", err)
		requireTheirs("direct")
		_, err = m.TenantRecord(ctx, "direct")
		require.True(t, dberrors.IsNotFound(err), "TenantRecord error = %v, want no record", err)
	})

	t.Run("engine create between probe and create", func(t *testing.T) {
		m := manager(racingProvisioner{
			QRDBTenantProvisioner: adapter,
			QRDBTenantProber:      adapter.(iam.QRDBTenantProber),
			engine:                engine,
		})
		_, err := m.CreateTenant(ctx, iam.CreateTenantOptions{ID: "raced", Name: "Mine"})
		require.Equal(t, dberrors.ErrAlreadyExists, dberrors.Code(err), "CreateTenant error = %v", err)
		requireTheirs("raced")
		_, err = m.TenantRecord(ctx, "raced")
		require.True(t, dberrors.IsNotFound(err), "TenantRecord error = %v, want no record", err)
	})
}
