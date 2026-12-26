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

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dscCredID is a credential ID in the format the dynamic-secrets service
// mints: 16 bytes of lower-case hex.
const dscCredID = "0123456789abcdef0123456789abcdef"

// dscLeases is a lease validator that accepts only the credentials it holds
// as active, and records the tenant each check ran in.
type dscLeases struct {
	mu          sync.Mutex
	active      map[string]bool
	neverMinted map[string]bool
	tenants     []string
}

func newDSCLeases() *dscLeases {
	return &dscLeases{active: map[string]bool{}, neverMinted: map[string]bool{}}
}

// markNeverMinted makes id answer service.ErrNotGeneratedCredential, as the
// service answers for a name it never minted.
func (l *dscLeases) markNeverMinted(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.neverMinted[id] = true
}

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
	if l.neverMinted[credentialID] {
		return service.ErrNotGeneratedCredential
	}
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
	name := credstore.ReferenceName(dscCredID)
	leases := newDSCLeases()
	calls := 0
	retrieve := enforceDynamicCredentialLease(
		func() service.DynamicCredentialLeaseValidator { return leases },
		func(context.Context, string) ([]byte, error) { calls++; return []byte("v"), nil },
	)

	_, err := retrieve(ctx, name)
	require.Error(t, err, "a credential with no active lease was readable")
	require.Zero(t, calls)

	leases.activate(dscCredID)
	v, err := retrieve(ctx, name)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), v)
	require.Equal(t, 1, calls)
	require.Equal(t, "tenant-a", leases.tenants[len(leases.tenants)-1], "the lease was checked outside the caller's tenant")

	leases.expire(dscCredID)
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

// dscMapCredentials is a credential service over a map of names to their
// versions: it stores, retrieves and deletes, and counts every call that
// reaches it. Other servicer methods are not implemented.
type dscMapCredentials struct {
	qrdbsdk.ServiceCredentialServicer
	mu       sync.Mutex
	versions map[string][][]byte
	calls    int
}

func newDSCMapCredentials() *dscMapCredentials {
	return &dscMapCredentials{versions: map[string][][]byte{}}
}

func (m *dscMapCredentials) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *dscMapCredentials) holds(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.versions[name]) > 0
}

func (m *dscMapCredentials) CredentialStore(_ context.Context, name string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	m.versions[name] = append(m.versions[name], append([]byte(nil), value...))
	return nil
}

func (m *dscMapCredentials) CredentialDelete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	delete(m.versions, name)
	return nil
}

func (m *dscMapCredentials) CredentialRetrieve(_ context.Context, name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	vs := m.versions[name]
	if len(vs) == 0 {
		return nil, errors.New("credential not found")
	}
	return append([]byte(nil), vs[len(vs)-1]...), nil
}

func (m *dscMapCredentials) CredentialRetrieveVersion(_ context.Context, name string, version uint64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	vs := m.versions[name]
	if version == 0 || version > uint64(len(vs)) {
		return nil, errors.New("credential version not found")
	}
	return append([]byte(nil), vs[version-1]...), nil
}

func (m *dscMapCredentials) CredentialRetrieveBuffer(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
	return dscBuffer(m.CredentialRetrieve(ctx, name))
}

func (m *dscMapCredentials) CredentialRetrieveVersionBuffer(ctx context.Context, name string, version uint64) (*qrdbsecure.Buffer, error) {
	return dscBuffer(m.CredentialRetrieveVersion(ctx, name, version))
}

// dscDirectReadFixture is a credential service holding a generated
// credential at two versions and a static credential.
func dscDirectReadFixture(t *testing.T) (*dscMapCredentials, string) {
	t.Helper()
	ctx := context.Background()
	fake := newDSCMapCredentials()
	name := credstore.ReferenceName(dscCredID)
	require.NoError(t, fake.CredentialStore(ctx, name, []byte("first")))
	require.NoError(t, fake.CredentialStore(ctx, name, []byte("second")))
	require.NoError(t, fake.CredentialStore(ctx, "static-secret", []byte("static")))
	return fake, name
}

