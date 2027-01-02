//go:build rest && mcp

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

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	iamsdk "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	sdkembedded "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/embedded"
	sdkgrpc "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	sdkmcp "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
	sdkquic "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
	sdkrest "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
	sdkunix "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/unix"
)

const appParityTenant = "acme"

// appParityComponents serves one application manager; the application verbs
// read nothing else from IAMComponents.
type appParityComponents struct {
	service.IAMComponents
	apps *iam.AppManager
}

func (c *appParityComponents) GetAppManager() *iam.AppManager { return c.apps }

// The REST server asks for both of these when it starts.
func (c *appParityComponents) GetTenantManager() iam.TenantManager  { return nil }
func (c *appParityComponents) GetIdentityStore() *iam.IdentityStore { return nil }

// appParityRaftNode satisfies the builder; the application verbs never reach it.
type appParityRaftNode struct {
	interfaces.RaftNode
}

// appParityServer is one application manager behind the server's own REST,
// gRPC and MCP handlers.
type appParityServer struct {
	apps   *iam.AppManager
	facade service.QuicBaaS
	cert   tls.Certificate
	pool   *x509.CertPool
}

func newAppParityServer(t *testing.T) *appParityServer {
	t.Helper()
	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil)
	facade, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 60 * time.Second}).
		WithRaftNode(&appParityRaftNode{}).
		Build()
	require.NoError(t, err)
	facade.SetIAMProvider(&appParityComponents{apps: apps})

	cert := newAppParityCertificate(t, "localhost")
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	return &appParityServer{apps: apps, facade: facade, cert: cert, pool: pool}
}

// newAppParityCertificate makes a self-signed certificate for this host.
func newAppParityCertificate(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func (s *appParityServer) serverTLS(protos ...string) *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS13, NextProtos: protos}
}

func (s *appParityServer) client(address string) *transport.Config {
	return &transport.Config{
		Address:   address,
		Timeout:   60 * time.Second,
		TLSConfig: &tls.Config{RootCAs: s.pool, MinVersion: tls.VersionTLS13},
	}
}

// httpHandler mounts the application handlers on the paths the server serves
// them on, behind a caller bound to the tenant.
func (s *appParityServer) httpHandler(t *testing.T) http.Handler {
	t.Helper()
	srv, err := restapi.NewServer(s.facade, restapi.DefaultConfig(), parityLogger(t))
	require.NoError(t, err)
	h := restapi.NewIAMHandler(restapi.IAMHandlerDependencies{Server: srv})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(tenantctx.WithTenant(r.Context(), appParityTenant)))
		})
	})
	router.Post("/api/v1/tenants/{tenant_id}/apps", h.RegisterApp)
	router.Get("/api/v1/tenants/{tenant_id}/apps/{client_id}", h.GetApp)
	return router
}

func (s *appParityServer) rest(t *testing.T) (transport.Transport, error) {
	server := httptest.NewUnstartedServer(s.httpHandler(t))
	server.TLS = s.serverTLS()
	server.StartTLS()
	t.Cleanup(server.Close)
	return sdkrest.New(s.client(server.URL))
}

func (s *appParityServer) quic(t *testing.T) (transport.Transport, error) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http3.Server{TLSConfig: s.serverTLS("h3"), Handler: s.httpHandler(t)}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = server.Serve(conn) // returns ErrServerClosed at cleanup
	}()
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		_ = conn.Close() // the server may have closed it already
		<-served
	})
	return sdkquic.New(s.client(conn.LocalAddr().String()))
}

// serveGRPC serves the server's own IAM service on listener.
func (s *appParityServer) serveGRPC(t *testing.T, listener net.Listener) {
	t.Helper()
	server := grpclib.NewServer(
		grpclib.Creds(credentials.NewTLS(s.serverTLS())),
		grpclib.UnaryInterceptor(func(ctx context.Context, req any, _ *grpclib.UnaryServerInfo, handler grpclib.UnaryHandler) (any, error) {
			return handler(tenantctx.WithTenant(ctx, appParityTenant), req)
		}),
	)
	adapter := grpcapi.NewIAMServiceAdapter(nil, nil, nil, s.apps, nil, nil)
	iampb.RegisterIAMServiceServer(server, grpcapi.NewIAMServer(adapter, parityLogger(t)))
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, <-served)
	})
}

func (s *appParityServer) grpc(t *testing.T) (transport.Transport, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s.serveGRPC(t, listener)
	return sdkgrpc.New(s.client(listener.Addr().String()))
}

