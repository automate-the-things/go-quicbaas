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

//go:build !integration && raft

package server

import (
	"context"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// A tenant's generated credential is written to the tenant's barrier, so the
// direct credential read (the guarded node credential service every direct
// transport serves) checks its lease in that tenant and reads the value and
// its versions from that tenant's store, never from the system store.
func TestGuardCredentialServicer_TenantCredentialReadsTheTenantStore(t *testing.T) {
	ctx := context.Background()
	reg := buildTestBarrierRegistry(t)
	strategy, err := qrdbsdk.NewSoftwareStrategy([]byte("tenant-a-pass"))
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, "tenant-a", qrdbsdk.NewMemoryBackend(), qrdbsdk.BarrierConfig{}, strategy)
	require.NoError(t, err)
	creds, err := qrdbsdk.CredentialsFor([]byte("tenant-a-pass"))
	require.NoError(t, err)
	defer creds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, creds))

	stores := dynamicCredentialStores(reg, nil, credentialTenantScope)
	gen, err := credstore.NewGenerator(stores)
	require.NoError(t, err)
	ctxA := tenantctx.WithTenant(ctx, "tenant-a")
	cred, err := gen.Generate(ctxA, dscRole())
	require.NoError(t, err)
	name := credstore.ReferenceName(cred.CredentialID)

	leases := newDSCLeases()
	leases.activate(cred.CredentialID)
	system := newDSCMapCredentials()
	guarded := &leaseGuardedCredentialServicer{
		ServiceCredentialServicer: system,
		validator:                 func() service.DynamicCredentialLeaseValidator { return leases },
		tenantStores:              stores,
	}

	v, err := guarded.CredentialRetrieve(ctxA, name)
	require.NoError(t, err, "a tenant could not read its own active credential directly")
	require.Equal(t, cred.Data["value"], string(v))
	v, err = guarded.CredentialRetrieveVersion(ctxA, name, 1)
	require.NoError(t, err, "a tenant could not read its own active credential's version directly")
	require.Equal(t, cred.Data["value"], string(v))
	require.Zero(t, system.callCount(), "a tenant credential read reached the system store")
	leases.mu.Lock()
	require.NotEmpty(t, leases.tenants)
	require.Equal(t, "tenant-a", leases.tenants[len(leases.tenants)-1], "the lease was not checked in the caller's tenant")
	leases.mu.Unlock()

	leases.expire(cred.CredentialID)
	_, err = guarded.CredentialRetrieve(ctxA, name)
	require.Error(t, err, "a tenant credential was read directly after its lease expired")
	_, err = guarded.CredentialRetrieveVersion(ctxA, name, 1)
	require.Error(t, err, "a tenant credential version was read directly after its lease expired")
}
