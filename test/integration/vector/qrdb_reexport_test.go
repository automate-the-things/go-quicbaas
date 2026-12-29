// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package vector

import (
	"context"
	"crypto/tls"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/netport"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// These tests drive go-qrdb's vector service through Search().QRDBVector(),
// the client that sdk/go re-exports, on all six transports.

const (
	reexportTimeout     = 5 * time.Minute
	reexportCallTimeout = 30 * time.Second
	reexportPoll        = 200 * time.Millisecond
)

// reexportCaller is one tenant's vector client on one transport.
type reexportCaller struct {
	ctx context.Context
	vc  quicbaas.QRDBVectorClient
	reexportErrors
}

// reexportErrors matches the typed errors a transport answers with: for a
// namespace that does not exist, for a vector that does not exist, and for a
// caller without the permission.
type reexportErrors struct {
	noNamespace, noVector, refused func(error) bool
}

var (
	// REST, QUIC and MCP calls ride this SDK's transport and carry its errors.
	sdkTransportErrors = reexportErrors{
		noNamespace: sdkerrors.IsNotFound, noVector: sdkerrors.IsNotFound, refused: sdkerrors.IsForbidden,
	}
	// gRPC and the Unix socket use go-qrdb's client and carry its errors.
	grpcErrors = reexportErrors{
		noNamespace: isError[*quicbaas.QRDBKeyNotFoundError], noVector: isError[*quicbaas.QRDBKeyNotFoundError],
		refused: func(err error) bool { return status.Code(err) == codes.PermissionDenied },
	}
	// The embedded client has no login, so nothing is refused for want of a
	// permission.
	embeddedErrors = reexportErrors{
		noNamespace: isError[*quicbaas.QRDBNamespaceNotFoundError], noVector: isError[*quicbaas.QRDBVectorNotFoundError],
	}
)

// isError reports whether err is, or wraps, an E.
func isError[E error](err error) bool {
	var target E
	return errors.As(err, &target)
}

// reexportTenant is a tenant of the cluster with the bearers of two of its
// users: the operator, whose role holds the vector permissions, and the
// admin, whose role holds none of them.
type reexportTenant struct {
	operator, admin string
}

// newReexportTenant provisions a tenant that is deleted when t ends.
func newReexportTenant(ctx context.Context, t *testing.T, name string) reexportTenant {
	t.Helper()
	baseURL := helpers.GetRESTEndpoints()[0]
	tenantID := name + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	tenant := helpers.ProvisionTestTenant(t, baseURL, tenantID)
	operator, err := helpers.EnrollTenantOperatorIn(ctx, baseURL, tenantID)
	require.NoError(t, err, "enrol the operator of %s", tenantID)
	bearer, err := helpers.NewTenantAdminSession(baseURL, operator).Bearer(ctx)
	require.NoError(t, err, "log in the operator of %s", tenantID)
	return reexportTenant{operator: bearer, admin: tenant.AdminBearer}
}

// networkCallers returns the vector client of bearer's holder on each network
// transport and the Unix socket. The clients present no certificate, so the
// server knows the caller by its bearer alone.
func networkCallers(ctx context.Context, t *testing.T, bearer string) map[string]reexportCaller {
	t.Helper()
	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err)
	unixCfg := tlsCfg.Clone()
	unixCfg.ServerName = "localhost"
	socket := helpers.GetUnixSocketPath()

	callers := map[string]reexportCaller{}
	for name, target := range map[string]struct {
		address string
		tls     *tls.Config
		opts    []quicbaas.Option
		errors  reexportErrors
	}{
		"REST": {helpers.GetRESTEndpoints()[0], tlsCfg, []quicbaas.Option{quicbaas.WithREST()}, sdkTransportErrors},
		"gRPC": {helpers.GetClusterEndpoints()[0], tlsCfg, nil, grpcErrors},
		"QUIC": {helpers.GetQUICEndpoints()[0], helpers.QUICTLSConfig(tlsCfg), []quicbaas.Option{quicbaas.WithQUIC()}, sdkTransportErrors},
		"MCP":  {helpers.GetMCPEndpoints()[0], tlsCfg, []quicbaas.Option{quicbaas.WithMCP()}, sdkTransportErrors},
		"Unix": {"unix://" + socket, unixCfg, []quicbaas.Option{quicbaas.WithUnix(socket)}, grpcErrors},
	} {
		client, err := quicbaas.NewClient(target.address, append(target.opts,
			quicbaas.WithTLSConfig(target.tls), quicbaas.WithAuthToken(bearer), quicbaas.WithTimeout(reexportCallTimeout))...)
		require.NoError(t, err, "%s client", name)
		t.Cleanup(func() { _ = client.Close() })
		vc, err := client.Search().QRDBVector()
		require.NoError(t, err, "%s vector client", name)
		callers[name] = reexportCaller{ctx: ctx, vc: vc, reexportErrors: target.errors}
	}
	return callers
}

