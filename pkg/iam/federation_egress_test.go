package iam

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/tls12peer"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

func TestFederationAddrAllowed(t *testing.T) {
	t.Parallel()
	refused := []string{
		"127.0.0.1", "127.8.9.10", "::1",
		"10.0.0.1", "172.16.5.4", "192.168.1.1", "fd00::1",
		"169.254.169.254", "fe80::1",
		"100.64.0.1", "0.0.0.0", "::", "0.1.2.3",
		"224.0.0.1", "ff02::1", "255.255.255.255", "240.0.0.1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "64:ff9b::a9fe:a9fe",
		"192.0.2.10", "2001:db8::1",
	}
	for _, s := range refused {
		assert.False(t, federationAddrAllowed(netip.MustParseAddr(s)), "%s must be refused", s)
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8"}
	for _, s := range allowed {
		assert.True(t, federationAddrAllowed(netip.MustParseAddr(s)), "%s must be allowed", s)
	}
}

// TestFederationHTTPClient_RefusesReservedDestinations sends requests through
// the default federation client to a loopback listener and to private and
// link-local addresses: each is refused when the connection is made.
func TestFederationHTTPClient_RefusesReservedDestinations(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)

	client := newFederationHTTPClient()
	for _, target := range []string{srv.URL, "http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/", "http://[fe80::1%25lo]/", "http://localhost:" + mustPort(t, srv.URL) + "/"} {
		resp, err := client.Get(target)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err, target)
		assert.ErrorIs(t, err, ErrFederationDestinationRefused, target)
	}
	assert.Zero(t, hits.Load(), "no request reaches the loopback listener")
}

// TestFederationHTTPClient_RefusesTLS12AndKeepsDialGuard checks both
// properties of the guarded client: with a policy that admits a TLS 1.2-only
// listener, the request is refused with *PeerTLSVersionError and never
// reaches it; with the production policy, the same listener and the reserved
// addresses are still refused by the dial guard.
func TestFederationHTTPClient_RefusesTLS12AndKeepsDialGuard(t *testing.T) {
	t.Parallel()
	peer := tls12peer.Start(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	u, err := url.Parse(peer.URL)
	require.NoError(t, err)
	want, err := netip.ParseAddrPort(u.Host)
	require.NoError(t, err)

	admitted := newFederationHTTPClientWithPolicy(func(ap netip.AddrPort) bool {
		return ap == want || federationAddrAllowed(ap.Addr())
	})
	peer.RequireClientRefuses(t, admitted)

	guarded := newFederationHTTPClient()
	for _, target := range []string{peer.URL, "https://169.254.169.254/", "https://10.0.0.1/", "https://[fe80::1%25lo]/", "https://localhost:" + u.Port() + "/"} {
		resp, err := guarded.Get(target)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err, target)
		assert.ErrorIs(t, err, ErrFederationDestinationRefused, target)
		var tlsErr *sdktransport.PeerTLSVersionError
		assert.NotErrorAs(t, err, &tlsErr, target)
	}
	// Neither client let a request reach the TLS 1.2 listener.
	peer.RequireRefused(t, &sdktransport.PeerTLSVersionError{Peer: u.Host, Cause: assert.AnError})
}

// loopbackIdPTestClient is the client the federation test fixtures use: their
// identity providers listen on loopback, which the default client refuses.
// It is the guarded client, TLS 1.3 only, with a policy that also admits
// loopback addresses.
func loopbackIdPTestClient() *http.Client {
	return newFederationHTTPClientWithPolicy(func(ap netip.AddrPort) bool {
		return ap.Addr().IsLoopback() || federationAddrAllowed(ap.Addr())
	})
}

func mustPort(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u.Port()
}

// policyAllowingOnly is the production policy, except that it also admits
// the one listener a test uses as the stand-in for a public identity
// provider.
func policyAllowingOnly(t *testing.T, public *httptest.Server) func(netip.AddrPort) bool {
	t.Helper()
	u, err := url.Parse(public.URL)
	require.NoError(t, err)
	want, err := netip.ParseAddrPort(u.Host)
	require.NoError(t, err)
	return func(ap netip.AddrPort) bool {
		return ap == want || federationAddrAllowed(ap.Addr())
	}
}

// TestFederationManager_DefaultClientRefusesLoopbackIssuer checks the
// manager's default client: discovery against an issuer on a loopback
// address is refused and the listener is never reached.
func TestFederationManager_DefaultClientRefusesLoopbackIssuer(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)

	providerStorage := NewMemoryProviderStorage()
	manager, err := NewFederationManager(
		WithProviderStorage(providerStorage),
		WithLinkStorage(NewMemoryFederationStorage()),
		WithStateStorage(NewMemoryStateStorage()),
		WithFederationIdentityStore(NewIdentityStore(IdentityStoreOptions{UserStorage: newMockUserStorage(), RoleStorage: newMockRoleStorage()})),
		WithFederationAuditLogger(newFederationTestAuditLogger()),
	)
	require.NoError(t, err)
	ctx := context.Background()
	provider := createTestProvider("tenant1", "internal")
	provider.ID = "provider-internal"
	provider.IssuerURL = srv.URL
	provider.AuthURL = ""
	provider.TokenURL = ""
	require.NoError(t, providerStorage.CreateProvider(ctx, provider))

	_, err = manager.BeginLogin(ctx, "tenant1", "internal", "https://app.example.com/callback")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrFederationDestinationRefused)
	assert.Zero(t, hits.Load())
}

