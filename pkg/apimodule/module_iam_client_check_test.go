//go:build rest && mcp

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

package apimodule

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	sdkiam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	sdkquic "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/quic"
)

// clientCheckTransports is every transport the client check must work on.
var clientCheckTransports = []string{"embedded", "rest", "quic", "grpc", "unix", "mcp"}

// clientCheckComponents serves one app manager; the app verbs read nothing
// else from IAMComponents.
type clientCheckComponents struct {
	service.IAMComponents
	apps *iam.AppManager
}

func (c *clientCheckComponents) GetAppManager() *iam.AppManager { return c.apps }

// clientCheckRaftNode satisfies the service builder; the app verbs never
// reach it.
type clientCheckRaftNode struct{ interfaces.RaftNode }

// clientCheckFacade answers the app verbs of every transport from one app
// manager: REST and embedded ask for the manager, MCP for the IAM service.
type clientCheckFacade struct {
	*mocks.MockQuicBaaS
	apps       *iam.AppManager
	iamService service.IAMService
}

func (f *clientCheckFacade) GetAppManager(context.Context) (*iam.AppManager, error) {
	return f.apps, nil
}

func (f *clientCheckFacade) IAM() service.IAMService { return f.iamService }

// clientCheckAppClients returns the SDK app client of every transport, all
// served by the production server side over apps and all calling as
// parityProjectTenant.
func clientCheckAppClients(t *testing.T, apps *iam.AppManager) map[string]sdkiam.AppClient {
	t.Helper()

	built, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&clientCheckRaftNode{}).
		Build()
	require.NoError(t, err)
	built.SetIAMProvider(&clientCheckComponents{apps: apps})
	accessor, ok := built.(interface{ IAM() service.IAMService })
	require.True(t, ok, "the built service must expose IAM()")

	facade := &clientCheckFacade{MockQuicBaaS: mocks.NewMockQuicBaaS(), apps: apps, iamService: accessor.IAM()}
	transports := parityTransports(t, facade, func(srv grpclib.ServiceRegistrar) {
		adapter := grpcapi.NewIAMServiceAdapter(nil, nil, nil, apps, nil, nil)
		iampb.RegisterIAMServiceServer(srv, grpcapi.NewIAMServer(adapter, testLogger(t)))
	})
	transports["quic"] = clientCheckQUICTransport(t, facade)

	clients := make(map[string]sdkiam.AppClient, len(transports))
	for name, tr := range transports {
		clients[name] = sdkiam.NewAppClient(tr)
	}
	for _, name := range clientCheckTransports {
		require.Contains(t, clients, name)
	}
	return clients
}

// clientCheckQUICTransport serves the REST router over HTTP/3 and returns the
// SDK's QUIC transport to it.
func clientCheckQUICTransport(t *testing.T, facade service.QuicBaaS) transport.Transport {
	t.Helper()

	restSrv, err := restapi.NewServer(facade, restapi.DefaultConfig(), testLogger(t))
	require.NoError(t, err)
	serverTLS, clientTLS := parityTLS(t)
	packetConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http3.Server{
		Handler:   parityTenantHandler(restSrv.GetRouter()),
		TLSConfig: http3.ConfigureTLSConfig(serverTLS),
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(packetConn) }()
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		assert.ErrorIs(t, <-served, http.ErrServerClosed)
		assert.NoError(t, packetConn.Close())
	})

	tr, err := sdkquic.New(&transport.Config{
		Address: packetConn.LocalAddr().String(),
		Timeout: 5 * time.Second,
		TLSConfig: &tls.Config{
			RootCAs: clientTLS.RootCAs, ServerName: clientTLS.ServerName, MinVersion: tls.VersionTLS13,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, tr.Close()) })
	return tr
}