// bootIsolatedEmbedded boots an embedded server of this test's own, configured
// as helpers.SetupEmbeddedServer configures one, and shuts it down when the
// test ends. Unlike that helper it registers nothing: the service the
// package's TestMain registered for helpers.GetEmbeddedService stays the one
// later tests reach, and a server stopped here is never handed to them.
func bootIsolatedEmbedded(t *testing.T) (service.QuicBaaS, *server.Server) {
	t.Helper()
	ports, err := netport.Reserve(1)
	require.NoError(t, err, "reserve a raft port")
	dir := t.TempDir()
	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = helpers.SPIFFETrustDomain
	cfg.Storage.DataDir = filepath.Join(dir, "data")
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Raft.RaftAddress = "127.0.0.1:" + strconv.Itoa(ports[0])
	cfg.Raft.ListenAddress = cfg.Raft.RaftAddress
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true
	cfg.KMS.Enabled = true
	cfg.Secrets.Enabled = true
	cfg.Secrets.Versioning = config.SecretsVersioningConfig{Enabled: true}
	cfg.Vector.Enabled = true
	cfg.Scheduler.Enabled = true
	cfg.Messaging.Enabled = true

	srv, err := server.NewServer(cfg)
	require.NoError(t, err, "create the embedded server")
	require.NoError(t, srv.Start(), "start the embedded server")
	t.Cleanup(func() { helpers.TeardownEmbeddedServer(srv) })
	require.Eventually(t, srv.IsStarted, 30*time.Second, 100*time.Millisecond, "the embedded server starts")
	// Let the single-node Raft leader election settle, as the shared
	// helper does.
	<-time.NewTimer(2 * time.Second).C
	svc := srv.Service()
	require.NotNil(t, svc, "the embedded server's service")
	return svc, srv
}

// embeddedCallers boots a node in this process and returns the embedded
// vector client once per tenant ID, each tenant created first. The embedded
// client runs inside the server's process and has no login: the tenant is the
// one its caller names. The node is the test's own (bootIsolatedEmbedded), so
// the package's shared embedded registration is left as it was.
func embeddedCallers(ctx context.Context, t *testing.T, tenantIDs ...string) []reexportCaller {
	t.Helper()
	t.Setenv("QUICBAAS_EMBEDDED_ENABLED", "true")
	svc, srv := bootIsolatedEmbedded(t)

	plane, ok := svc.(interface {
		GetTenantManager(ctx context.Context) (iam.TenantManager, error)
	})
	require.True(t, ok, "the embedded service exposes its tenant manager")
	sys := auth.NewSystemContext(ctx)
	tenants, err := plane.GetTenantManager(sys)
	require.NoError(t, err)

	client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(svc),
		quicbaas.WithEmbeddedQRDB(quicbaas.QRDBEmbeddedServicers{
			KV:     srv.GetQRDBKVServicer(),
			Admin:  srv.GetQRDBAdminServicer(),
			Vector: srv.QRDBVectorServicer(),
		}))
	require.NoError(t, err, "embedded client")
	t.Cleanup(func() { _ = client.Close() })
	vc, err := client.Search().QRDBVector()
	require.NoError(t, err, "embedded vector client")

	callers := make([]reexportCaller, 0, len(tenantIDs))
	for _, id := range tenantIDs {
		_, err := tenants.CreateTenant(sys, iam.CreateTenantOptions{ID: id, Name: id})
		require.NoError(t, err, "create tenant %s", id)
		callers = append(callers, reexportCaller{ctx: transport.ContextWithTenant(ctx, id), vc: vc, reexportErrors: embeddedErrors})
	}
	return callers
}

// create makes an HNSW namespace of dimension 3.
func (c reexportCaller) create(t *testing.T, ns string) {
	t.Helper()
	_, err := c.vc.CreateNamespace(c.ctx, &quicbaas.QRDBCreateNamespaceRequest{
		Namespace: ns, Dimension: 3,
		DistanceMetric: string(quicbaas.QRDBDistanceCosine), IndexType: string(quicbaas.QRDBIndexHNSW),
	})
	require.NoError(t, err, "create namespace %s", ns)
}

// upsert stores one vector with the metadata kind.
func (c reexportCaller) upsert(t *testing.T, ns string, id uint64, vec []float32, kind string) {
	t.Helper()
	_, err := c.vc.UpsertVector(c.ctx, &quicbaas.QRDBUpsertVectorRequest{
		Namespace: ns, ID: id, Vector: vec, Metadata: map[string]any{"kind": kind},
	})
	require.NoError(t, err, "upsert vector %d into %s", id, ns)
}