// requireDirectReadsFollowTheLease reads the generated credential name and
// the static credential through cs: both reads answer while the lease is
// active, and after it expires both direct reads are refused before the
// store is reached, though the material is still stored.
func requireDirectReadsFollowTheLease(t *testing.T, cs qrdbsdk.ServiceCredentialServicer, fake *dscMapCredentials, leases *dscLeases, name string) {
	t.Helper()
	ctx := tenantctx.WithSystem(context.Background())

	leases.activate(dscCredID)
	v, err := dscRetrieve(ctx, cs, name)
	require.NoError(t, err)
	require.Equal(t, []byte("second"), v)
	v, err = dscRetrieveVersion(ctx, cs, name, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("first"), v)

	leases.expire(dscCredID)
	before := fake.callCount()
	_, err = dscRetrieve(ctx, cs, name)
	require.Error(t, err, "a direct read answered after the lease expired")
	_, err = dscRetrieveVersion(ctx, cs, name, 2)
	require.Error(t, err, "a direct version read answered after the lease expired")
	require.Equal(t, before, fake.callCount(), "a read of an expired credential reached the store")
	require.True(t, fake.holds(name), "the fixture lost the material the lease check must hide")

	v, err = dscRetrieve(ctx, cs, "static-secret")
	require.NoError(t, err, "a static credential read was gated on a lease")
	require.Equal(t, []byte("static"), v)
}

// The node's credential service, as the direct credential APIs serve it,
// refuses a generated credential's value and versions once its lease has
// expired, while the material is still stored.
func TestGuardCredentialServicer_ExpiredLeaseRefusesDirectReads(t *testing.T) {
	srv := &Server{}
	leases := newDSCLeases()
	attachDSCLeases(srv, leases)
	fake, name := dscDirectReadFixture(t)

	guarded := srv.guardCredentialServicer(fake)
	requireDirectReadsFollowTheLease(t, guarded, fake, leases, name)
	require.Same(t, guarded, srv.guardCredentialServicer(guarded), "a guarded servicer was wrapped twice")
	require.Nil(t, srv.guardCredentialServicer(nil))
}

// The qrdb protocol credential proxy serves the published credential service
// with the lease check: an expired generated credential is refused on both
// direct read paths.
func TestQRDBCredentialServicerProxy_ExpiredLeaseRefusesDirectReads(t *testing.T) {
	srv := &Server{}
	leases := newDSCLeases()
	attachDSCLeases(srv, leases)
	fake, name := dscDirectReadFixture(t)

	srv.publishCredentialServicer(fake)
	requireDirectReadsFollowTheLease(t, newQRDBCredentialServicerProxy(srv), fake, leases, name)
}

// On a seal-enabled node the native listeners carry the credential proxy in
// place of the node's own credential servicer, and the node's servicer is
// published to it: a native read of a generated credential whose lease has
// expired, but which the reaper has not deleted yet, is refused.
func TestSealEnabledNativeCredentialReadsFollowTheLease(t *testing.T) {
	srv := &Server{}
	leases := newDSCLeases()
	attachDSCLeases(srv, leases)
	fake, name := dscDirectReadFixture(t)

	require.Len(t, srv.nodeBarrierServerOptions(true), 1,
		"the seal-enabled native listeners do not carry the credential proxy")
	proxy := newQRDBCredentialServicerProxy(srv)
	_, err := dscRetrieve(tenantctx.WithSystem(context.Background()), proxy, name)
	require.Error(t, err, "the native proxy served a credential before the node's servicer was published")

	srv.publishCredentialServicer(fake)
	requireDirectReadsFollowTheLease(t, proxy, fake, leases, name)
}

