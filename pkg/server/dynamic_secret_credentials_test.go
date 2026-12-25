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
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/url"
	"sync"
	"testing"
	"time"

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"
	"github.com/stretchr/testify/require"
	grpccreds "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// dscTrackingSystemStore records whether the system credential store was
// reached. With node set it is the node's credential service, which routes
// a call with a tenant bound to that tenant's own store: only a call in
// system scope (no tenant, or the system tenant) reaches the system store
// and is counted. With no node every call is counted and nothing is stored.
type dscTrackingSystemStore struct {
	mu    sync.Mutex
	calls int
	node  qrdbsdk.ServiceCredentialServicer
}

// systemCalls answers how many calls reached the system store.
func (s *dscTrackingSystemStore) systemCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// dscTrackingServicer is the node's credential service with its reads and
// writes going through tracking, which counts those that reach the system
// store.
type dscTrackingServicer struct {
	qrdbsdk.ServiceCredentialServicer
	tracking *dscTrackingSystemStore
}

func (s *dscTrackingServicer) CredentialStore(ctx context.Context, name string, value []byte) error {
	return s.tracking.CredentialStore(ctx, name, value)
}

func (s *dscTrackingServicer) CredentialDelete(ctx context.Context, name string) error {
	return s.tracking.CredentialDelete(ctx, name)
}

func (s *dscTrackingServicer) CredentialRetrieveBuffer(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
	return s.tracking.CredentialRetrieveBuffer(ctx, name)
}

func (s *dscTrackingServicer) CredentialListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	return s.tracking.CredentialListVersions(ctx, name)
}

func (s *dscTrackingServicer) CredentialRetrieveVersionBuffer(ctx context.Context, name string, version uint64) (*qrdbsecure.Buffer, error) {
	return s.tracking.CredentialRetrieveVersionBuffer(ctx, name, version)
}

// reaches counts ctx's call when it reaches the system store, and reports
// whether the node serves it.
func (s *dscTrackingSystemStore) reaches(ctx context.Context) bool {
	if s.node != nil {
		if tid, ok := tenantctx.Lookup(ctx); ok && !tenantctx.IsSystem(tid) {
			return true
		}
	}
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return s.node != nil
}

func (s *dscTrackingSystemStore) CredentialStore(ctx context.Context, name string, value []byte) error {
	if s.reaches(ctx) {
		return s.node.CredentialStore(ctx, name, value)
	}
	return nil
}

func (s *dscTrackingSystemStore) CredentialDelete(ctx context.Context, name string) error {
	if s.reaches(ctx) {
		return s.node.CredentialDelete(ctx, name)
	}
	return nil
}

func (s *dscTrackingSystemStore) CredentialRetrieveBuffer(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
	if s.reaches(ctx) {
		return s.node.CredentialRetrieveBuffer(ctx, name)
	}
	return nil, qrdbsdk.ErrCredentialNotFound
}

func (s *dscTrackingSystemStore) CredentialListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	if s.reaches(ctx) {
		return s.node.CredentialListVersions(ctx, name)
	}
	return nil, qrdbsdk.ErrCredentialNotFound
}

func (s *dscTrackingSystemStore) CredentialRetrieveVersionBuffer(ctx context.Context, name string, version uint64) (*qrdbsecure.Buffer, error) {
	if s.reaches(ctx) {
		return s.node.CredentialRetrieveVersionBuffer(ctx, name, version)
	}
	return nil, qrdbsdk.ErrCredentialNotFound
}

func (s *dscTrackingSystemStore) CredentialListVersions(context.Context, string) ([]qrdbsdk.CredentialVersion, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil, qrdbsdk.ErrCredentialNotFound
}

func (s *dscTrackingSystemStore) CredentialRetrieveVersion(context.Context, string, uint64) ([]byte, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil, qrdbsdk.ErrCredentialNotFound
}

func dscRole() *credentials.Role {
	return &credentials.Role{Name: "app-token", GeneratorType: credstore.GeneratorType, DefaultTTL: time.Hour, MaxTTL: time.Hour}
}