func resultIDs(results []*quicbaas.QRDBVectorSearchResult) []uint64 {
	ids := make([]uint64, 0, len(results))
	for _, r := range results {
		ids = append(ids, r.ID)
	}
	return ids
}

// TestQRDBVectorReexport_SixTransports creates a namespace, stores vectors,
// finds them with each of the four searches, rebuilds the index, and deletes a
// vector and the namespace, through Search().QRDBVector() on each transport.
func TestQRDBVectorReexport_SixTransports(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), reexportTimeout)
	defer cancel()
	callers := networkCallers(ctx, t, newReexportTenant(ctx, t, "vec-six").operator)
	callers["Embedded"] = embeddedCallers(ctx, t, "vec-six")[0]
	require.Len(t, callers, 6)

	for name, c := range callers {
		t.Run(name, func(t *testing.T) {
			ns := UniqueNamespace("reexport")
			c.create(t, ns)
			c.upsert(t, ns, 1, []float32{1, 0, 0}, "a")
			c.upsert(t, ns, 2, []float32{0, 1, 0}, "b")
			c.upsert(t, ns, 3, []float32{0, 0.9, 0.1}, "a")
			query := []float32{0, 1, 0}

			similar := func() []uint64 {
				found, err := c.vc.SearchSimilar(c.ctx, &quicbaas.QRDBSearchSimilarRequest{Namespace: ns, QueryVector: query, K: 2})
				require.NoError(t, err, "search similar")
				return resultIDs(found.Results)
			}
			require.Equal(t, []uint64{2, 3}, similar(), "nearest first")

			byID, err := c.vc.SearchByID(c.ctx, &quicbaas.QRDBSearchByIDRequest{Namespace: ns, ID: 2, K: 3})
			require.NoError(t, err, "search by ID")
			require.Contains(t, resultIDs(byID.Results), uint64(3), "the neighbour of vector 2")

			byMeta, err := c.vc.SearchByMetadata(c.ctx, &quicbaas.QRDBSearchByMetadataRequest{
				Namespace: ns, Filters: map[string]any{"kind": "a"}, Limit: 10,
			})
			require.NoError(t, err, "search by metadata")
			metaIDs := make([]uint64, 0, len(byMeta.Results))
			for _, v := range byMeta.Results {
				metaIDs = append(metaIDs, v.ID)
			}
			require.ElementsMatch(t, []uint64{1, 3}, metaIDs, "the vectors of kind a")

			hybrid, err := c.vc.HybridSearch(c.ctx, &quicbaas.QRDBHybridSearchRequest{
				Namespace: ns, QueryVector: query, K: 1, MetadataFilter: map[string]any{"kind": "a"},
			})
			require.NoError(t, err, "hybrid search")
			require.Equal(t, []uint64{3}, resultIDs(hybrid.Results), "the nearest vector of kind a")

			job, err := c.vc.RebuildIndex(c.ctx, &quicbaas.QRDBRebuildIndexRequest{Namespace: ns})
			require.NoError(t, err, "rebuild the index")
			require.NotEmpty(t, job.JobID)
			var last string
			require.Eventually(t, func() bool {
				p, err := c.vc.GetRebuildProgress(c.ctx, &quicbaas.QRDBGetRebuildProgressRequest{Namespace: ns, JobID: job.JobID})
				if err != nil {
					last = err.Error()
					return false
				}
				last = p.Status
				return p.Status == "completed"
			}, time.Minute, reexportPoll, "the rebuild completes")
			require.Equal(t, []uint64{2, 3}, similar(), "the same answer after the rebuild (last progress %q)", last)

			_, err = c.vc.DeleteVector(c.ctx, &quicbaas.QRDBDeleteVectorRequest{Namespace: ns, ID: 2})
			require.NoError(t, err, "delete vector 2")
			require.NotContains(t, similar(), uint64(2), "a deleted vector is not found")

			_, err = c.vc.DeleteNamespace(c.ctx, &quicbaas.QRDBDeleteNamespaceRequest{Namespace: ns})
			require.NoError(t, err, "delete the namespace")
			_, err = c.vc.GetNamespaceInfo(c.ctx, &quicbaas.QRDBGetNamespaceInfoRequest{Namespace: ns})
			requireAnswer(t, c.noNamespace, err, "info of the deleted namespace")
		})
	}
}

