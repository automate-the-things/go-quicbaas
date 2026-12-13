package apimodule

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	apigrpc "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/mocks"
)

// hostSessionServer answers ListSessions so a test can tell the host's
// session server was reached through the module.
type hostSessionServer struct {
	iampb.UnimplementedSessionServiceServer
}

func (hostSessionServer) ListSessions(_ context.Context, _ *iampb.ListSessionsRequest) (*iampb.ListSessionsResponse, error) {
	return &iampb.ListSessionsResponse{Total: 7}, nil
}

// TestModule_HostGRPCServers_ServedThroughTheModule proves the host's
// session server is mounted on the module's server, asked for on each call.
func TestModule_HostGRPCServers_ServedThroughTheModule(t *testing.T) {
	var resolved atomic.Int32
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			resolved.Add(1)
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)

	client := iampb.NewSessionServiceClient(startBufconnModule(t, m))
	for range 2 {
		resp, err := client.ListSessions(context.Background(), &iampb.ListSessionsRequest{})
		require.NoError(t, err)
		assert.Equal(t, int32(7), resp.GetTotal())
	}
	assert.Equal(t, int32(2), resolved.Load(), "the module caches nothing: the host owns memoization")
}

// TestModule_HostGRPCServers_NotReadyIsNotCached proves a host that is still
// initialising answers with its own error and that the module caches
// nothing: once the host is ready, the next call reaches its server. Before
// the fix the module memoized the first resolution in its bundle, so a call
// that arrived before IAM attached pinned an empty host for good.
func TestModule_HostGRPCServers_NotReadyIsNotCached(t *testing.T) {
	var ready atomic.Bool
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			if !ready.Load() {
				return HostGRPCServers{}, status.Error(codes.Unavailable, "host initialising")
			}
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)
	client := iampb.NewSessionServiceClient(startBufconnModule(t, m))

	_, err = client.ListSessions(context.Background(), &iampb.ListSessionsRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "before the host is ready: got %v", err)

	ready.Store(true)
	resp, err := client.ListSessions(context.Background(), &iampb.ListSessionsRequest{})
	require.NoError(t, err)
	assert.Equal(t, int32(7), resp.GetTotal())
}

// TestModule_HostGRPCServers_UnavailableWithoutTheOption proves a module
// built without WithHostGRPCServers answers Unavailable for the host
// services instead of Unimplemented or a nil dereference.
func TestModule_HostGRPCServers_UnavailableWithoutTheOption(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t))
	require.NoError(t, err)
	conn := startBufconnModule(t, m)

	_, err = iampb.NewSessionServiceClient(conn).ListSessions(context.Background(), &iampb.ListSessionsRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "session: got %v", err)

	_, err = iampb.NewFederationServiceClient(conn).ListProviders(context.Background(), &iampb.ListProvidersRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "federation: got %v", err)
}

// TestModule_NodeMountedServices_ContributeTheirPermissions proves the
// services mounted for #1696 contribute their permissions, so a role can be
// granted them on the node.
func TestModule_NodeMountedServices_ContributeTheirPermissions(t *testing.T) {
	set := map[string]struct{}{}
	contributeGRPCPermissions(set)
	for _, perm := range []string{
		"agents:read", "agents:write",
		"sdlc:read", "sdlc:bind", "sdlc:unbind", "sdlc:issue_create",
		"service_registry:read", "service_registry:register",
		"services:deploy", "services:control",
		"users:read", "users:update",
		"tenants:create", "tenants:read", "tenants:delete",
		"audit:query", "audit:read",
		"permissions:resolve",
		"policy_documents:read", "policy_documents:write",
	} {
		_, ok := set[perm]
		assert.True(t, ok, "the gRPC registrations must contribute %s", perm)
	}
}

// hostIAMServer answers ListWebAuthnCredentials with a marker so a test can
// tell the host's IAMService instance served the call.
type hostIAMServer struct {
	iampb.UnimplementedIAMServiceServer
}

func (hostIAMServer) ListWebAuthnCredentials(_ context.Context, _ *iampb.ListWebAuthnCredentialsRequest) (*iampb.ListWebAuthnCredentialsResponse, error) {
	return &iampb.ListWebAuthnCredentialsResponse{Total: 41}, nil
}

// TestModule_ServesTheHostIAMService pins that the module mounts the host's
// IAMService, so the node's Unix and TCP servers keep the IAMService the
// legacy Unix listener served, and that a nil IAM field answers Unavailable
// like the other host services.
func TestModule_ServesTheHostIAMService(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{IAM: hostIAMServer{}}, nil
		}))
	require.NoError(t, err)

	resp, err := iampb.NewIAMServiceClient(startBufconnModule(t, m)).
		ListWebAuthnCredentials(context.Background(), &iampb.ListWebAuthnCredentialsRequest{})
	require.NoError(t, err)
	assert.Equal(t, int32(41), resp.GetTotal(), "the host's IAMService must answer")

	nilIAM, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)
	_, err = iampb.NewIAMServiceClient(startBufconnModule(t, nilIAM)).
		ListWebAuthnCredentials(context.Background(), &iampb.ListWebAuthnCredentialsRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "nil IAM: got %v", err)
}