// registerCheckedApp registers a client in tenantID and returns it with its
// plaintext secret.
func registerCheckedApp(t *testing.T, apps *iam.AppManager, tenantID, name string) *iam.Application {
	t.Helper()
	app, err := apps.RegisterApp(context.Background(), tenantID, iam.RegisterAppOptions{
		Name:       name,
		GrantTypes: []string{iam.GrantTypeClientCredentials},
	})
	require.NoError(t, err)
	require.NotEmpty(t, app.ClientSecret)
	return app
}

// TestValidateClient_RotatedSecretOnEveryTransport rotates a client's secret
// over each transport: the new secret is accepted and the old one refused.
func TestValidateClient_RotatedSecretOnEveryTransport(t *testing.T) {
	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil)
	// The embedded transport takes the caller's tenant from the context; the
	// servers of the other transports bind it.
	ctx := tenantctx.WithTenant(context.Background(), parityProjectTenant)

	for name, client := range clientCheckAppClients(t, apps) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app := registerCheckedApp(t, apps, parityProjectTenant, "rotate-"+name)

			valid, err := client.ValidateClient(ctx, app.ClientID, app.ClientSecret)
			require.NoError(t, err)
			require.True(t, valid, "the issued secret must be accepted before the rotation")

			rotated, err := client.RotateSecret(ctx, parityProjectTenant, app.ClientID)
			require.NoError(t, err)
			require.NotEmpty(t, rotated.ClientSecret)
			require.NotEqual(t, app.ClientSecret, rotated.ClientSecret)

			valid, err = client.ValidateClient(ctx, app.ClientID, rotated.ClientSecret)
			require.NoError(t, err)
			assert.True(t, valid, "the new secret must be accepted")

			valid, err = client.ValidateClient(ctx, app.ClientID, app.ClientSecret)
			require.NoError(t, err)
			assert.False(t, valid, "the old secret must be refused")
		})
	}
}

// TestValidateClient_OneRefusalOnEveryTransport proves a wrong secret, an
// unknown client, a disabled client and another tenant's client get the same
// answer on each transport, and that enabling the client again restores it.
func TestValidateClient_OneRefusalOnEveryTransport(t *testing.T) {
	apps := iam.NewAppManager(iam.NewMemoryStorage(), nil)
	// The embedded transport takes the caller's tenant from the context; the
	// servers of the other transports bind it.
	ctx := tenantctx.WithTenant(context.Background(), parityProjectTenant)
	foreign := registerCheckedApp(t, apps, "tenant-other", "foreign")

	for name, client := range clientCheckAppClients(t, apps) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active := registerCheckedApp(t, apps, parityProjectTenant, "active-"+name)
			disabled := registerCheckedApp(t, apps, parityProjectTenant, "disabled-"+name)

			off, on := false, true
			updated, err := client.Update(ctx, parityProjectTenant, disabled.ClientID, &sdkiam.UpdateAppRequest{Enabled: &off})
			require.NoError(t, err)
			assert.False(t, updated.Enabled, "the update must report the client disabled")
			read, err := client.Get(ctx, parityProjectTenant, disabled.ClientID)
			require.NoError(t, err)
			assert.False(t, read.Enabled, "a disabled client must read back disabled")

			refused := map[string][2]string{
				"wrong secret":    {active.ClientID, "wrong-secret"},
				"unknown client":  {"app_unknown", active.ClientSecret},
				"disabled client": {disabled.ClientID, disabled.ClientSecret},
				"other tenant":    {foreign.ClientID, foreign.ClientSecret},
			}
			for reason, pair := range refused {
				valid, err := client.ValidateClient(ctx, pair[0], pair[1])
				assert.NoError(t, err, reason)
				assert.False(t, valid, reason)
			}

			updated, err = client.Update(ctx, parityProjectTenant, disabled.ClientID, &sdkiam.UpdateAppRequest{Enabled: &on})
			require.NoError(t, err)
			assert.True(t, updated.Enabled, "the update must report the client enabled")
			valid, err := client.ValidateClient(ctx, disabled.ClientID, disabled.ClientSecret)
			require.NoError(t, err)
			assert.True(t, valid, "an enabled client must be accepted again")
		})
	}
}