func (s *appParityServer) unix(t *testing.T) (transport.Transport, error) {
	// t.TempDir paths can exceed the 107-byte limit of a socket path.
	dir, err := os.MkdirTemp("", "ap")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	socket := filepath.Join(dir, "qb.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	s.serveGRPC(t, listener)
	return sdkunix.New(s.client(socket))
}

func (s *appParityServer) mcp(t *testing.T) (transport.Transport, error) {
	registry := mcpapi.NewToolRegistry(s.facade, parityLogger(t))
	server := mcpserver.NewMCPServer("apps", "1.0.0")
	for _, name := range []string{"quicbaas_iam_app_register", "quicbaas_iam_app_get"} {
		server.AddTool(mcpgo.NewTool(name), func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			result, err := registry.ExecuteTool(ctx, name, req.GetArguments())
			if err != nil {
				return mcpapi.ToolErrorResult(nil, name, err), nil
			}
			out, err := json.Marshal(result)
			if err != nil {
				return nil, err
			}
			return mcpgo.NewToolResultText(string(out)), nil
		})
	}
	httpServer := servertest.NewTestStreamableHTTPServer(server,
		mcpserver.WithHTTPContextFunc(func(ctx context.Context, _ *http.Request) context.Context {
			return tenantctx.WithTenant(ctx, appParityTenant)
		}),
	)
	t.Cleanup(httpServer.Close)
	return sdkmcp.New(&transport.Config{Address: httpServer.URL, Timeout: 60 * time.Second},
		sdkmcp.WithInsecurePlaintextCredentials())
}

func (s *appParityServer) embedded(*testing.T) (transport.Transport, error) {
	return sdkembedded.New(s.facade)
}

// TestRegisterApp_JWKSOnEveryTransport registers a client with its
// certificates, and one with the address of its set, through the SDK on each
// transport, and reads both back: what the client sent is what is stored.
func TestRegisterApp_JWKSOnEveryTransport(t *testing.T) {
	transports := map[string]func(*appParityServer, *testing.T) (transport.Transport, error){
		"rest":     (*appParityServer).rest,
		"quic":     (*appParityServer).quic,
		"grpc":     (*appParityServer).grpc,
		"unix":     (*appParityServer).unix,
		"mcp":      (*appParityServer).mcp,
		"embedded": (*appParityServer).embedded,
	}
	clientCert := newAppParityCertificate(t, "billing").Leaf
	set, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: clientCert.PublicKey, Certificates: []*x509.Certificate{clientCert}},
	}})
	require.NoError(t, err)
	const setURI = "https://billing.example.com/jwks.json"

	for name, open := range transports {
		t.Run(name, func(t *testing.T) {
			s := newAppParityServer(t)
			tr, err := open(s, t)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, tr.Close()) })
			apps := iamsdk.NewAppClient(tr)
			ctx, cancel := context.WithTimeout(tenantctx.WithTenant(t.Context(), appParityTenant), 2*time.Minute)
			defer cancel()

			register := func(name, jwks, jwksURI string) *iamsdk.Application {
				created, err := apps.Register(ctx, appParityTenant, &iamsdk.RegisterAppRequest{
					Name:                    name,
					RedirectURIs:            []string{"https://billing.example.com/cb"},
					GrantTypes:              []iamsdk.GrantType{iamsdk.GrantTypeClientCredentials},
					TokenEndpointAuthMethod: iamsdk.TokenEndpointAuthSelfSignedTLSClientAuth,
					JWKS:                    jwks,
					JWKSURI:                 jwksURI,
				})
				require.NoError(t, err)
				got, err := apps.Get(ctx, appParityTenant, created.ClientID)
				require.NoError(t, err)
				assert.Equal(t, iamsdk.TokenEndpointAuthSelfSignedTLSClientAuth, got.TokenEndpointAuthMethod)
				return got
			}

			withSet := register("billing", string(set), "")
			assert.JSONEq(t, string(set), withSet.JWKS)
			assert.Empty(t, withSet.JWKSURI)
			stored, err := s.apps.GetAppInTenant(ctx, appParityTenant, withSet.ClientID)
			require.NoError(t, err)
			assert.JSONEq(t, string(set), stored.JWKS)

			withURI := register("billing-uri", "", setURI)
			assert.Equal(t, setURI, withURI.JWKSURI)
			assert.Empty(t, withURI.JWKS)

			// The refusal travels too: a set and an address together.
			_, err = apps.Register(ctx, appParityTenant, &iamsdk.RegisterAppRequest{
				Name:                    "both",
				RedirectURIs:            []string{"https://billing.example.com/cb"},
				GrantTypes:              []iamsdk.GrantType{iamsdk.GrantTypeClientCredentials},
				TokenEndpointAuthMethod: iamsdk.TokenEndpointAuthSelfSignedTLSClientAuth,
				JWKS:                    string(set),
				JWKSURI:                 setURI,
			})
			assert.Error(t, err)

			// A certificate client may use only client_credentials, and the
			// refusal travels on every transport: nothing is stored.
			_, err = apps.Register(ctx, appParityTenant, &iamsdk.RegisterAppRequest{
				Name:                    "billing-code",
				RedirectURIs:            []string{"https://billing.example.com/cb"},
				GrantTypes:              []iamsdk.GrantType{iamsdk.GrantTypeAuthorizationCode, iamsdk.GrantTypeClientCredentials},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: iamsdk.TokenEndpointAuthSelfSignedTLSClientAuth,
				JWKS:                    string(set),
			})
			require.Error(t, err)
			assert.ErrorContains(t, err, iam.GrantTypeAuthorizationCode)
			all, err := s.apps.ListApps(ctx, appParityTenant, iam.ListOptions{})
			require.NoError(t, err)
			for _, app := range all {
				assert.NotEqual(t, "billing-code", app.Name, "a refused registration was stored")
			}
		})
	}
}
