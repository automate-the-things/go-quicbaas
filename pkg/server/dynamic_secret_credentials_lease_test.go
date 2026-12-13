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
	"errors"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dscLeases is a lease validator that accepts only the credentials it holds
// as active, and records the tenant each check ran in.
type dscLeases struct {
	mu      sync.Mutex
	active  map[string]bool
	tenants []string
}

func newDSCLeases() *dscLeases { return &dscLeases{active: map[string]bool{}} }

func (l *dscLeases) activate(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.active[id] = true
}

func (l *dscLeases) expire(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.active, id)
}

func (l *dscLeases) ValidateCredentialLease(ctx context.Context, credentialID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	tid, _ := tenantctx.Lookup(ctx)
	l.tenants = append(l.tenants, tid)
	if !l.active[credentialID] {
		return errors.New("lease expired")
	}
	return nil
}

var _ service.DynamicCredentialLeaseValidator = (*dscLeases)(nil)

// attachDSCLeases makes leases the server's dynamic credential lease check.
func attachDSCLeases(srv *Server, leases *dscLeases) {
	srv.mu.Lock()
	srv.dynamicCredentialLeases = leases
	srv.mu.Unlock()
}

// A dynamic credential read is answered only while its lease is active: an
// expired lease refuses the read before the store is reached, even though the
// material is still stored, and a node with no lease check refuses every
// dynamic read.
func TestEnforceDynamicCredentialLease(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	name := credstore.ReferenceName("cred-1")
	leases := newDSCLeases()
	calls := 0
	retrieve := enforceDynamicCredentialLease(
		func() service.DynamicCredentialLeaseValidator { return leases },
		func(context.Context, string) ([]byte, error) { calls++; return []byte("v"), nil },
	)

	_, err := retrieve(ctx, name)
	require.Error(t, err, "a credential with no active lease was readable")
	require.Zero(t, calls)

	leases.activate("cred-1")
	v, err := retrieve(ctx, name)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), v)
	require.Equal(t, 1, calls)
	require.Equal(t, "tenant-a", leases.tenants[len(leases.tenants)-1], "the lease was checked outside the caller's tenant")

	leases.expire("cred-1")
	_, err = retrieve(ctx, name)
	require.Error(t, err, "a credential was readable after its lease expired and before it was reaped")
	require.Equal(t, 1, calls)

	_, err = retrieve(context.Background(), name)
	var missing *tenantctx.MissingTenantError
	require.ErrorAs(t, err, &missing, "an unbound dynamic read was not refused")

	none := enforceDynamicCredentialLease(
		func() service.DynamicCredentialLeaseValidator { return nil },
		func(context.Context, string) ([]byte, error) { calls++; return []byte("v"), nil },
	)
	_, err = none(ctx, name)
	require.ErrorIs(t, err, errNoDynamicCredentialLeases)

	v, err = none(ctx, "static-secret")
	require.NoError(t, err, "a static credential read was gated on a lease")
	require.Equal(t, []byte("v"), v)
}

// On a seal-enabled node a minted credential stops resolving through the
// server's secret registry once its lease expires.
func TestDynamicSecretCredentials_ExpiredLeaseStopsResolving(t *testing.T) {
	srv := buildSealEnabledNodeServer(t)
	leases := newDSCLeases()
	attachDSCLeases(srv, leases)
	gens := credentials.NewGeneratorRegistry()
	require.NoError(t, srv.registerDynamicSecretGenerators(gens))
	gen, err := gens.Get(credstore.GeneratorType)
	require.NoError(t, err)

	ctx := tenantctx.WithSystem(context.Background())
	cred, err := gen.Generate(ctx, dscRole())
	require.NoError(t, err)
	leases.activate(cred.CredentialID)

	registry := srv.buildSecretRegistry()
	_, err = registry.Resolve(ctx, cred.Data["reference"])
	require.NoError(t, err)

	leases.expire(cred.CredentialID)
	_, err = registry.Resolve(ctx, cred.Data["reference"])
	require.Error(t, err, "credential %s resolved after its lease expired", cred.CredentialID)
}

// The credential stores are resolved on every call: after the node replaces
// its service graph (a re-unseal or an encryption migration), a mint goes to
// the current system credential service and barrier registry, never to the
// ones captured when the generator was registered.
func TestDynamicCredentialStoresFrom_ResolvesTheCurrentGraphPerCall(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	first, second := &dscTrackingSystemStore{}, &dscTrackingSystemStore{}
	var mu sync.Mutex
	current := first
	registryCalls := 0
	gen, err := credstore.NewGenerator(dynamicCredentialStoresFrom(
		func() *qrdbsdk.BarrierRegistry {
			mu.Lock()
			defer mu.Unlock()
			registryCalls++
			return reg
		},
		func() systemCredentialStore {
			mu.Lock()
			defer mu.Unlock()
			return current
		},
		credentialTenantScope,
	))
	require.NoError(t, err)

	system := tenantctx.WithSystem(context.Background())
	_, err = gen.Generate(system, dscRole())
	require.NoError(t, err)

	mu.Lock()
	current = second
	mu.Unlock()
	_, err = gen.Generate(system, dscRole())
	require.NoError(t, err)

	first.mu.Lock()
	require.Equal(t, 1, first.calls, "the replaced system credential service was written after the swap")
	first.mu.Unlock()
	second.mu.Lock()
	require.Equal(t, 1, second.calls, "the current system credential service was not used")
	second.mu.Unlock()

	tenant := tenantctx.WithTenant(context.Background(), "tenant-unregistered")
	_, _ = gen.Generate(tenant, dscRole())
	_, _ = gen.Generate(tenant, dscRole())
	mu.Lock()
	require.Equal(t, 2, registryCalls, "the barrier registry was not resolved on each tenant call")
	mu.Unlock()
}
