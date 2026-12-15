package apimodule

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// grantRecordingAuthorizer is the node authorizer's stand-in: it answers each
// decision from a fixed allow flag and records what it was asked.
type grantRecordingAuthorizer struct {
	allow bool

	mu    sync.Mutex
	asked []string
}

func (a *grantRecordingAuthorizer) Authorize(_ context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, identity.Subject+" "+resource+":"+action)
	if !a.allow {
		return errors.New("denied")
	}
	return nil
}

func (a *grantRecordingAuthorizer) wasAsked(permission string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, q := range a.asked {
		if q == "alice "+permission {
			return true
		}
	}
	return false
}

// unifiedFederation serves a real federation server over a real manager
// through the module's own registration, behind an interceptor that binds an
// authenticated identity of tenant t1 the way go-qrdb's chain does.
func unifiedFederation(t *testing.T, authz qrdbsdk.Authorizer) (iampb.FederationServiceClient, iam.FederationManager, iam.FederationStorage) {
	t.Helper()
	links := iam.NewMemoryFederationStorage()
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(iam.NewMemoryProviderStorage()),
		iam.WithLinkStorage(links),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	fed := grpcapi.NewFederationServer(mgr, log)

	opts := []Option{WithHostGRPCServers(func() (HostGRPCServers, error) {
		return HostGRPCServers{Federation: fed}, nil
	})}
	if authz != nil {
		opts = append(opts, WithRequestFieldAuthorizer(func() qrdbsdk.Authorizer { return authz }))
	}
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t), opts...)
	require.NoError(t, err)
	conn := startBufconnModule(t, m, grpc.UnaryInterceptor(qrdbAuthenticated("t1")))
	return iampb.NewFederationServiceClient(conn), mgr, links
}

func autoProvisionRequest() *iampb.CreateProviderRequest {
	return &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "corp", ClientId: "c1", AutoProvision: true,
		Type: iampb.ProviderType_PROVIDER_TYPE_OIDC, IssuerUrl: "https://idp.example.com",
	}
}

func providerCount(t *testing.T, mgr iam.FederationManager) int {
	t.Helper()
	providers, err := mgr.ListProviders(context.Background(), "t1", iam.ListOptions{})
	require.NoError(t, err)
	return len(providers)
}

func TestUnifiedFederation_AutoProvisionWithRolesAssignIsServed(t *testing.T) {
	authz := &grantRecordingAuthorizer{allow: true}
	client, mgr, _ := unifiedFederation(t, authz)

	created, err := client.CreateProvider(context.Background(), autoProvisionRequest())
	require.NoError(t, err)
	stored, err := mgr.GetProvider(context.Background(), "t1", created.GetId())
	require.NoError(t, err)
	assert.True(t, stored.AutoProvision)
	assert.True(t, authz.wasAsked("roles:assign"), "the node authorizer decides roles:assign")
}

func TestUnifiedFederation_AutoProvisionWithoutRolesAssignIsRefused(t *testing.T) {
	authz := &grantRecordingAuthorizer{allow: false}
	client, mgr, _ := unifiedFederation(t, authz)

	_, err := client.CreateProvider(context.Background(), autoProvisionRequest())
	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "roles:assign")
	assert.Equal(t, 0, providerCount(t, mgr), "a refused create stores nothing")
}

func TestUnifiedFederation_CallerGrantWithoutAuthorizerFailsClosed(t *testing.T) {
	client, mgr, _ := unifiedFederation(t, nil)

	_, err := client.CreateProvider(context.Background(), autoProvisionRequest())
	require.Error(t, err)
	assert.Equal(t, codes.Unavailable, status.Code(err))
	assert.Equal(t, 0, providerCount(t, mgr), "a refused create stores nothing")
}

func TestUnifiedFederation_DeleteLinkedProvider(t *testing.T) {
	for _, allow := range []bool{false, true} {
		authz := &grantRecordingAuthorizer{allow: allow}
		client, mgr, links := unifiedFederation(t, authz)
		ctx := context.Background()
		require.NoError(t, mgr.RegisterProvider(ctx, &iam.ExternalProvider{
			ID: "p1", TenantID: "t1", Name: "idp", Type: iam.ProviderTypeOIDC,
			Enabled: true, ClientID: "client", IssuerURL: "https://idp.example.com",
		}))
		require.NoError(t, links.CreateLink(ctx, &iam.FederatedIdentity{
			ID: "link-1", UserID: 501, TenantID: "t1", ProviderID: "p1", ExternalID: "ext-1", LastLogin: time.Now(),
		}))

		_, err := client.DeleteProvider(ctx, &iampb.DeleteProviderRequest{TenantId: "t1", ProviderId: "p1"})
		_, getErr := mgr.GetProvider(ctx, "t1", "p1")
		if !allow {
			require.Error(t, err)
			assert.Equal(t, codes.PermissionDenied, status.Code(err))
			assert.NoError(t, getErr, "a refused delete keeps the provider")
			_, linkErr := links.GetLinkByExternal(ctx, "p1", "ext-1")
			assert.NoError(t, linkErr, "a refused delete keeps the link")
			continue
		}
		require.NoError(t, err)
		assert.Error(t, getErr, "an allowed delete removes the provider")
		assert.True(t, authz.wasAsked("roles:assign"))
	}
}
