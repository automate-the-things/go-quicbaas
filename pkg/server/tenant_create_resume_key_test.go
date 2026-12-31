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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-qrdb/pkg/seal"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// seederFunc is a role seeder that writes no roles of its own.
type seederFunc func(ctx context.Context, tenantID string) error

func (f seederFunc) SeedBuiltInRoles(ctx context.Context, tenantID string) error {
	return f(ctx, tenantID)
}

func (seederFunc) DeleteBuiltInRoles(context.Context, string) error { return nil }

// TestCreateTenant_ResumeKeepsTheEngineKey runs creations on a real engine
// whose tenant already has its data key and a value written under it. Neither
// a retry of the same request nor another node that takes the creation over
// once its lease has ended replaces the key: the value stays readable.
func TestCreateTenant_ResumeKeepsTheEngineKey(t *testing.T) {
	const tenant = "acme"
	opts := iam.CreateTenantOptions{ID: tenant, Name: "Acme", IsolationType: qrdbsdk.TenantIsolationBarrier}
	refused := errors.New("refused")

	setup := func(t *testing.T) (first, second *iam.DefaultTenantManager, makeKey func(context.Context) error, requireKept, endLease func()) {
		t.Helper()
		s, node := newMigratableABACServer(t)
		engine := node.Services().Tenant
		storage := iam.NewMemoryStorage()
		manager := func() *iam.DefaultTenantManager {
			m := iam.NewDefaultTenantManager(storage)
			m.SetQRDBTenantProvisioner(newQRDBTenantProvisionerAdapter(engine))
			return m
		}
		data := s.tenantRoutedKVStore()
		tenantCtx := tenantctx.WithTenant(context.Background(), tenant)
		initKey := func() error {
			_, err := engine.TenantBarrierInitWithStrategy(context.Background(), tenant, nil, 0, 0, seal.StrategyNone)
			return err
		}
		makeKey = func(context.Context) error {
			if err := initKey(); err != nil {
				return err
			}
			return data.Put(tenantCtx, "probe/value", []byte("kept"))
		}
		requireKept = func() {
			t.Helper()
			got, err := data.Get(tenantCtx, "probe/value")
			require.NoError(t, err)
			require.Equal(t, "kept", string(got))
			require.ErrorIs(t, initKey(), seal.ErrAlreadyInitialized)
		}
		// No storage method lets a caller change a lease, so the record is
		// replaced with one whose lease has run out.
		endLease = func() {
			t.Helper()
			rec, err := storage.GetTenant(context.Background(), tenant)
			require.NoError(t, err)
			require.NotNil(t, rec.Provisioning)
			rec.Provisioning.LeaseUntil = time.Now().Add(-time.Minute)
			require.NoError(t, storage.DeleteTenant(context.Background(), tenant))
			require.NoError(t, storage.CreateTenant(context.Background(), rec))
		}
		return manager(), manager(), makeKey, requireKept, endLease
	}

	t.Run("retry", func(t *testing.T) {
		first, _, makeKey, requireKept, _ := setup(t)
		made, held := false, true
		first.SetRoleSeeder(seederFunc(func(ctx context.Context, _ string) error {
			if !made {
				made = true
				if err := makeKey(ctx); err != nil {
					return err
				}
			}
			if held {
				return &qrdbservice.NotLeaderError{ShardID: 1}
			}
			return nil
		}))
		_, err := first.CreateTenant(context.Background(), opts)
		require.True(t, iam.IsLeaderLoss(err), "CreateTenant error = %v, want a leader loss", err)
		requireKept()

		held = false
		_, err = first.CreateTenant(context.Background(), opts)
		require.NoError(t, err)
		requireKept()
	})

	t.Run("taken over while running", func(t *testing.T) {
		first, second, makeKey, requireKept, endLease := setup(t)
		first.SetRoleSeeder(seederFunc(func(ctx context.Context, _ string) error {
			if err := makeKey(ctx); err != nil {
				return err
			}
			_, err := second.CreateTenant(context.Background(), opts)
			var running *dberrors.QBError
			require.ErrorAs(t, err, &running)
			require.Equal(t, dberrors.ErrConflict, running.Code, "CreateTenant under a running lease = %v, want a conflict", err)
			endLease()
			_, err = second.CreateTenant(context.Background(), opts)
			require.NoError(t, err)
			return refused
		}))
		_, err := first.CreateTenant(context.Background(), opts)
		require.Error(t, err, "the overtaken creation must not report success")
		requireKept()
		stored, err := second.GetTenant(context.Background(), tenant)
		require.NoError(t, err)
		require.Nil(t, stored.Provisioning)
	})
}
