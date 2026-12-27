package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestGRPCClientOptions_NamedTenant checks that a non-empty --tenant adds
// exactly one option (the x-tenant-id metadata) and an empty one adds none.
func TestGRPCClientOptions_NamedTenant(t *testing.T) {
	origTokenFile, origTimeout, origDataDir, origTenant := authTokenFile, globalTimeout, dataDir, globalTenantID
	defer func() {
		authTokenFile, globalTimeout, dataDir, globalTenantID = origTokenFile, origTimeout, origDataDir, origTenant
	}()
	globalTimeout = 5 * time.Second
	dataDir = t.TempDir()
	authTokenFile = filepath.Join(t.TempDir(), "missing.json")

	globalTenantID = ""
	without := grpcClientOptions()
	globalTenantID = "tenant-a"
	with := grpcClientOptions()

	require.Len(t, with, len(without)+1, "--tenant adds exactly the x-tenant-id metadata option")
}

// TestMCPSecretsClient_NamedTenant checks that secrets store and get pass
// --tenant as the tenant_id tool argument, and omit it when --tenant is empty.
func TestMCPSecretsClient_NamedTenant(t *testing.T) {
	origTenant := globalTenantID
	defer func() { globalTenantID = origTenant }()

	for _, tenantID := range []string{"tenant-a", ""} {
		globalTenantID = tenantID
		seen := map[string]interface{}{}
		client := newMockMCPSecretsClient(t, func(_ context.Context, _, method string, req interface{}) (interface{}, error) {
			args, ok := req.(map[string]interface{})
			require.True(t, ok)
			v, present := args["tenant_id"]
			if present {
				seen[method] = v
			}
			return marshalResp(map[string]interface{}{"secret_id": "db/prod", "version": float64(1)}), nil
		})

		_, err := client.StoreSecret(context.Background(), &service.StoreSecretRequest{Name: "db/prod", Data: []byte("s")})
		require.NoError(t, err)
		_, err = client.GetSecret(context.Background(), &service.GetSecretRequest{SecretID: "db/prod"})
		require.NoError(t, err)

		if tenantID == "" {
			assert.Empty(t, seen)
		} else {
			assert.Equal(t, map[string]interface{}{
				"quicbaas_secrets_store": tenantID,
				"quicbaas_secrets_get":   tenantID,
			}, seen)
		}
	}
}

// TestNamedTenant_DefaultSystemNamesNoTenant checks that --tenant left at its
// system default names no tenant on the wire (no x-tenant-id metadata, no SDK
// tenant), so a tenant user's call is not refused for naming the system
// tenant, while an explicit --tenant, system included, is still named.
func TestNamedTenant_DefaultSystemNamesNoTenant(t *testing.T) {
	origTokenFile, origTimeout, origDataDir, origTenant := authTokenFile, globalTimeout, dataDir, globalTenantID
	flag := rootCmd.PersistentFlags().Lookup("tenant")
	require.NotNil(t, flag)
	origChanged := flag.Changed
	defer func() {
		authTokenFile, globalTimeout, dataDir, globalTenantID = origTokenFile, origTimeout, origDataDir, origTenant
		flag.Changed = origChanged
	}()
	globalTimeout = 5 * time.Second
	dataDir = t.TempDir()
	authTokenFile = filepath.Join(t.TempDir(), "missing.json")

	globalTenantID = ""
	flag.Changed = false
	without := grpcClientOptions()
	sdkWithout, err := buildSDKClientOptionsWithToken("")
	require.NoError(t, err)

	globalTenantID = qrdbsdk.SystemTenantID
	assert.Len(t, grpcClientOptions(), len(without), "the default --tenant names no tenant over gRPC")
	sdkDefault, err := buildSDKClientOptionsWithToken("")
	require.NoError(t, err)
	assert.Len(t, sdkDefault, len(sdkWithout), "the default --tenant names no tenant through the SDK")
	assert.Empty(t, namedTenantID())

	flag.Changed = true
	assert.Len(t, grpcClientOptions(), len(without)+1, "an explicit --tenant system is named over gRPC")
	sdkExplicit, err := buildSDKClientOptionsWithToken("")
	require.NoError(t, err)
	assert.Len(t, sdkExplicit, len(sdkWithout)+1, "an explicit --tenant system is named through the SDK")
	assert.Equal(t, qrdbsdk.SystemTenantID, namedTenantID())
}