// TestFederationManager_RefusesRedirectToReservedAddress serves discovery
// from an admitted listener that redirects to a loopback one: the redirect
// is refused when its connection is made.
func TestFederationManager_RefusesRedirectToReservedAddress(t *testing.T) {
	t.Parallel()
	var internalHits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		internalHits.Add(1)
	}))
	t.Cleanup(internal.Close)
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(public.Close)

	manager, providerStorage, _, _, _, _ := setupTestFederationManager(t)
	manager.httpClient = newFederationHTTPClientWithPolicy(policyAllowingOnly(t, public))
	ctx := context.Background()
	provider := createTestProvider("tenant1", "redirecting")
	provider.ID = "provider-redirecting"
	provider.IssuerURL = public.URL
	provider.AuthURL = ""
	provider.TokenURL = ""
	require.NoError(t, providerStorage.CreateProvider(ctx, provider))

	_, err := manager.BeginLogin(ctx, "tenant1", "redirecting", "https://app.example.com/callback")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrFederationDestinationRefused)
	assert.Zero(t, internalHits.Load())
}

// TestFederationManager_RefusesDiscoveredEndpointsOnReservedAddress serves a
// discovery document from an admitted listener that names token, userinfo
// and JWKS endpoints on a loopback listener: discovery succeeds, and each
// request to a discovered endpoint is refused.
func TestFederationManager_RefusesDiscoveredEndpointsOnReservedAddress(t *testing.T) {
	t.Parallel()
	var internalHits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		internalHits.Add(1)
	}))
	t.Cleanup(internal.Close)
	var public *httptest.Server
	public = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(&OIDCDiscoveryDocument{
			Issuer:                public.URL,
			AuthorizationEndpoint: public.URL + "/authorize",
			TokenEndpoint:         internal.URL + "/token",
			UserinfoEndpoint:      internal.URL + "/userinfo",
			JwksURI:               internal.URL + "/jwks",
		})
	}))
	t.Cleanup(public.Close)

	links := NewMemoryFederationStorage()
	providers := NewMemoryProviderStorage()
	manager, identityStore, _ := newKeyTestManager(t, providers, links)
	manager.httpClient = newFederationHTTPClientWithPolicy(policyAllowingOnly(t, public))
	ctx := context.Background()

	provider := createTestProvider("tenant1", "discovered")
	provider.ID = "provider-discovered"
	provider.IssuerURL = public.URL
	provider.AuthURL = ""
	provider.TokenURL = ""
	provider.UserInfoURL = ""
	provider.ApplyDefaults()
	persistTestProvider(t, providers, provider)

	stored, err := providers.GetProvider(ctx, "tenant1", provider.ID)
	require.NoError(t, err)

	alice, err := identityStore.CreateUser(ctx, "tenant1", CreateUserOptions{Lifecycle: LifecycleActive, ID: "user-a", Email: "a@example.com", Username: "user-a"})
	require.NoError(t, err)

	t.Run("token endpoint", func(t *testing.T) {
		err := manager.LinkAccountWithCode(ctx, alice.ID, "tenant1", provider.ID, "any-code")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrFederationDestinationRefused)
	})

	t.Run("token endpoint at the login callback", func(t *testing.T) {
		login, err := manager.BeginLogin(ctx, "tenant1", provider.Name, "https://app.example.com/callback")
		require.NoError(t, err)
		_, err = manager.HandleCallback(ctx, login.State, "any-code")
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrFederationDestinationRefused)
		assert.Zero(t, internalHits.Load(), "the refused token endpoint receives no request")
	})

	t.Run("userinfo endpoint", func(t *testing.T) {
		_, err := manager.extractClaims(ctx, stored, &oauth2.Token{AccessToken: "at"}, nil)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrFederationDestinationRefused)
	})

	t.Run("jwks endpoint", func(t *testing.T) {
		validator, err := manager.idTokenValidator(ctx, stored)
		require.NoError(t, err)
		signer := newOIDCMockIdP(t, provider.ClientID, time.Now())
		_, err = validator.Validate(ctx, signer.signedIDToken(public.URL, "", nil))
		require.Error(t, err)
		// The ID-token error reports the JWKS failure as text only.
		assert.ErrorContains(t, err, ErrFederationDestinationRefused.Error())
	})

	assert.Zero(t, internalHits.Load(), "no request reaches the loopback listener")
}