// A credential stored before the upgrade under a name that only looks
// generated (credential://dynamic-config) was never minted, so it resolves
// to its stored value through credential:// and the direct read paths, while
// a minted credential with an expired lease under the same validator is
// still refused.
func TestDynamicSecretCredentials_PreUpgradeStaticDynamicNameResolves(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	leases := newDSCLeases()
	leases.markNeverMinted("config")
	srv := &Server{}
	attachDSCLeases(srv, leases)

	fake := newDSCMapCredentials()
	static := credstore.ReferenceName("config")
	require.Equal(t, "dynamic-config", static)
	require.NoError(t, fake.CredentialStore(ctx, static, []byte("stored")))
	minted := credstore.ReferenceName(dscCredID)
	require.NoError(t, fake.CredentialStore(ctx, minted, []byte("minted")))

	retrieve := enforceDynamicCredentialLease(srv.dynamicCredentialLeaseValidator, fake.CredentialRetrieve)
	v, err := retrieve(ctx, static)
	require.NoError(t, err, "a pre-upgrade credential under a dynamic-* name stopped resolving")
	require.Equal(t, []byte("stored"), v)
	registry := qrdbsecret.NewResolverRegistry()
	registry.Register(qrdbsecret.NewCredentialResolver(dscBufferRetrieve(retrieve)))
	require.True(t, dscResolvesTo(t, func() (*qrdbsecret.SecretValue, error) {
		return registry.Resolve(ctx, "credential://dynamic-config")
	}, "stored"), "credential://dynamic-config did not resolve to its stored value")

	guarded := srv.guardCredentialServicer(fake)
	v, err = dscRetrieve(ctx, guarded, static)
	require.NoError(t, err)
	require.Equal(t, []byte("stored"), v)
	v, err = dscRetrieveVersion(ctx, guarded, static, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("stored"), v)

	_, err = retrieve(ctx, minted)
	require.Error(t, err, "a minted credential with an expired lease resolved")
	_, err = dscRetrieve(ctx, guarded, minted)
	require.Error(t, err, "a minted credential with an expired lease was read directly")
	_, err = dscRetrieveVersion(ctx, guarded, minted, 1)
	require.Error(t, err, "a minted credential's version was read directly after its lease expired")
}