// dscTenantResolver is the credential:// resolver over the node's
// credential service in creds, which reads a tenant caller's own store.
func dscTenantResolver(creds *dscTestRegistry) qrdbsecret.SecretResolver {
	return qrdbsecret.NewCredentialResolver(credentialRetrieveFrom(
		func() *qrdbsdk.BarrierRegistry { return creds.BarrierRegistry },
		func() qrdbsecret.CredentialRetriever { return creds.node },
	))
}

// dscResolvesTo reports whether ref resolves to want through resolve.
func dscResolvesTo(t *testing.T, resolve func() (*qrdbsecret.SecretValue, error), want string) bool {
	t.Helper()
	v, err := resolve()
	if err != nil {
		return false
	}
	defer v.Clear()
	same := false
	require.NoError(t, v.WithBytes(context.Background(), func(b []byte) error {
		same = bytes.Equal(b, []byte(want))
		return nil
	}))
	return same
}

func TestDynamicSecretCredentials_TenantRoundTrip(t *testing.T) {
	ctx := context.Background()
	creds := buildTestCredentialRegistry(t)
	reg := creds.BarrierRegistry
	registerTestTenant(t, reg, "tenant-a", "tenant-a-pass")

	gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, creds.node, dscLookup(tenantIDAdapter)))
	require.NoError(t, err)
	resolver := dscTenantResolver(creds)

	ctxA := tenantctx.WithTenant(ctx, "tenant-a")
	ctxB := tenantctx.WithTenant(ctx, "tenant-b")
	cred, err := gen.Generate(ctxA, dscRole())
	require.NoError(t, err)
	ref := cred.Data["reference"]
	value := cred.Data["value"]
	require.Equal(t, "credential://dynamic-"+cred.CredentialID, ref)

	require.True(t, dscResolvesTo(t, func() (*qrdbsecret.SecretValue, error) { return resolver.Resolve(ctxA, ref) }, value),
		"credential %s does not resolve under tenant-a", cred.CredentialID)
	_, err = resolver.Resolve(ctxB, ref)
	require.Error(t, err, "credential %s resolved under tenant-b", cred.CredentialID)

	require.NoError(t, gen.Revoke(ctxA, cred))
	_, err = resolver.Resolve(ctxA, ref)
	require.Error(t, err, "credential %s still resolves after revoke", cred.CredentialID)
	require.NoError(t, gen.Revoke(ctxA, cred), "a second revoke of credential %s must succeed", cred.CredentialID)
}

func TestDynamicSecretCredentials_TenantWithoutBarrierFailsClosed(t *testing.T) {
	reg := buildTestBarrierRegistry(t)
	system := &dscTrackingSystemStore{}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, system, dscLookup(tenantIDAdapter)))
	require.NoError(t, err)

	_, err = gen.Generate(tenantctx.WithTenant(context.Background(), "tenant-unregistered"), dscRole())
	require.Error(t, err)
	system.mu.Lock()
	defer system.mu.Unlock()
	require.Zero(t, system.calls, "a tenant call fell back to the system store")
}

// dscTenantPeerContext returns ctx carrying a gRPC peer whose verified chain
// holds a self-signed leaf naming tenant as go-qrdb's certificate rule reads
// it: the SPIFFE ID spiffe://<tenant>/user/admin, the tenant being its trust
// domain, and the same tenant as the first Subject OU. trustDomain is the
// cluster's own trust domain, which no tenant may be. This is the
// certificate binding the gRPC and Unix listeners see.
func dscTenantPeerContext(t *testing.T, ctx context.Context, trustDomain, tenant string) context.Context {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	require.NotEqual(t, trustDomain, tenant, "a tenant may not be the cluster trust domain")
	san, err := url.Parse("spiffe://" + tenant + "/user/admin")
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "admin", OrganizationalUnit: []string{tenant}},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:         []*url.URL{san},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	p := &peer.Peer{AuthInfo: grpccreds.TLSInfo{State: tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	}}}
	return peer.NewContext(ctx, p)
}