// TestQRDBVectorReexport_OtherTenantNotFound pins that a tenant with every
// vector permission does not find another tenant's namespace or vectors on
// any transport, and cannot delete them.
func TestQRDBVectorReexport_OtherTenantNotFound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), reexportTimeout)
	defer cancel()
	owners := networkCallers(ctx, t, newReexportTenant(ctx, t, "vec-owner").operator)
	others := networkCallers(ctx, t, newReexportTenant(ctx, t, "vec-other").operator)
	embedded := embeddedCallers(ctx, t, "vec-owner", "vec-other")
	owners["Embedded"], others["Embedded"] = embedded[0], embedded[1]

	for name, owner := range owners {
		t.Run(name, func(t *testing.T) {
			other := others[name]
			ns := UniqueNamespace("tenant")
			owner.create(t, ns)
			owner.upsert(t, ns, 1, []float32{1, 0, 0}, "a")

			_, err := other.vc.GetNamespaceInfo(other.ctx, &quicbaas.QRDBGetNamespaceInfoRequest{Namespace: ns})
			requireAnswer(t, other.noNamespace, err, "namespace info")
			_, err = other.vc.GetVector(other.ctx, &quicbaas.QRDBGetVectorRequest{Namespace: ns, ID: 1})
			requireAnswer(t, other.noVector, err, "get vector")
			list, err := other.vc.ListNamespaces(other.ctx, &quicbaas.QRDBListNamespacesRequest{})
			require.NoError(t, err)
			for _, info := range list.Namespaces {
				require.NotEqual(t, ns, info.Namespace, "the other tenant lists the namespace")
			}
			_, err = other.vc.DeleteNamespace(other.ctx, &quicbaas.QRDBDeleteNamespaceRequest{Namespace: ns})
			requireAnswer(t, other.noNamespace, err, "delete namespace")

			got, err := owner.vc.GetVector(owner.ctx, &quicbaas.QRDBGetVectorRequest{Namespace: ns, ID: 1, IncludeVector: true})
			require.NoError(t, err, "the owner still reads its vector")
			require.Equal(t, []float32{1, 0, 0}, got.Vector)
		})
	}
}

// TestQRDBVectorReexport_WithoutPermissionRefused pins that a user of the
// owning tenant whose role holds no vector permission is refused, on every
// transport that authenticates its caller. The embedded client has no login
// to refuse.
func TestQRDBVectorReexport_WithoutPermissionRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), reexportTimeout)
	defer cancel()
	tenant := newReexportTenant(ctx, t, "vec-perm")
	operators, admins := networkCallers(ctx, t, tenant.operator), networkCallers(ctx, t, tenant.admin)

	for name, operator := range operators {
		t.Run(name, func(t *testing.T) {
			ns := UniqueNamespace("perm")
			operator.create(t, ns)
			operator.upsert(t, ns, 1, []float32{1, 0, 0}, "a")

			c := admins[name]
			_, err := c.vc.CreateNamespace(c.ctx, &quicbaas.QRDBCreateNamespaceRequest{
				Namespace: ns + "-2", Dimension: 3,
				DistanceMetric: string(quicbaas.QRDBDistanceCosine), IndexType: string(quicbaas.QRDBIndexHNSW),
			})
			requireAnswer(t, c.refused, err, "create namespace")
			_, err = c.vc.UpsertVector(c.ctx, &quicbaas.QRDBUpsertVectorRequest{Namespace: ns, ID: 1, Vector: []float32{0, 0, 1}})
			requireAnswer(t, c.refused, err, "upsert")
			_, err = c.vc.GetVector(c.ctx, &quicbaas.QRDBGetVectorRequest{Namespace: ns, ID: 1})
			requireAnswer(t, c.refused, err, "get vector")
			_, err = c.vc.SearchSimilar(c.ctx, &quicbaas.QRDBSearchSimilarRequest{Namespace: ns, QueryVector: []float32{1, 0, 0}, K: 1})
			requireAnswer(t, c.refused, err, "search similar")
			_, err = c.vc.RebuildIndex(c.ctx, &quicbaas.QRDBRebuildIndexRequest{Namespace: ns})
			requireAnswer(t, c.refused, err, "rebuild index")
			_, err = c.vc.DeleteNamespace(c.ctx, &quicbaas.QRDBDeleteNamespaceRequest{Namespace: ns})
			requireAnswer(t, c.refused, err, "delete namespace")

			got, err := operator.vc.GetVector(operator.ctx, &quicbaas.QRDBGetVectorRequest{Namespace: ns, ID: 1, IncludeVector: true})
			require.NoError(t, err)
			require.Equal(t, []float32{1, 0, 0}, got.Vector, "a refused call changed the vector")
		})
	}
}

// requireAnswer requires call to fail with the typed error that want matches.
func requireAnswer(t *testing.T, want func(error) bool, err error, call string) {
	t.Helper()
	require.Error(t, err, call)
	require.True(t, want(err), "%s: got %T: %v", call, err, err)
}