// A credential minted and resolved through the same node follows a graph
// replacement on both sides: after the system credential service is
// replaced, the next mint is written to the new service and resolves from
// it, the replaced service gets no further call, and the barrier registry is
// asked on every tenant read.
func TestCredentialRetrieveFrom_MintAndResolveAcrossAGraphReplacement(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	first, second := newDSCMapCredentials(), newDSCMapCredentials()
	var mu sync.Mutex
	current := first
	readRegistryCalls := 0
	currentStore := func() systemCredentialStore {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	gen, err := credstore.NewGenerator(dynamicCredentialStoresFrom(
		func() *qrdbsdk.BarrierRegistry { return reg },
		currentStore,
		credentialTenantScope,
	))
	require.NoError(t, err)
	leases := newDSCLeases()
	resolve := enforceDynamicCredentialLease(
		func() service.DynamicCredentialLeaseValidator { return leases },
		dscBytesRetrieve(credentialRetrieveFrom(
			func() *qrdbsdk.BarrierRegistry {
				mu.Lock()
				defer mu.Unlock()
				readRegistryCalls++
				return reg
			},
			func() qrdbsecret.CredentialRetriever {
				mu.Lock()
				defer mu.Unlock()
				if current == nil {
					return nil
				}
				return current
			},
		)),
	)

	system := tenantctx.WithSystem(context.Background())
	mintAndResolve := func(store *dscMapCredentials) {
		t.Helper()
		cred, err := gen.Generate(system, dscRole())
		require.NoError(t, err)
		leases.activate(cred.CredentialID)
		name := credstore.ReferenceName(cred.CredentialID)
		require.True(t, store.holds(name), "the mint did not reach the current system credential service")
		v, err := resolve(system, name)
		require.NoError(t, err)
		require.NotEmpty(t, v)
	}

	mintAndResolve(first)
	firstCalls := first.callCount()

	mu.Lock()
	current = second
	mu.Unlock()
	mintAndResolve(second)
	require.Equal(t, firstCalls, first.callCount(), "the replaced system credential service was used after the swap")
	require.Equal(t, 2, second.callCount(), "the current system credential service did not serve the mint and the read")

	mu.Lock()
	readRegistryCalls = 0
	mu.Unlock()
	tenant := tenantctx.WithTenant(context.Background(), "tenant-unregistered")
	_, _ = resolve(tenant, "static-secret")
	_, _ = resolve(tenant, "static-secret")
	mu.Lock()
	require.Equal(t, 2, readRegistryCalls, "the barrier registry was not resolved on each tenant read")
	mu.Unlock()
	require.Equal(t, 2, second.callCount(), "a tenant read reached the system credential service")

	mu.Lock()
	current = nil
	mu.Unlock()
	_, err = resolve(system, "static-secret")
	require.ErrorIs(t, err, qrdbsecret.ErrNilSystemCredentialService)
}

// A credential the dynamic-secrets service minted is written and deleted
// only by its generator and its lease's teardown: the direct credential API,
// guarded and through the native proxy, refuses to store, submit, rotate or
// delete it whether its lease is active or expired, and refuses every such
// call while no lease validator is attached. A static name, and a name that
// only looks generated, are written as before.
func TestDynamicSecretCredentials_GuardRefusesDirectWritesOfAGeneratedCredential(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	srv := &Server{}
	fake, name := dscDirectReadFixture(t)
	guarded := srv.guardCredentialServicer(fake)

	requireRefused := func(cs qrdbsdk.ServiceCredentialServicer, why string) {
		t.Helper()
		before := fake.callCount()
		require.ErrorIs(t, cs.CredentialStore(ctx, name, []byte("replacement")), errGeneratedCredentialWrite, why)
		require.ErrorIs(t, cs.CredentialSubmit(ctx, name, []byte("replacement")), errGeneratedCredentialWrite, why)
		_, err := cs.CredentialRotate(ctx, name, qrdbsdk.RotateOptions{NewValue: []byte("rotated")})
		require.ErrorIs(t, err, errGeneratedCredentialWrite, why)
		require.ErrorIs(t, cs.CredentialDelete(ctx, name), errGeneratedCredentialWrite, why)
		require.Equal(t, before, fake.callCount(), "a refused write reached the store: %s", why)
		require.True(t, fake.holds(name), "the minted credential was changed: %s", why)
	}

	err := guarded.CredentialStore(ctx, name, []byte("replacement"))
	require.ErrorIs(t, err, errNoDynamicCredentialLeases, "a write was let through with no lease validator")
	requireRefused(guarded, "no lease validator")

	leases := newDSCLeases()
	attachDSCLeases(srv, leases)
	leases.activate(dscCredID)
	requireRefused(guarded, "active lease")
	leases.expire(dscCredID)
	requireRefused(guarded, "expired lease")
	srv.publishCredentialServicer(fake)
	requireRefused(newQRDBCredentialServicerProxy(srv), "native proxy")

	require.NoError(t, guarded.CredentialStore(ctx, "static-secret", []byte("new")))
	require.NoError(t, guarded.CredentialDelete(ctx, "static-secret"))
	const neverMinted = "fedcba9876543210fedcba9876543210"
	leases.markNeverMinted(neverMinted)
	byHand := credstore.ReferenceName(neverMinted)
	require.NoError(t, guarded.CredentialStore(ctx, byHand, []byte("by hand")), "a never-minted dynamic-* name was refused")
	require.True(t, fake.holds(byHand))
	require.NoError(t, guarded.CredentialDelete(ctx, byHand))
	require.False(t, fake.holds(byHand))
}

// On a seal-enabled node the native credential proxy resolves the node's
// credential service on every call: after a re-unseal or an encryption
// migration replaces the node's service graph, direct reads and writes reach
// the replacement, as credential:// reads do, and never the service the
// proxy saw first.
func TestDynamicSecretCredentials_ProxyFollowsANodeGraphReplacement(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	srv := buildSealEnabledNodeServer(t)
	replacement := buildSealEnabledNodeServer(t)
	attachDSCLeases(srv, newDSCLeases())
	original := srv.getQRDBNode()
	t.Cleanup(func() { srv.setQRDBNode(original) })
	before, after := original.Services().Credential, replacement.getQRDBNode().Services().Credential
	srv.publishCredentialServicer(before)
	proxy := newQRDBCredentialServicerProxy(srv)
	registry := srv.buildSecretRegistry()

	require.NoError(t, before.CredentialStore(ctx, "proxy-static", []byte("before")))
	require.NoError(t, after.CredentialStore(ctx, "proxy-static", []byte("after")))
	v, err := dscRetrieve(ctx, proxy, "proxy-static")
	require.NoError(t, err)
	require.Equal(t, []byte("before"), v)

	srv.setQRDBNode(replacement.getQRDBNode())
	v, err = dscRetrieve(ctx, proxy, "proxy-static")
	require.NoError(t, err)
	require.Equal(t, []byte("after"), v, "a direct read reached the replaced credential service")
	require.True(t, dscResolvesTo(t, func() (*qrdbsecret.SecretValue, error) {
		return registry.Resolve(ctx, "credential://proxy-static")
	}, "after"), "a credential:// read reached the replaced credential service")

	require.NoError(t, proxy.CredentialStore(ctx, "proxy-direct", []byte("written")))
	v, err = dscRetrieve(ctx, after, "proxy-direct")
	require.NoError(t, err)
	require.Equal(t, []byte("written"), v)
	_, err = dscRetrieve(ctx, before, "proxy-direct")
	require.Error(t, err, "a direct write reached the replaced credential service")
}