func TestDynamicSecretCredentials_TransportBindingsReachTenantBarrier(t *testing.T) {
	const trustDomain = "quicbaas.integration"
	ctx := context.Background()
	creds := buildTestCredentialRegistry(t)
	reg := creds.BarrierRegistry
	registerTestTenant(t, reg, "tenant-a", "tenant-a-pass")

	system := &dscTrackingSystemStore{node: creds.node}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, system, credentialTenantScope))
	require.NoError(t, err)
	resolver := dscTenantResolver(creds)
	ctxA := tenantctx.WithTenant(ctx, "tenant-a")

	bindings := []struct {
		name string
		bind func(t *testing.T) context.Context
	}{
		{"rest_principal", func(*testing.T) context.Context { return tenantctx.WithTenant(ctx, "tenant-a") }},
		{"grpc_unix_cert", func(t *testing.T) context.Context {
			bound, err := grpcapi.TenantContextFromVerifiedPeer(dscTenantPeerContext(t, ctx, trustDomain, "tenant-a"), trustDomain)
			require.NoError(t, err, "grpc_unix_cert: binding the peer tenant")
			return bound
		}},
		{"identity_only", func(*testing.T) context.Context {
			return qrdbsdk.WithIdentity(ctx, &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant-a"})
		}},
	}
	for _, b := range bindings {
		t.Run(b.name, func(t *testing.T) {
			bound := b.bind(t)
			tid, ok := credentialTenant(bound)
			cred, err := gen.Generate(bound, dscRole())
			require.NoError(t, err, "%s: generate failed (resolver saw tenant %q, bound=%v)", b.name, tid, ok)
			ref := cred.Data["reference"]
			require.True(t, dscResolvesTo(t, func() (*qrdbsecret.SecretValue, error) { return resolver.Resolve(ctxA, ref) }, cred.Data["value"]),
				"%s: credential %s does not resolve under tenant-a", b.name, cred.CredentialID)
			system.mu.Lock()
			calls := system.calls
			system.mu.Unlock()
			require.Zero(t, calls, "%s: the credential was written to the system store", b.name)
		})
	}

	t.Run("no_tenant", func(t *testing.T) {
		noSystem, err := credstore.NewGenerator(dynamicCredentialStores(reg, nil, credentialTenantScope))
		require.NoError(t, err)
		_, err = noSystem.Generate(ctx, dscRole())
		require.Error(t, err, "no_tenant: a call with no tenant and no system store must fail")
	})
}

func TestDynamicSecretCredentials_NoSystemStoreIsAnError(t *testing.T) {
	storeFor := dynamicCredentialStores(nil, nil, dscLookup(tenantIDAdapter))
	_, err := storeFor(context.Background())
	require.ErrorIs(t, err, errNoSystemCredentialStore)
}

// TestDynamicSecretCredentials_NilRegistryRefusesATenant: with a system
// credential service but no barrier registry, a tenant-bound generate and
// revoke are refused and never reach the system store; a system call still
// does.
func TestDynamicSecretCredentials_NilRegistryRefusesATenant(t *testing.T) {
	system := &dscTrackingSystemStore{}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(nil, system, credentialTenantScope))
	require.NoError(t, err)
	ctxA := tenantctx.WithTenant(context.Background(), "tenant-a")

	_, err = gen.Generate(ctxA, dscRole())
	require.ErrorIs(t, err, errNoTenantBarrierRegistry)
	storeFor := dynamicCredentialStores(nil, system, credentialTenantScope)
	_, err = storeFor(ctxA)
	require.ErrorIs(t, err, errNoTenantBarrierRegistry, "revoke resolves its store the same way")
	system.mu.Lock()
	calls := system.calls
	system.mu.Unlock()
	require.Zero(t, calls, "a tenant call reached the system store")

	st, err := storeFor(tenantctx.WithSystem(context.Background()))
	require.NoError(t, err)
	require.IsType(t, systemVersionedStoreAdapter{}, st)
}

func TestDynamicSecretCredentials_NilLookupIsRefused(t *testing.T) {
	_, err := dynamicCredentialStores(nil, &dscTrackingSystemStore{}, nil)(context.Background())
	require.ErrorIs(t, err, errNoCredentialTenantLookup)
}
