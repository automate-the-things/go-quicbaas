//go:build !integration

package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	qrdbadapter "github.com/jeremyhahn/go-quicbaas/pkg/iam/qrdbadapter"
)

// nodeUserServicer resolves the embedded node's user service, so invited
// admins are qrdb users exactly as in production and the WebAuthn relying
// party (which reads qrdb's user store) sees them.
type nodeUserServicer struct {
	svc qrdbsdk.UserServicer
}

func (r nodeUserServicer) UserServicer(context.Context) (qrdbsdk.UserServicer, error) {
	return r.svc, nil
}

// nodeRoleClient resolves the embedded node's role client, so tenant roles
// live where the node's RBAC reads their grants, as in production.
type nodeRoleClient struct {
	rc qrdbtransport.RoleClient
}

func (r nodeRoleClient) RoleClient(context.Context) (qrdbtransport.RoleClient, error) {
	return r.rc, nil
}

// newNodeRoleClient wraps node's role client as platformRoleClientResolver
// wraps it in production: calls run as the service principal, and system
// role work runs on the node's in-process role service.
func newNodeRoleClient(node *qrdbnode.Node) nodeRoleClient {
	return nodeRoleClient{rc: &serviceRoleClient{
		inner:  node.Client().Roles(),
		bind:   nodeServiceContext(node),
		system: nodeSystemRoleService(node),
	}}
}

// teardownClusterFixture is a clustered pebble node with the raft timing and
// the no-sync writes the integration cluster runs (3 s election timeout),
// carrying the production
// tenant lifecycle: the IAM tenant manager drives the qrdb engine tenant
// create and delete, so a DeleteTenant reclaims the tenant's keyspace.
type teardownClusterFixture struct {
	srv   *Server
	c     *iamComponents
	users iam.UserStorage
	p     *tenantProvisioner
}

func newTeardownClusterFixture(t *testing.T) *teardownClusterFixture {
	t.Helper()
	srv := withTempServer(t)
	srv.config.Storage.Backend = config.StorageBackendPebble
	srv.config.Storage.DataDir = t.TempDir()
	srv.config.Raft.NodeID = 1
	srv.config.Raft.RaftAddress = config.DefaultRaftAddress
	srv.config.Raft.ElectionRTT = 15
	srv.config.Raft.HeartbeatRTT = 2
	srv.config.Raft.RTTMillisecond = 200
	// The integration cluster runs every node with no-sync writes; the
	// fixture matches it so the teardown runs under the same storage settings.
	t.Setenv("QRDB_NOSYNC_WRITES", "1")
	require.NoError(t, srv.initClusteredQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	node := srv.qrdbNode

	// Wait for the single-node leader before wiring anything over it.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for {
		if err := node.Client().KV().Put(ctx, "teardown-cluster-leader", []byte("1")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("clustered node elected no leader: %v", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}

	storage := iam.NewMemoryStorage()
	users := qrdbadapter.NewQRDBUserStorage(nodeUserServicer{svc: node.UserService()})
	roles := iam.NewQRDBRoleStorage(newNodeRoleClient(node))
	c, _ := buildTestIAMComponentsOver(t, storage, users, roles)
	auditLogger := iam.NewNodeAuditLogger(qrdbsdk.NewAuditRingBuffer(1000))
	c.auditLogger = auditLogger
	mgr, ok := c.tenantManager.(*iam.DefaultTenantManager)
	require.True(t, ok)
	mgr.SetQRDBTenantProvisioner(newQRDBTenantProvisionerAdapter(node.Services().Tenant))
	mgr.SetUserStorage(users)

	return &teardownClusterFixture{srv: srv, c: c, users: users, p: srv.newTenantProvisioner(c)}
}

// provision runs the tenant provisioning path and returns how long it took.
func (f *teardownClusterFixture) provision(ctx context.Context, t *testing.T, id string) (uint64, time.Duration) {
	t.Helper()
	req := inviteRequest()
	req.TenantID = id
	start := time.Now()
	resp, err := f.p.Provision(ctx, req)
	took := time.Since(start)
	require.NoError(t, err, "provision %s (took %s)", id, took)
	t.Logf("provision %s took %s", id, took)
	return resp.AdminUserID, took
}

// seedUsers gives a tenant a keyspace of user records (each with its
// username and email index entries) through the qrdb user store.
func (f *teardownClusterFixture) seedUsers(ctx context.Context, t *testing.T, id string, n int) {
	t.Helper()
	// Seeding is the tenant's own work: go-qrdb confines a caller with no
	// identity to the tenant bound to its context, the system one when none is.
	ctx = qrdbsdk.ContextWithTenant(ctx, id)
	for i := 0; i < n; i++ {
		u := &iam.User{
			TenantID: id,
			Username: fmt.Sprintf("seed-%04d", i),
			Email:    fmt.Sprintf("seed-%04d@%s.example", i, id),
		}
		require.NoError(t, f.users.CreateUser(ctx, u), "seed user %d in %s", i, id)
	}
}

// TestTenantTeardown_NextTenantProvisionsWithinBound drives the sequence the
// cli integration shard runs between tests: a tenant with data is deleted on
// a 10 s bound, and the next tenant is provisioned on a 30 s bound at once,
// after which its admin user and tenant record are read. Each step must
// succeed inside its own bound. The 10 s delete bound is asserted in a build
// without the race detector; under the race detector the delete must still
// succeed.
func TestTenantTeardown_NextTenantProvisionsWithinBound(t *testing.T) {
	cases := []struct {
		name  string
		users int
		round int
	}{
		{name: "small", users: 8, round: 3},
		{name: "seeded", users: 64, round: 3},
		{name: "large", users: 1000, round: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTeardownClusterFixture(t)
			for r := 0; r < tc.round; r++ {
				a := fmt.Sprintf("teardown-a-%s-%d", tc.name, r)
				b := fmt.Sprintf("teardown-b-%s-%d", tc.name, r)

				pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
				f.provision(pctx, t, a)
				pcancel()
				// Seeding builds the tenant's keyspace; it is set-up, not a
				// bounded step under test.
				sctx, scancel := context.WithTimeout(context.Background(), 10*time.Minute)
				f.seedUsers(sctx, t, a, tc.users)
				scancel()

				deleteBound := 10 * time.Second
				dlimit := deleteBound
				if raceEnabled {
					dlimit = 2 * time.Minute
				}
				dctx, dcancel := context.WithTimeout(context.Background(), dlimit)
				start := time.Now()
				err := f.c.tenantManager.DeleteTenant(dctx, a)
				dtook := time.Since(start)
				dcancel()
				t.Logf("delete %s took %s", a, dtook)
				require.NoError(t, err, "delete %s (took %s)", a, dtook)
				// The race detector slows the delete several times over, so the wall-clock
				// bound is asserted only without it; under it the delete must still succeed.
				if !raceEnabled {
					require.Less(t, dtook, deleteBound, "delete %s", a)
				}

				bctx, bcancel := context.WithTimeout(context.Background(), 30*time.Second)
				adminID, took := f.provision(bctx, t, b)
				require.Less(t, took, 30*time.Second, "provision %s", b)
				_, err = f.c.identityStore.GetUser(bctx, b, adminID)
				require.NoError(t, err, "read %s admin user", b)
				_, err = f.c.tenantManager.GetTenant(bctx, b)
				require.NoError(t, err, "read %s tenant", b)
				bcancel()
			}
		})
	}
}
