//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbv1 "github.com/jeremyhahn/go-qrdb/sdk/go/proto/qrdb/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/agents"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/attestation"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/dynamicsecrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/embedding"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/messaging"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/parameterstore"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/prompt"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/registry"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/scheduler"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	sdkmcp "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/mcp"
)

// derivedSurfaceCase is one method of a service the SDK's MCP transport
// serves on the node's derived tools: the gRPC method the REST route and the
// MCP tool are derived from, the request the REST route is sent, and the SDK
// verb that calls the derived tool through the MCP transport.
type derivedSurfaceCase struct {
	fullMethod string
	// tenantOnly marks a permission go-qrdb denies to the system tenant:
	// both callers are then users of an ordinary tenant.
	tenantOnly bool
	// holderStatus, when set, is the REST status the holder is answered after
	// authorization admits it (a service this node does not run answers 503,
	// an unknown resource 404), and holderErr the matching SDK error over MCP.
	holderStatus int
	holderErr    func(error) bool
	request      proto.Message
	sdkVerb      func(ctx context.Context, tr transport.Transport) error
}

// derivedSurfaceCases holds at least one method of every service the SDK's
// MCP transport serves on derived tools.
// derivedSurfaceCertPEM is a self-signed certificate the attestation case
// asks the node to verify as a chain. The node answers a well-formed chain
// whether or not it is anchored.
var derivedSurfaceCertPEM = selfSignedCertPEM()

// selfSignedCertPEM returns a fresh self-signed certificate in PEM.
func selfSignedCertPEM() []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "derived-surface"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

var derivedSurfaceCases = []derivedSurfaceCase{
	{
		fullMethod: pb.AccountService_ListAccounts_FullMethodName,
		request:    &pb.ListAccountsRequest{TenantId: qrdbsdk.SystemTenantID},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := account.NewClient(tr).List(ctx, &account.ListAccountsRequest{TenantID: qrdbsdk.SystemTenantID})
			return err
		},
	},
	{
		fullMethod: pb.PromptService_ListPrompts_FullMethodName,
		request:    &pb.ListPromptsRequest{TenantId: qrdbsdk.SystemTenantID, Scope: "tenant", Set: "workflow"},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := prompt.NewClient(tr).List(ctx, &prompt.ListRequest{TenantID: qrdbsdk.SystemTenantID, Scope: "tenant", Set: "workflow"})
			return err
		},
	},
	{
		fullMethod: pb.AgentCatalogService_ListAgents_FullMethodName,
		request:    &pb.ListCatalogAgentsRequest{TenantId: qrdbsdk.SystemTenantID},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := agents.NewClient(tr).ListAgents(ctx, qrdbsdk.SystemTenantID)
			return err
		},
	},
	{
		fullMethod: pb.AttestationService_VerifyChain_FullMethodName,
		request:    &pb.VerifyAttestationChainRequest{Format: "x509", ChainPem: [][]byte{derivedSurfaceCertPEM}},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, attestation.ServiceName, "VerifyChain",
				&attestation.VerifyChainRequest{Format: "x509", ChainPEM: [][]byte{derivedSurfaceCertPEM}})
			return err
		},
	},
	{
		fullMethod: pb.DynamicSecretsService_ListRoles_FullMethodName,
		tenantOnly: true,
		request:    &pb.DynSecretsListRolesRequest{},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, "quicbaas.DynamicSecrets", "ListRoles", &dynamicsecrets.ListRolesRequest{})
			return err
		},
	},
	{
		fullMethod: pb.EmbeddingService_EmbeddingListProviders_FullMethodName,
		request:    &pb.EmbeddingListProvidersRequest{},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, "quicbaas.Embedding", "ListProviders", &embedding.ListProvidersRequest{})
			return err
		},
	},
	{
		fullMethod: pb.MessagingService_ListChannels_FullMethodName,
		tenantOnly: true,
		request:    &pb.MessagingListChannelsRequest{},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, "quicbaas.Messaging", "ListChannels", &messaging.ListChannelsRequest{})
			return err
		},
	},
	{
		fullMethod:   pb.ObjectStorageAdmin_GetStorageStats_FullMethodName,
		tenantOnly:   true,
		holderStatus: http.StatusServiceUnavailable,
		holderErr:    sdkerrors.IsUnavailable,
		request:      &pb.GetStorageStatsRequest{},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, "quicbaas.ObjectStorageAdmin", "GetStorageStats", &objectstorageadmin.GetStorageStatsRequest{})
			return err
		},
	},
	{
		// The registry reads the node's capabilities under the caller, which a
		// holder of service_registry:read alone may not, so the admitted call
		// answers unavailable (recorded in the plan).
		fullMethod:   pb.RegistryService_Resolve_FullMethodName,
		request:      &pb.ResolveServiceRequest{Service: "derived-surface"},
		holderStatus: http.StatusServiceUnavailable,
		holderErr:    sdkerrors.IsUnavailable,
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, registry.ServiceName, "Resolve", &registry.ResolveRequest{Service: "derived-surface"})
			return err
		},
	},
	{
		// The test node runs no service plane (no launcher, grants or
		// manifest keyring): the admitted call fails its precondition.
		fullMethod:   pb.ServicesService_Start_FullMethodName,
		request:      &pb.ServiceNameRequest{Name: "derived-surface"},
		holderStatus: http.StatusConflict,
		holderErr: func(err error) bool {
			return sdkerrors.Code(err) == sdkerrors.CodePreconditionFailed
		},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, services.ServiceName, "Start", &services.NameRequest{Name: "derived-surface"})
			return err
		},
	},
	{
		fullMethod: pb.ProjectService_ListProjects_FullMethodName,
		tenantOnly: true,
		request:    &pb.ListProjectsRequest{TenantId: "derived-surface"},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := project.NewClient(tr).List(ctx, &project.ListProjectsRequest{TenantID: "derived-surface"})
			return err
		},
	},
	{
		fullMethod: pb.RAGService_BuildContext_FullMethodName,
		request:    &pb.RAGBuildContextRequest{Results: []*pb.RAGResultInput{{Content: "derived surface", Score: 0.9}}},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := rag.NewClient(tr).BuildContext(ctx, &rag.BuildContextRequest{Results: []rag.ResultInput{{Content: "derived surface", Score: 0.9}}})
			return err
		},
	},
	{
		fullMethod: pb.SchedulerService_GetSchedulerStatus_FullMethodName,
		tenantOnly: true,
		request:    &pb.GetSchedulerStatusRequest{},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := scheduler.NewClient(tr).GetStatus(ctx)
			return err
		},
	},
	{
		// The test node runs no SDLC module: the admitted call answers
		// unavailable.
		fullMethod:   pb.SDLCService_ListForges_FullMethodName,
		request:      &pb.ListForgesRequest{},
		holderStatus: http.StatusServiceUnavailable,
		holderErr:    sdkerrors.IsUnavailable,
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := tr.Request(ctx, "quicbaas.SDLC", "ListForges", &sdlc.ListForgesRequest{})
			return err
		},
	},
	{
		// The test node configures no SSH service: the admitted call
		// answers unavailable.
		fullMethod:   pb.SSHService_ListSSHKeys_FullMethodName,
		request:      &pb.SSHListKeysRequest{},
		holderStatus: http.StatusServiceUnavailable,
		holderErr:    sdkerrors.IsUnavailable,
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := sshclient.NewClient(tr).Keys().List(ctx, sshclient.ListKeysRequest{})
			return err
		},
	},
	{
		fullMethod: pb.ParameterStore_ListParameters_FullMethodName,
		tenantOnly: true,
		request:    &pb.ListParametersRequest{Prefix: "/derived"},
		sdkVerb: func(ctx context.Context, tr transport.Transport) error {
			_, err := parameterstore.NewClient(tr).ListParameters(ctx, &parameterstore.ListParametersRequest{Prefix: "/derived"})
			return err
		},
	},
}