// hostAuditServer is a host-built AuditService whose QueryAuditEvents answers
// a marker total, so a test can tell the host's instance served the call.
type hostAuditServer struct {
	iampb.UnimplementedAuditServiceServer
}

func (hostAuditServer) QueryAuditEvents(_ context.Context, _ *iampb.QueryAuditEventsRequest) (*iampb.QueryAuditEventsResponse, error) {
	return &iampb.QueryAuditEventsResponse{Total: 43}, nil
}

// TestModule_ServesTheHostAuditService verifies the node mounts the
// host-built AuditService, and that a nil Audit field answers Unavailable.
func TestModule_ServesTheHostAuditService(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Audit: hostAuditServer{}}, nil
		}))
	require.NoError(t, err)

	resp, err := iampb.NewAuditServiceClient(startBufconnModule(t, m)).
		QueryAuditEvents(context.Background(), &iampb.QueryAuditEventsRequest{})
	require.NoError(t, err)
	assert.Equal(t, int32(43), resp.GetTotal(), "the host's AuditService must answer")

	nilAudit, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)
	_, err = iampb.NewAuditServiceClient(startBufconnModule(t, nilAudit)).
		QueryAuditEvents(context.Background(), &iampb.QueryAuditEventsRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "nil Audit: got %v", err)
}

// hostPEPServer is a host-built PEPService whose Check answers a marker
// policy, so a test can tell the host's instance served the call.
type hostPEPServer struct {
	iampb.UnimplementedPEPServiceServer
}

func (hostPEPServer) Check(_ context.Context, _ *iampb.CheckRequest) (*iampb.CheckResponse, error) {
	return &iampb.CheckResponse{MatchedPolicy: "host-pep"}, nil
}

// TestModule_ServesTheHostPEPService verifies the node mounts the host-built
// PEPService, and that a nil PEP field answers Unavailable.
func TestModule_ServesTheHostPEPService(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{PEP: hostPEPServer{}}, nil
		}))
	require.NoError(t, err)

	resp, err := iampb.NewPEPServiceClient(startBufconnModule(t, m)).
		Check(context.Background(), &iampb.CheckRequest{})
	require.NoError(t, err)
	assert.Equal(t, "host-pep", resp.GetMatchedPolicy(), "the host's PEPService must answer")

	nilPEP, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)
	_, err = iampb.NewPEPServiceClient(startBufconnModule(t, nilPEP)).
		Check(context.Background(), &iampb.CheckRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "nil PEP: got %v", err)
}

// hostPolicyDocsServer stands in for the host-built PolicyDocumentService.
type hostPolicyDocsServer struct {
	pb.UnimplementedPolicyDocumentServiceServer
}

func (hostPolicyDocsServer) GetPolicyDocument(context.Context, *pb.GetPolicyDocumentRequest) (*pb.PolicyDocumentResponse, error) {
	return &pb.PolicyDocumentResponse{Name: "host-policy-docs"}, nil
}

func TestModule_ServesTheHostPolicyDocumentService(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{PolicyDocuments: hostPolicyDocsServer{}}, nil
		}))
	require.NoError(t, err)

	resp, err := pb.NewPolicyDocumentServiceClient(startBufconnModule(t, m)).
		GetPolicyDocument(context.Background(), &pb.GetPolicyDocumentRequest{})
	require.NoError(t, err)
	assert.Equal(t, "host-policy-docs", resp.GetName(), "the host's PolicyDocumentService must answer")

	nilDocs, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t),
		WithHostGRPCServers(func() (HostGRPCServers, error) {
			return HostGRPCServers{Session: hostSessionServer{}}, nil
		}))
	require.NoError(t, err)
	_, err = pb.NewPolicyDocumentServiceClient(startBufconnModule(t, nilDocs)).
		GetPolicyDocument(context.Background(), &pb.GetPolicyDocumentRequest{})
	assert.Equal(t, codes.Unavailable, status.Code(err), "nil PolicyDocuments: got %v", err)
}

// TestModule_IAMInviteMethodsArePublic pins that the four IAMService invite
// RPCs the legacy interceptor admits without authentication are public here.
func TestModule_IAMInviteMethodsArePublic(t *testing.T) {
	composed := &mocks.MockQuicBaaS{}
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t))
	require.NoError(t, err)
	public := m.PublicGRPCMethods()
	for _, method := range []string{
		"/quicbaas.iam.v1.IAMService/GetInvite",
		"/quicbaas.iam.v1.IAMService/ActivateFIDO2Begin",
		"/quicbaas.iam.v1.IAMService/ActivateFIDO2Finish",
		"/quicbaas.iam.v1.IAMService/ActivatePIV",
	} {
		assert.Contains(t, public, method)
	}
}

