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
	"log/slog"
	"math/big"
	"net/url"
	"sync"
	"testing"
	"time"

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
// reached.
type dscTrackingSystemStore struct {
	mu    sync.Mutex
	calls int
}

func (s *dscTrackingSystemStore) CredentialStore(context.Context, string, []byte) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil
}

func (s *dscTrackingSystemStore) CredentialDelete(context.Context, string) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil
}

func (s *dscTrackingSystemStore) CredentialRetrieve(context.Context, string) ([]byte, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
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

// dscResolvesTo reports whether ref resolves to want through resolve.
func dscResolvesTo(t *testing.T, resolve func() (*qrdbsecret.SecretValue, error), want string) bool {
	t.Helper()
	v, err := resolve()
	if err != nil {
		return false
	}
	defer v.Clear()
	return bytes.Equal(v.Bytes(), []byte(want))
}

func TestDynamicSecretCredentials_TenantRoundTrip(t *testing.T) {
	ctx := context.Background()
	reg := buildTestBarrierRegistry(t)

	tenantAStrategy, err := qrdbsdk.NewSoftwareStrategy([]byte("tenant-a-pass"))
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, "tenant-a",
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{},
		tenantAStrategy,
	)
	require.NoError(t, err)
	tenantCreds, err := qrdbsdk.CredentialsFor([]byte("tenant-a-pass"))
	require.NoError(t, err)
	defer tenantCreds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, tenantCreds))

	gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, nil, dscLookup(tenantIDAdapter)))
	require.NoError(t, err)
	resolver := qrdbsecret.NewCredentialResolver(
		qrdbsecret.NewTenantScopedCredentialRetrieve(reg, nil, tenantIDAdapter, slog.Default()))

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
// holds a self-signed leaf with the SPIFFE URI SAN of tenant on trustDomain:
// the certificate binding the gRPC and Unix listeners see.
func dscTenantPeerContext(t *testing.T, ctx context.Context, trustDomain, tenant string) context.Context {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	san, err := url.Parse("spiffe://" + trustDomain + "/tenant/" + tenant + "/user/admin")
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "admin"},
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
	reg := buildTestBarrierRegistry(t)

	tenantAStrategy, err := qrdbsdk.NewSoftwareStrategy([]byte("tenant-a-pass"))
	require.NoError(t, err)
	tb, err := reg.RegisterTenant(ctx, "tenant-a",
		qrdbsdk.NewMemoryBackend(),
		qrdbsdk.BarrierConfig{},
		tenantAStrategy,
	)
	require.NoError(t, err)
	tenantCreds, err := qrdbsdk.CredentialsFor([]byte("tenant-a-pass"))
	require.NoError(t, err)
	defer tenantCreds.Secret.Destroy()
	require.NoError(t, tb.Barrier().Initialize(ctx, tenantCreds))

	system := &dscTrackingSystemStore{}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(reg, system, credentialTenantScope))
	require.NoError(t, err)
	resolver := qrdbsecret.NewCredentialResolver(
		qrdbsecret.NewTenantScopedCredentialRetrieve(reg, nil, tenantIDAdapter, slog.Default()))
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