// declaredPermission returns the (qrdb.v1.permission) option of a full
// gRPC method name.
func declaredPermission(t *testing.T, fullMethod string) string {
	t.Helper()
	service, method, ok := strings.Cut(strings.TrimPrefix(fullMethod, "/"), "/")
	require.True(t, ok, "%s is not a full method name", fullMethod)
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	require.NoError(t, err)
	md := d.(protoreflect.ServiceDescriptor).Methods().ByName(protoreflect.Name(method))
	require.NotNil(t, md, "%s has no method %s", service, method)
	perm, ok := proto.GetExtension(md.Options(), qrdbv1.E_Permission).(string)
	require.True(t, ok && perm != "", "%s carries no qrdb.v1.permission option", fullMethod)
	return perm
}

// withNodeRESTAndMCP serves REST and MCP on the node, on free loopback ports.
func withNodeRESTAndMCP(restPort, mcpPort int) func(*Server) {
	return func(s *Server) {
		s.config.Server.REST.Enabled = true
		s.config.Server.REST.Port = restPort
		s.config.Server.MCP.Enabled = true
		s.config.Server.MCP.Port = mcpPort
	}
}

// TestNodeDerivedSurface_AllowsTheGrantAndRefusesOthers_TT boots a
// network-serving node with RequireAuthz on and calls, for a method of every
// service the SDK's MCP transport serves on derived tools, the REST route
// and the MCP tool go-qrdb derives from it, as two callers: one whose only
// role grants the method's declared permission, and one with no role. The
// first is admitted on both (the handler answers), the second is refused on
// both.
func TestNodeDerivedSurface_AllowsTheGrantAndRefusesOthers_TT(t *testing.T) {
	restPort, mcpPort := getFreePort(t), getFreePort(t)
	srv := startTTNetworkNodeUnix(t, shortTTUnixSocketPath(t), withRequireAuthz, withNodeRESTAndMCP(restPort, mcpPort))

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	getter, ok := srv.quicBaaSService.(grpcOIDCProviderGetter)
	require.True(t, ok, "the service facade exposes the OIDC provider")
	provider, err := getter.GetOIDCProvider(ctx)
	require.NoError(t, err)
	stores, ok := srv.quicBaaSService.(interface {
		GetIdentityStore(ctx context.Context) (*iam.IdentityStore, error)
	})
	require.True(t, ok, "the service facade exposes the identity store")
	identities, err := stores.GetIdentityStore(ctx)
	require.NoError(t, err)

	// bearer creates an active user of tenantID holding only perms, through
	// a role of its own, and mints its session bearer.
	bearer := func(tenantID, name string, perms ...string) string {
		t.Helper()
		writer := roleWriterContext(ctx, tenantID)
		user, err := identities.CreateUser(writer, tenantID, iam.CreateUserOptions{
			Email:     name + "@example.com",
			Username:  name,
			Lifecycle: iam.LifecycleActive,
		})
		require.NoError(t, err, "create user %s", name)
		if len(perms) > 0 {
			role, err := identities.CreateRole(roleWriterContext(ctx, tenantID, perms...), tenantID, iam.CreateRoleOptions{
				Name:        "role-" + name,
				Description: "grants only " + strings.Join(perms, ", "),
				Permissions: perms,
			})
			require.NoError(t, err, "create role for %s", name)
			require.NoError(t, identities.AssignRole(writer, tenantID, user.ID, role.ID), "assign role to %s", name)
		}
		// The session names its user by id: a username subject resolves to
		// no principal (ruling 254 option 1).
		token, _, err := provider.IssueSessionToken(writer, iam.SessionIdentity{
			Subject:    user.Username,
			UserID:     user.ID,
			TenantID:   tenantID,
			AuthMethod: "mtls",
		})
		require.NoError(t, err, "issue a bearer for %s", name)
		return token
	}

	// An ordinary tenant for the cases whose permission is tenant-only.
	const ordinaryTenant = "derived-surface"
	provisionCertModeTenant(t, srv.iamComponents, ordinaryTenant)

	bundle, err := srv.xkmsCA.CABundle()
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(bundle), "srv's CA bundle holds a certificate")
	clientTLS := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: "localhost"}
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}, Timeout: 30 * time.Second}
	restBase := "https://localhost:" + strconv.Itoa(restPort)

	// restCall posts the request's protojson form to the route derived from
	// fullMethod and returns the HTTP status and the body.
	restCall := func(token, fullMethod string, request proto.Message) (int, string) {
		t.Helper()
		body, err := protojson.Marshal(request)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, restBase+fullMethod, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := httpClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(answer)
	}

	// mcpTransport is the SDK's MCP transport to the node as token's holder.
	mcpTransport := func(token string) transport.Transport {
		t.Helper()
		tr, err := sdkmcp.New(&transport.Config{
			Address:   "localhost:" + strconv.Itoa(mcpPort),
			TLSConfig: clientTLS,
			Timeout:   30 * time.Second,
		}, sdkmcp.WithAuthToken(token))
		require.NoError(t, err)
		t.Cleanup(func() { _ = tr.Close() })
		return tr
	}

	for i, c := range derivedSurfaceCases {
		tenantID := qrdbsdk.SystemTenantID
		if c.tenantOnly {
			tenantID = ordinaryTenant
		}
		perm := declaredPermission(t, c.fullMethod)
		outsider := bearer(tenantID, "derived-norole-"+strconv.Itoa(i))
		outsiderMCP := mcpTransport(outsider)
		holder := bearer(tenantID, "derived-holder-"+strconv.Itoa(i), perm)
		holderMCP := mcpTransport(holder)

		got, answer := restCall(outsider, c.fullMethod, c.request)
		require.Equal(t, http.StatusForbidden, got, "REST %s for a caller without %s: %s", c.fullMethod, perm, answer)
		got, answer = restCall(holder, c.fullMethod, c.request)
		if c.holderStatus != 0 {
			require.Equal(t, c.holderStatus, got, "REST %s for a caller holding %s: %s", c.fullMethod, perm, answer)
		} else {
			require.Equal(t, http.StatusOK, got, "REST %s for a caller holding %s: %s", c.fullMethod, perm, answer)
		}

		err := c.sdkVerb(ctx, outsiderMCP)
		require.True(t, sdkerrors.IsForbidden(err), "MCP %s for a caller without %s: %v", c.fullMethod, perm, err)
		if c.holderErr != nil {
			err = c.sdkVerb(ctx, holderMCP)
			require.True(t, c.holderErr(err), "MCP %s for a caller holding %s: %v", c.fullMethod, perm, err)
			continue
		}
		require.NoError(t, c.sdkVerb(ctx, holderMCP), "MCP %s for a caller holding %s", c.fullMethod, perm)
	}
}
