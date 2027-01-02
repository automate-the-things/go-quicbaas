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
	"log/slog"
	"testing"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/require"
)

// dscTestRegistry is a barrier registry with an initialized, unsealed
// in-memory system barrier and no tenants, and the node credential service
// go-qrdb builds over it: a barrier-strategy store on the system barrier
// whose tenant callers are routed to their own home stores under their own
// barriers.
type dscTestRegistry struct {
	*qrdbsdk.BarrierRegistry
	node qrdbsdk.ServiceCredentialServicer
}

// buildTestBarrierRegistry creates a BarrierRegistry backed by in-memory
// barriers through the SDK constructors. The registry is unsealed with a
// known passphrase and has no tenants registered.
func buildTestBarrierRegistry(t *testing.T) *qrdbsdk.BarrierRegistry {
	t.Helper()
	return buildTestCredentialRegistry(t).BarrierRegistry
}

// buildTestCredentialRegistry is buildTestBarrierRegistry with the node's
// credential service over it.
func buildTestCredentialRegistry(t *testing.T) *dscTestRegistry {
	t.Helper()
	ctx := context.Background()
	log := slog.Default()

	sysStrategy, err := qrdbsdk.NewSoftwareStrategy(ctx, []byte("test-sys-pass"))
	require.NoError(t, err)
	sysBarrier, err := qrdbsdk.NewStorageBarrier(
		log,
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{RootKeyPath: "system/root"},
		sysStrategy,
	)
	require.NoError(t, err)
	sysCreds, err := qrdbsdk.CredentialsFor(ctx, []byte("test-sys-pass"))
	require.NoError(t, err)
	defer sysCreds.Secret.Destroy()
	require.NoError(t, sysBarrier.Initialize(ctx, sysCreds))

	reg, err := qrdbsdk.NewBarrierRegistry(log, sysBarrier)
	require.NoError(t, err)

	core, err := qrdbsdk.NewVersionedCredentialService(
		&qrdbsdk.CredentialConfig{Strategy: qrdbsdk.CredentialStrategyBarrier},
		sysBarrier,
		log,
	)
	require.NoError(t, err)
	node := qrdbservice.NewCredentialService(core, qrdbservice.WithCredentialTenantBarriers(reg))
	homes, err := qrdbtenant.NewLocalHomes(reg)
	require.NoError(t, err)
	svc, ok := node.(*qrdbservice.CredentialService)
	require.True(t, ok, "go-qrdb's credential service is not a *service.CredentialService")
	svc.SetTenantHomes(homes)
	return &dscTestRegistry{BarrierRegistry: reg, node: node}
}

// registerTestTenant registers tenantID's own in-memory barrier in reg and
// initializes it with passphrase.
func registerTestTenant(t *testing.T, reg *qrdbsdk.BarrierRegistry, tenantID, passphrase string) *qrdbsdk.TenantBarrier {
	t.Helper()
	ctx := context.Background()
	strategy, err := qrdbsdk.NewSoftwareStrategy(ctx, []byte(passphrase))
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, tenantID, qrdbsdk.NewMemoryBackend(), qrdbsdk.BarrierConfig{}, strategy)
	require.NoError(t, err)
	creds, err := qrdbsdk.CredentialsFor(ctx, []byte(passphrase))
	require.NoError(t, err)
	defer creds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, creds))
	return tb
}

// dscRetrieve reads name through svc's protected-memory read and copies the
// value out, as a caller that takes []byte does.
func dscRetrieve(ctx context.Context, svc interface {
	CredentialRetrieveBuffer(context.Context, string) (*qrdbsecure.Buffer, error)
}, name string) ([]byte, error) {
	return copyOutCredential(svc.CredentialRetrieveBuffer(ctx, name))
}

// dscRetrieveVersion is dscRetrieve for one version of name.
func dscRetrieveVersion(ctx context.Context, svc interface {
	CredentialRetrieveVersionBuffer(context.Context, string, uint64) (*qrdbsecure.Buffer, error)
}, name string, version uint64) ([]byte, error) {
	return copyOutCredential(svc.CredentialRetrieveVersionBuffer(ctx, name, version))
}

// dscBuffer puts a []byte read into protected memory, as a store's
// protected-memory read returns it.
func dscBuffer(v []byte, err error) (*qrdbsecure.Buffer, error) {
	if err != nil {
		return nil, err
	}
	return qrdbsecure.NewBufferFromBytes(append([]byte(nil), v...))
}

// dscBufferRetrieve is retrieve in the protected-memory form a
// credential:// resolver takes.
func dscBufferRetrieve(retrieve func(context.Context, string) ([]byte, error)) qrdbsecret.CredentialRetrieveFunc {
	return func(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
		return dscBuffer(retrieve(ctx, name))
	}
}

// dscBytesRetrieve is a credential:// read copied out of protected memory.
func dscBytesRetrieve(retrieve qrdbsecret.CredentialRetrieveFunc) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		return copyOutCredential(retrieve(ctx, name))
	}
}

// tenantIDAdapter reports the tenant bound on ctx, the shape of the tenant
// source the credential routing takes.
func tenantIDAdapter(ctx context.Context) (string, bool) {
	tid := boundTenant(ctx)
	return tid, tid != ""
}
