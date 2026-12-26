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

//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dscLookup adapts a (tenant, ok) lookup to the store router's lookup: no
// tenant is system scope and the lookup never fails.
func dscLookup(f func(context.Context) (string, bool)) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		tid, _ := f(ctx)
		return tid, nil
	}
}

// dscIdentity binds an authenticated go-qrdb identity in tenantID.
func dscIdentity(ctx context.Context, tenantID string) context.Context {
	return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: tenantID})
}

// dscFromFails is a tenant source that answers err.
func dscFromFails(err error) func(context.Context, string) (string, error) {
	return func(context.Context, string) (string, error) { return "", err }
}

func TestCredentialTenantScope_Resolves(t *testing.T) {
	bg := context.Background()
	tests := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"the system binding is system scope", tenantctx.WithSystem(bg), ""},
		{"the central binding", tenantctx.WithTenant(bg, "tenant-a"), "tenant-a"},
		{"the identity alone", dscIdentity(bg, "tenant-a"), "tenant-a"},
		{"a binding the identity agrees with", dscIdentity(tenantctx.WithTenant(bg, "tenant-a"), "tenant-a"), "tenant-a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tid, err := credentialTenantScope(tc.ctx)
			require.NoError(t, err)
			require.Equal(t, tc.want, tid)
		})
	}
}

func TestCredentialTenantScope_RefusesWhatIsNotAConfirmedMissingTenant(t *testing.T) {
	bg := context.Background()
	missing := &tenantctx.MissingTenantError{Operation: credentialTenantOp}
	other := errors.New("tenant source unavailable")
	tests := []struct {
		name string
		ctx  context.Context
		from func(context.Context, string) (string, error)
		want error
	}{
		{"a binding present and a missing-tenant error", tenantctx.WithTenant(bg, "tenant-a"), dscFromFails(missing), missing},
		{"a binding present and another error", tenantctx.WithTenant(bg, "tenant-a"), dscFromFails(other), other},
		{"the system binding present and an error", tenantctx.WithSystem(bg), dscFromFails(other), other},
		{"an identity present and a missing-tenant error", dscIdentity(bg, "tenant-a"), dscFromFails(missing), missing},
		{"no binding and another error", bg, dscFromFails(other), other},
		{"no binding and a missing-tenant error", bg, dscFromFails(missing), missing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tid, err := resolveCredentialTenant(tc.ctx, tc.from)
			require.ErrorIs(t, err, tc.want)
			require.Empty(t, tid)
		})
	}

	t.Run("no tenant anywhere is refused, never system scope", func(t *testing.T) {
		tid, err := credentialTenantScope(bg)
		var missingErr *tenantctx.MissingTenantError
		require.ErrorAs(t, err, &missingErr)
		require.Empty(t, tid)
	})
}

func TestCredentialTenantScope_ConflictingBindingIsCrossTenant(t *testing.T) {
	bg := context.Background()
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{"two tenants", dscIdentity(tenantctx.WithTenant(bg, "tenant-a"), "tenant-b")},
		{"the system binding over a tenant identity", dscIdentity(tenantctx.WithSystem(bg), "tenant-b")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := credentialTenantScope(tc.ctx)
			var cross *tenantctx.CrossTenantError
			require.ErrorAs(t, err, &cross)
			tid, ok := credentialTenant(tc.ctx)
			require.False(t, ok)
			require.Empty(t, tid)
		})
	}
}

// A generate whose tenant does not resolve is refused and never reaches the
// system credential service.
func TestDynamicSecretCredentials_UnresolvedTenantNeverWritesSystemStore(t *testing.T) {
	bg := context.Background()
	reg := buildTestBarrierRegistry(t)
	tests := []struct {
		name   string
		ctx    context.Context
		lookup func(context.Context) (string, error)
	}{
		{"a conflicting binding", dscIdentity(tenantctx.WithTenant(bg, "tenant-a"), "tenant-b"), credentialTenantScope},
		{"a binding present and an error", tenantctx.WithTenant(bg, "tenant-a"), func(ctx context.Context) (string, error) {
			return resolveCredentialTenant(ctx, dscFromFails(errors.New("tenant source unavailable")))
		}},
		{"no tenant and no identity", bg, credentialTenantScope},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			system := &dscTrackingSystemStore{}
			gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, system, tc.lookup))
			require.NoError(t, err)
			_, err = gen.Generate(tc.ctx, dscRole())
			require.Error(t, err)
			system.mu.Lock()
			defer system.mu.Unlock()
			require.Zero(t, system.calls, "the credential was written to the system store")
		})
	}

	t.Run("an explicit system binding goes to the system store", func(t *testing.T) {
		system := &dscTrackingSystemStore{}
		gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, system, credentialTenantScope))
		require.NoError(t, err)
		_, err = gen.Generate(tenantctx.WithSystem(bg), dscRole())
		require.NoError(t, err)
		system.mu.Lock()
		defer system.mu.Unlock()
		require.NotZero(t, system.calls)
	})
}

// A credential read whose tenant does not resolve is refused before it is
// routed; a system-scope read is passed through.
func TestRefuseUnresolvedCredentialTenant(t *testing.T) {
	bg := context.Background()
	calls := 0
	retrieve := refuseUnresolvedCredentialTenant(func(context.Context, string) ([]byte, error) {
		calls++
		return []byte("v"), nil
	})

	_, err := retrieve(dscIdentity(tenantctx.WithTenant(bg, "tenant-a"), "tenant-b"), "name")
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, err, &cross)
	require.Zero(t, calls, "a refused read reached the store")

	v, err := retrieve(bg, "name")
	require.NoError(t, err)
	require.Equal(t, []byte("v"), v)
	require.Equal(t, 1, calls)
}