// TestAuthFactorAdd_FIDO2CeremonyKeepsRouteTenant checks that the FIDO2
// ceremony's per-tenant routes get a tenant on the call's context whether or
// not --tenant was typed, and that the command's own --tenant, system
// included, counts as named on data calls.
func TestAuthFactorAdd_FIDO2CeremonyKeepsRouteTenant(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("tenant")
	require.NotNil(t, flag)
	for _, tc := range []struct {
		name      string
		local     string
		wantRoute string
		wantNamed string
	}{
		{name: "no --tenant", local: "", wantRoute: qrdbsdk.SystemTenantID, wantNamed: ""},
		{name: "command --tenant system", local: qrdbsdk.SystemTenantID, wantRoute: qrdbsdk.SystemTenantID, wantNamed: qrdbsdk.SystemTenantID},
		{name: "command --tenant acme", local: "acme", wantRoute: "acme", wantNamed: "acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origTenant, origChanged := globalTenantID, flag.Changed
			t.Cleanup(func() { globalTenantID, flag.Changed = origTenant, origChanged })
			globalTenantID, flag.Changed = qrdbsdk.SystemTenantID, false

			var route, named string
			withCanonicalFIDO2EnrollFunc(t, func(ctx context.Context, _ *canonicalAuthFactorAddFlags) (string, error) {
				route, named = sdktransport.TenantFromContext(ctx), namedTenantID()
				return "AQIDBAUGBwgJCgsMDQ4PEA", nil
			})
			require.NoError(t, runCanonicalAuthFactorAdd(context.Background(), &canonicalAuthFactorAddFlags{
				factorType: "fido2", label: "yubikey-5", user: "alice", tenant: tc.local,
			}))
			assert.Equal(t, tc.wantRoute, route, "the ceremony's route tenant")
			assert.Equal(t, tc.wantNamed, named, "the tenant data calls name")
		})
	}
}

// TestAuthFactorRotate_FIDO2CeremonyKeepsRouteTenant checks that rotating a
// FIDO2 factor runs the ceremony on the route tenant of the command's own
// --tenant when one is typed, system included, and names it on data calls;
// with --tenant left at its system default the ceremony still runs on the
// system tenant's routes while data calls name no tenant. The stubbed
// ceremony fails after recording, so no revoke follows.
func TestAuthFactorRotate_FIDO2CeremonyKeepsRouteTenant(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("tenant")
	require.NotNil(t, flag)
	for _, tc := range []struct {
		name      string
		local     string
		wantRoute string
		wantNamed string
	}{
		{name: "no --tenant", local: "", wantRoute: qrdbsdk.SystemTenantID, wantNamed: ""},
		{name: "command --tenant system", local: qrdbsdk.SystemTenantID, wantRoute: qrdbsdk.SystemTenantID, wantNamed: qrdbsdk.SystemTenantID},
		{name: "command --tenant acme", local: "acme", wantRoute: "acme", wantNamed: "acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origTenant, origChanged := globalTenantID, flag.Changed
			t.Cleanup(func() { globalTenantID, flag.Changed = origTenant, origChanged })
			globalTenantID, flag.Changed = qrdbsdk.SystemTenantID, false

			cl, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(&mocks.MockQuicBaaS{}))
			require.NoError(t, err)
			t.Cleanup(func() { _ = cl.Close() })
			withFakeSDKClientForCanonicalAuth(t, cl, nil)

			stop := errors.New("ceremony stopped by the test")
			var route, named string
			ran := false
			withCanonicalFIDO2EnrollFunc(t, func(ctx context.Context, _ *canonicalAuthFactorAddFlags) (string, error) {
				ran = true
				route, named = sdktransport.TenantFromContext(ctx), namedTenantID()
				return "", stop
			})
			err = runCanonicalAuthFactorRotate(context.Background(), "old-factor", &canonicalAuthFactorAddFlags{
				factorType: "fido2", label: "yubikey-5", user: "alice", tenant: tc.local,
			})
			require.ErrorIs(t, err, stop)
			require.True(t, ran, "the ceremony ran")
			assert.Equal(t, tc.wantRoute, route, "the ceremony's route tenant")
			assert.Equal(t, tc.wantNamed, named, "the tenant data calls name")
		})
	}
}

// TestSDKClientTenantID checks the tenant the CLI gives the SDK's WithTenant:
// the embedded transport keeps --tenant at its system default so its
// in-process clients have a tenant to bind, while a network transport names
// only a tenant the user set.
func TestSDKClientTenantID(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("tenant")
	require.NotNil(t, flag)
	origTenant, origChanged := globalTenantID, flag.Changed
	t.Cleanup(func() { globalTenantID, flag.Changed = origTenant, origChanged })

	globalTenantID, flag.Changed = qrdbsdk.SystemTenantID, false
	assert.Equal(t, qrdbsdk.SystemTenantID, sdkClientTenantID("embedded"))
	for _, tr := range []string{"grpc", "rest", "quic", "unix", "mcp", ""} {
		assert.Empty(t, sdkClientTenantID(tr), "transport %q", tr)
	}

	globalTenantID, flag.Changed = "acme", true
	for _, tr := range []string{"embedded", "grpc", "rest", "quic", "unix", "mcp"} {
		assert.Equal(t, "acme", sdkClientTenantID(tr), "transport %q", tr)
	}
}