// TestModule_IAMService_ContributesItsPermissions pins that the permissions
// of IAMService's six annotated RPCs reach the module's grant set.
func TestModule_IAMService_ContributesItsPermissions(t *testing.T) {
	set := map[string]struct{}{}
	contributeGRPCPermissions(set)
	for _, perm := range []string{"users:read", "users:enable", "users:delete", "roles:create", "tenants:create"} {
		_, ok := set[perm]
		assert.True(t, ok, "IAMService must contribute %s", perm)
	}
}

// countingFederationManager records how many providers reach the manager.
// Any other FederationManager verb panics through the nil embedded value.
type countingFederationManager struct {
	iam.FederationManager
	registered atomic.Int32
}

func (f *countingFederationManager) RegisterProvider(_ context.Context, _ *iam.ExternalProvider) error {
	f.registered.Add(1)
	return nil
}

// TestModule_FederationProviderSettings_RefusedWithoutAGrantChecker pins the
// unified registration of FederationService: its interceptor binds no grant
// checker, so provider settings that bind accounts (auto-provisioning,
// linking, default roles, email domains) are refused before the manager is
// called, while a provider without them still reaches it.
// recordingAuthorizer is the policy input of the caller-grant tests: it
// records every permission it is asked and allows only those in allow.
type recordingAuthorizer struct {
	mu    sync.Mutex
	allow map[string]bool
	asked []string
}

func (a *recordingAuthorizer) Authorize(_ context.Context, _ *qrdbsdk.Identity, resource, action string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	perm := resource + ":" + action
	a.asked = append(a.asked, perm)
	if a.allow[perm] {
		return nil
	}
	return errors.New("denied")
}

func (a *recordingAuthorizer) askedFor(perm string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.asked {
		if p == perm {
			return true
		}
	}
	return false
}

// federationSettingsClient serves FederationService over the module's
// listener with the given options and returns a client for it.
func federationSettingsClient(t *testing.T, mgr *countingFederationManager, opts ...Option) iampb.FederationServiceClient {
	t.Helper()
	composed := &mocks.MockQuicBaaS{}
	opts = append([]Option{WithHostGRPCServers(func() (HostGRPCServers, error) {
		return HostGRPCServers{Federation: apigrpc.NewFederationServer(mgr, testLogger(t))}, nil
	})}, opts...)
	m, err := NewModule(func() service.QuicBaaS { return composed }, testLogger(t), opts...)
	require.NoError(t, err)
	return iampb.NewFederationServiceClient(startBufconnModule(t, m, grpc.UnaryInterceptor(qrdbAuthenticated("t1"))))
}

func TestModule_FederationProviderSettings_ServedWithRolesAssign(t *testing.T) {
	mgr := &countingFederationManager{}
	authz := &recordingAuthorizer{allow: map[string]bool{"roles:assign": true}}
	client := federationSettingsClient(t, mgr, WithRequestFieldAuthorizer(func() qrdbsdk.Authorizer { return authz }))

	_, err := client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "corp", ClientId: "c1", AutoProvision: true,
	})
	require.NoError(t, err, "a caller holding roles:assign sets account-binding settings")
	assert.Equal(t, int32(1), mgr.registered.Load())
	assert.True(t, authz.askedFor("roles:assign"), "the grant must be decided by the node authorizer: asked %v", authz.asked)
}

func TestModule_FederationProviderSettings_RefusedWithoutRolesAssign(t *testing.T) {
	mgr := &countingFederationManager{}
	authz := &recordingAuthorizer{allow: map[string]bool{}}
	client := federationSettingsClient(t, mgr, WithRequestFieldAuthorizer(func() qrdbsdk.Authorizer { return authz }))

	_, err := client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "corp", ClientId: "c1", AutoProvision: true,
	})
	require.Equal(t, codes.PermissionDenied, status.Code(err), "auto-provisioning: got %v", err)
	assert.Contains(t, status.Convert(err).Message(), "roles:assign",
		"the refusal must be the settings grant, not the tenant check")
	assert.Equal(t, int32(0), mgr.registered.Load(), "a refused provider must not reach the manager")

	_, err = client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "corp", ClientId: "c1",
	})
	require.NoError(t, err, "a provider without account-binding settings reaches the manager")
	assert.Equal(t, int32(1), mgr.registered.Load())
}

func TestModule_FederationProviderSettings_NoAuthorizerFailsClosed(t *testing.T) {
	mgr := &countingFederationManager{}
	client := federationSettingsClient(t, mgr)

	_, err := client.CreateProvider(context.Background(), &iampb.CreateProviderRequest{
		TenantId: "t1", Name: "corp", ClientId: "c1", AutoProvision: true,
	})
	require.Equal(t, codes.Unavailable, status.Code(err), "no authorizer: got %v", err)
	assert.Equal(t, int32(0), mgr.registered.Load(), "an undecided provider must not reach the manager")
}
