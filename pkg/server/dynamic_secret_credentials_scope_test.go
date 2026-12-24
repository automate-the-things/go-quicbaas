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

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// scopedLeases holds leases per tenant: a credential with no lease in the
// checked tenant was never minted there.
type scopedLeases struct {
	mu     sync.Mutex
	active map[string]map[string]bool // tenant -> credential ID -> active
}

func (l *scopedLeases) ValidateCredentialLease(ctx context.Context, credentialID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	tid, _ := tenantctx.Lookup(ctx)
	if tenantctx.IsSystem(tid) {
		tid = ""
	}
	active, minted := l.active[tid][credentialID]
	if !minted {
		return service.ErrNotGeneratedCredential
	}
	if !active {
		return errors.New("lease expired")
	}
	return nil
}

// countingRetriever is a system credential store that counts its reads.
type countingRetriever struct {
	values map[string][]byte
	reads  int
}

func (c *countingRetriever) CredentialRetrieveBuffer(_ context.Context, name string) (*qrdbsecure.Buffer, error) {
	c.reads++
	v, ok := c.values[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return dscBuffer(v, nil)
}

// With no barrier registry, a tenant caller's credential:// read is refused
// before the system store is reached, even for a system credential whose
// lease is unknown in the caller's tenant; a system caller's read checks the
// lease in system scope, so an expired system lease is refused.
func TestResolveCredentialRead_NoBarrierRegistryScopesStoreAndLeaseTogether(t *testing.T) {
	name := credstore.ReferenceName(dscCredID)
	system := &countingRetriever{values: map[string][]byte{name: []byte("system-value")}}
	leases := &scopedLeases{active: map[string]map[string]bool{"": {dscCredID: false}}}
	read := resolveCredentialRead(
		func() *qrdbsdk.BarrierRegistry { return nil },
		func() qrdbsecret.CredentialRetriever { return system },
		func() service.DynamicCredentialLeaseValidator { return leases },
	)

	_, err := read(tenantctx.WithTenant(context.Background(), "tenant-a"), name)
	require.ErrorIs(t, err, errTenantCredentialStoreUnavailable, "a tenant read reached the system store")
	_, err = read(tenantctx.WithTenant(context.Background(), "tenant-a"), "static-secret")
	require.ErrorIs(t, err, errTenantCredentialStoreUnavailable, "a tenant static read reached the system store")
	require.Zero(t, system.reads)

	sys := tenantctx.WithSystem(context.Background())
	_, err = read(sys, name)
	require.Error(t, err, "a system credential with an expired system lease was readable")
	require.Zero(t, system.reads)

	leases.mu.Lock()
	leases.active[""][dscCredID] = true
	leases.mu.Unlock()
	v, err := copyOutCredential(read(sys, name))
	require.NoError(t, err)
	require.Equal(t, []byte("system-value"), v)
}

// A static credential under a name that only starts with "dynamic-" is not a
// generated credential's name: it resolves while the node has no lease
// validator yet, as during initializeCA, when root-key passwords are read.
func TestResolveCredentialRead_StaticDynamicPrefixNeedsNoValidator(t *testing.T) {
	system := &countingRetriever{values: map[string][]byte{"dynamic-config": []byte("root-key-password")}}
	read := resolveCredentialRead(
		func() *qrdbsdk.BarrierRegistry { return nil },
		func() qrdbsecret.CredentialRetriever { return system },
		func() service.DynamicCredentialLeaseValidator { return nil },
	)
	registry := qrdbsecret.NewResolverRegistry()
	registry.Register(qrdbsecret.NewCredentialResolver(read))
	ctx := tenantctx.WithSystem(context.Background())
	require.True(t, dscResolvesTo(t, func() (*qrdbsecret.SecretValue, error) {
		return registry.Resolve(ctx, "credential://dynamic-config")
	}, "root-key-password"), "a static dynamic-config credential did not resolve before the lease validator was installed")

	_, err := read(ctx, credstore.ReferenceName(dscCredID))
	require.ErrorIs(t, err, errNoDynamicCredentialLeases, "a generated credential's name was read with no lease validator")
}

func TestParseReferenceName(t *testing.T) {
	id, ok := credstore.ParseReferenceName(credstore.ReferenceName(dscCredID))
	require.True(t, ok)
	require.Equal(t, dscCredID, id)
	for _, name := range []string{"dynamic-config", "dynamic-", "config", "dynamic-0123456789ABCDEF0123456789ABCDEF", "dynamic-0123456789abcdef0123456789abcde"} {
		_, ok := credstore.ParseReferenceName(name)
		require.False(t, ok, name)
	}
}
