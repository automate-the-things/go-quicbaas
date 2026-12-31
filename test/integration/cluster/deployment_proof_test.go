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

//go:build integration && deployment_proof

package cluster

// The deployment row's 3-node proof: every node runs one go-quicbaas build,
// the nodes form one Raft cluster and serve data, and the cluster survives
// the loss of its leader.
//
// These tests carry the deployment_proof build tag so that no runner
// compiling only the integration tag (make integration-test, the cluster
// suite) picks them up: they need the ordered run and the leader stop that
// only the Makefile target provides.
//
// They run only from `make integration-test-cluster-failover`: it builds the
// node image once with VERSION and the commit compiled in and starts three
// nodes on that one tag. TestDeploymentProof_OneBuildFormsAndServes checks
// the build, the formation and a replicated write, and records the
// platform-shard leader in the file named by QUICBAAS_DEPLOYMENT_PROOF_STATE;
// the Makefile stops that leader's container, and
// TestDeploymentProof_AfterLeaderStop checks the two survivors.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	deploymentProofStateEnv   = "QUICBAAS_DEPLOYMENT_PROOF_STATE"
	deploymentProofVersionEnv = "QUICBAAS_EXPECTED_VERSION"
	// deploymentProofCommitEnv names this checkout's GIT_COMMIT, which every
	// node must report.
	deploymentProofCommitEnv = "QUICBAAS_EXPECTED_COMMIT"

	deploymentProofKeyLeaderNodeID = "DEPLOYMENT_PROOF_LEADER_NODE_ID"
	deploymentProofKeyLeaderURL    = "DEPLOYMENT_PROOF_LEADER_URL"
	deploymentProofKeyKey          = "DEPLOYMENT_PROOF_KEY"
	deploymentProofKeyTenantID     = "DEPLOYMENT_PROOF_TENANT_ID"
	deploymentProofKeyOperatorCert = "DEPLOYMENT_PROOF_OPERATOR_CERT"
	deploymentProofKeyOperatorKey  = "DEPLOYMENT_PROOF_OPERATOR_KEY"
	deploymentProofKeyAdminCert    = "DEPLOYMENT_PROOF_ADMIN_CERT"
	deploymentProofKeyAdminKey     = "DEPLOYMENT_PROOF_ADMIN_KEY"

	deploymentProofRequestTimeout = 30 * time.Second

	// deploymentProofLoginTimeout bounds how long the survivors may take to
	// accept the tenant operator's login after the leader stopped: an election
	// and the user lookup that needs the new leader.
	deploymentProofLoginTimeout = 90 * time.Second
)

// dpState is what the formation run hands to the leader-stop run. It is
// written as KEY=value lines so the Makefile can source it. Besides the
// leader and the smoke key, it names the tenant the formation run kept and
// the files holding its tenant operator's and tenant admin's PIV
// certificates and keys, so the leader-stop run reads the key in the tenant
// it was written to and reads membership as the admin without provisioning
// a tenant while the old leader is down.
type dpState struct {
	leaderNodeID     uint64
	leaderURL        string
	key              string
	tenantID         string
	operatorCertPath string
	operatorKeyPath  string
	adminCertPath    string
	adminKeyPath     string
}

// dpShard is the platform shard's members and leader (0 for none) as one
// node reports them through go-qrdb's membership service.
type dpShard struct {
	members []uint64
	leader  uint64
}

// dpVersionView is the part of GET /api/v1/version these tests read, with the
// JSON names of rest.VersionResponse (pkg/api/rest builds only with the rest
// tag, which this proof does not carry).
type dpVersionView struct {
	Version   string `json:"version"`
	GitCommit string `json:"git_commit"`
}

// TestDeploymentProof_OneBuildFormsAndServes proves that the three nodes run
// one build, form one cluster with an agreed leader, and replicate a write.
func TestDeploymentProof_OneBuildFormsAndServes(t *testing.T) {
	urls := dpNodeURLs(t)
	for _, url := range urls {
		require.True(t, waitReady(t, url, 120*time.Second), "node %s must become ready", url)
	}

	// One build: every node reports the release version and one commit.
	want := os.Getenv(deploymentProofVersionEnv)
	require.NotEmpty(t, want, "%s must be set; run 'make integration-test-cluster-failover'", deploymentProofVersionEnv)
	// The nodes must run this checkout's commit, not another checkout's image.
	wantCommit := os.Getenv(deploymentProofCommitEnv)
	require.NotEmpty(t, wantCommit, "%s must be set; run 'make integration-test-cluster-failover'", deploymentProofCommitEnv)
	var commit string
	for _, url := range urls {
		v, err := dpVersion(t.Context(), url)
		require.NoError(t, err, "version of %s", url)
		assert.Equal(t, want, v.Version, "node %s runs another version", url)
		require.NotEmpty(t, v.GitCommit, "node %s reports no commit", url)
		require.NotEqual(t, "unknown", v.GitCommit, "node %s was built without its commit", url)
		if commit == "" {
			commit = v.GitCommit
		}
		assert.Equal(t, commit, v.GitCommit, "node %s runs another commit", url)
		assert.Equal(t, wantCommit, v.GitCommit, "node %s runs another checkout's commit", url)
	}
	t.Logf("all three nodes run version %s, commit %s", want, commit)

	// Formation: three distinct members and one agreed leader among them.
	// Every node lists members 1, 2 and 3 (the compose QUICBAAS_RAFT_NODE_ID
	// values).
	ids := []uint64{1, 2, 3}
	members := dpTenantAdminClients(t, urls)
	for _, url := range urls {
		shard, err := dpPlatformShard(t.Context(), members[url])
		require.NoError(t, err, "platform shard membership of %s", url)
		require.ElementsMatch(t, ids, shard.members, "node %s does not list the three members", url)
	}
	formed, _ := dpWaitForLeader(t, urls, 0)
	require.Contains(t, ids, formed, "the leader must be one of the three nodes")

	// Smoke: a write on node1 is read back from the other two.
	key := fmt.Sprintf("deployment-proof-%d", time.Now().UnixNano())
	value := dpSmokeValue(commit)
	kvPut(t, urls[0], key, value)
	for _, url := range urls[1:] {
		waitForKey(t, url, key)
		assert.Equal(t, value, kvGet(t, url, key), "node %s serves another value for %s", url, key)
	}

	statePath := os.Getenv(deploymentProofStateEnv)
	if statePath == "" {
		return
	}
	// Read the leader last, so the node the Makefile stops is the leader when
	// the test ends.
	leaderID, leaderURL := dpWaitForLeader(t, urls, 0)
	// The leader-stop run is another process: hand it this process's tenant
	// operator, so it reads the key in the tenant it was written to.
	tenantID, certPEM, keyPEM, err := helpers.ExportTenantOperator(helpers.GetRESTEndpoints()[0])
	require.NoError(t, err, "export the tenant operator")
	certPath := filepath.Join(filepath.Dir(statePath), "deployment-proof-operator.crt")
	keyPath := filepath.Join(filepath.Dir(statePath), "deployment-proof-operator.key")
	require.NoError(t, os.WriteFile(certPath, certPEM, 0o600), "write %s", certPath)
	require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600), "write %s", keyPath)
	// Hand over the tenant admin too, who reads the membership: otherwise the
	// leader-stop run would provision a tenant while the old leader is down.
	_, adminCertPEM, adminKeyPEM, err := helpers.ExportTenantAdmin(helpers.GetRESTEndpoints()[0])
	require.NoError(t, err, "export the tenant admin")
	adminCertPath := filepath.Join(filepath.Dir(statePath), "deployment-proof-admin.crt")
	adminKeyPath := filepath.Join(filepath.Dir(statePath), "deployment-proof-admin.key")
	require.NoError(t, os.WriteFile(adminCertPath, adminCertPEM, 0o600), "write %s", adminCertPath)
	require.NoError(t, os.WriteFile(adminKeyPath, adminKeyPEM, 0o600), "write %s", adminKeyPath)
	dpWriteState(t, statePath, dpState{
		leaderNodeID:     leaderID,
		leaderURL:        leaderURL,
		key:              key,
		tenantID:         tenantID,
		operatorCertPath: certPath,
		operatorKeyPath:  keyPath,
		adminCertPath:    adminCertPath,
		adminKeyPath:     adminKeyPath,
	})
	// The next phase reads this process's tenant, so TestMain keeps it.
	keepDataPlaneTenants = true
	t.Logf("recorded platform-shard leader node %d (%s) and key %s in %s", leaderID, leaderURL, key, statePath)
}

// TestDeploymentProof_AfterLeaderStop runs after the Makefile stopped the
// leader the formation test recorded. The two survivors must elect a new
// leader, keep the data written before the stop, accept new writes, and
// still run the one build.
func TestDeploymentProof_AfterLeaderStop(t *testing.T) {
	state := dpReadState(t)

	var survivors []string
	for _, url := range dpNodeURLs(t) {
		if url != state.leaderURL {
			survivors = append(survivors, url)
		}
	}
	require.Len(t, survivors, 2, "the stopped leader %s must be one of the three nodes", state.leaderURL)

	// The formation process kept its tenant and handed over its tenant
	// operator, which logs in at a survivor because the stopped leader may be
	// node 1. The target's cleanup removes the cluster's data dirs.
	certPEM, err := os.ReadFile(state.operatorCertPath)
	require.NoError(t, err, "read %s", state.operatorCertPath)
	keyPEM, err := os.ReadFile(state.operatorKeyPath)
	require.NoError(t, err, "read %s", state.operatorKeyPath)
	helpers.AdoptTenantOperator(survivors[0], state.tenantID, certPEM, keyPEM)
	dpWaitForLogin(t, survivors[0])
	adminCertPEM, err := os.ReadFile(state.adminCertPath)
	require.NoError(t, err, "read %s", state.adminCertPath)
	adminKeyPEM, err := os.ReadFile(state.adminKeyPath)
	require.NoError(t, err, "read %s", state.adminKeyPath)
	helpers.AdoptTenantAdmin(survivors[0], state.tenantID, adminCertPEM, adminKeyPEM)

	newLeader, newLeaderURL := dpWaitForLeader(t, survivors, state.leaderNodeID)
	t.Logf("node %d (%s) leads the platform shard after node %d was stopped",
		newLeader, newLeaderURL, state.leaderNodeID)

	// The write made before the stop survives on both survivors.
	// The expected bytes are the ones the formation phase wrote, so two
	// survivors agreeing on a wrong value still fail.
	commit := os.Getenv(deploymentProofCommitEnv)
	require.NotEmpty(t, commit, "%s must be set; run 'make integration-test-cluster-failover'", deploymentProofCommitEnv)
	want := dpSmokeValue(commit)
	for _, url := range survivors {
		waitForKey(t, url, state.key)
		assert.Equal(t, want, kvGet(t, url, state.key), "survivor %s serves another value for %s", url, state.key)
	}

	// The survivors accept and replicate a new write.
	key := fmt.Sprintf("deployment-proof-after-stop-%d", time.Now().UnixNano())
	value := []byte("after leader stop")
	kvPut(t, survivors[0], key, value)
	waitForKey(t, survivors[1], key)
	assert.Equal(t, value, kvGet(t, survivors[1], key), "node %s serves another value for %s", survivors[1], key)

	version := os.Getenv(deploymentProofVersionEnv)
	require.NotEmpty(t, version, "%s must be set; run 'make integration-test-cluster-failover'", deploymentProofVersionEnv)
	for _, url := range survivors {
		v, err := dpVersion(t.Context(), url)
		require.NoError(t, err, "version of %s", url)
		assert.Equal(t, version, v.Version, "survivor %s runs another version", url)
	}
}

// dpNodeURLs returns the three node URLs. A missing URL fails the test: the
// proof is meaningless without the cluster.
func dpNodeURLs(t *testing.T) []string {
	t.Helper()
	var urls []string
	for _, env := range []string{"QUICBAAS_NODE1_URL", "QUICBAAS_NODE2_URL", "QUICBAAS_NODE3_URL"} {
		url := os.Getenv(env)
		require.NotEmpty(t, url, "%s must be set; run 'make integration-test-cluster-failover'", env)
		urls = append(urls, url)
	}
	return urls
}

// dpSmokeValue is the value the formation phase writes and the leader-stop
// phase expects back: the formation phase asserts that commit equals
// QUICBAAS_EXPECTED_COMMIT, so both phases derive it from that variable.
func dpSmokeValue(commit string) []byte {
	return []byte("one build, " + commit)
}

// dpGetJSON decodes one GET response from a node into out.
func dpGetJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// dpPlatformShard reads the platform shard's members and leader through
// go-qrdb's membership service, on the node the client is connected to.
func dpPlatformShard(ctx context.Context, client quicbaas.Client) (*dpShard, error) {
	view, err := helpers.ShardView(ctx, client, shards.PlatformShardID)
	if err != nil {
		return nil, err
	}
	shard := &dpShard{members: make([]uint64, 0, len(view.Members))}
	for _, member := range view.Members {
		id, err := strconv.ParseUint(member.ID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("member ID %q: %w", member.ID, err)
		}
		shard.members = append(shard.members, id)
	}
	if view.LeaderID != "" {
		if shard.leader, err = strconv.ParseUint(view.LeaderID, 10, 64); err != nil {
			return nil, fmt.Errorf("leader ID %q: %w", view.LeaderID, err)
		}
	}
	return shard, nil
}

// dpTenantAdminClients opens one SDK client per node URL as the tenant
// admin, whose Admin role holds admin:peers, the permission membership
// reads need. Node N's URL is QUICBAAS_NODE<N>_URL and its SDK
// endpoint is the Nth of helpers.GetClusterEndpoints. Each client logs in at
// its own node, so a stopped node 1 does not stop the others' logins.
func dpTenantAdminClients(t *testing.T, urls []string) map[string]quicbaas.Client {
	t.Helper()
	endpoints := helpers.GetClusterEndpoints()
	clients := make(map[string]quicbaas.Client, len(urls))
	for i, url := range dpNodeURLs(t) {
		for _, want := range urls {
			if want == url {
				require.Less(t, i, len(endpoints), "no SDK endpoint for node %s", url)
				clients[url] = helpers.MembershipClientAt(t, endpoints[i], url)
			}
		}
	}
	return clients
}

// dpVersion reads GET /api/v1/version from one node.
func dpVersion(ctx context.Context, url string) (*dpVersionView, error) {
	var v dpVersionView
	if err := dpGetJSON(ctx, newInsecureHTTPClient(deploymentProofRequestTimeout), url+"/api/v1/version", &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// dpWaitForLogin repeats the adopted tenant operator's login at url until the
// node accepts it. A node without a leader cannot look the user up and refuses
// the certificate as unknown, so the login is what waits for the election;
// dpWaitForLeader then reads the leader as the adopted tenant admin. A
// certificate the cluster does not know is refused every time, and the test
// fails with the node's last answer once deploymentProofLoginTimeout elapses.
func dpWaitForLogin(t *testing.T, url string) {
	t.Helper()
	pollUntil(t, deploymentProofLoginTimeout, "tenant operator login at "+url,
		func(ctx context.Context) (bool, error) {
			// The registry keeps the bearer, so later clients reuse this login.
			_, err := helpers.TenantOperatorHTTPClient(ctx, deploymentProofRequestTimeout)
			return err == nil, err
		})
}

// dpWaitForLeader waits until every node names the same platform-shard leader,
// that leader is one of the nodes, and it is not former (0 for none). It
// returns the leader's ID and the URL of the node reporting that ID as its own.
func dpWaitForLeader(t *testing.T, urls []string, former uint64) (leaderID uint64, leaderURL string) {
	t.Helper()
	// The leader's URL comes from the compose mapping of node IDs to URLs.
	ids := dpNodeIDs(t)
	members := dpTenantAdminClients(t, urls)
	pollUntil(t, 90*time.Second, "agreed platform-shard leader", func(ctx context.Context) (bool, error) {
		var agreed uint64
		for _, url := range urls {
			shard, err := dpPlatformShard(ctx, members[url])
			if err != nil {
				return false, err
			}
			id := shard.leader
			if id == 0 || id == former || (agreed != 0 && id != agreed) {
				return false, nil
			}
			agreed = id
		}
		for _, url := range urls {
			if ids[url] == agreed {
				leaderID, leaderURL = agreed, url
				return true, nil
			}
		}
		return false, nil
	})
	return leaderID, leaderURL
}

// dpNodeIDs maps each QUICBAAS_NODE<N>_URL to node ID N.
// test/integration/docker-compose.cluster.yml runs quicbaas-node<N> with
// QUICBAAS_RAFT_NODE_ID=N and the Makefile publishes its REST port as
// QUICBAAS_NODE<N>_URL, so the mapping is fixed by the stack itself.
func dpNodeIDs(t *testing.T) map[string]uint64 {
	t.Helper()
	ids := make(map[string]uint64, 3)
	for i, url := range dpNodeURLs(t) {
		ids[url] = uint64(i + 1)
	}
	return ids
}

// dpWriteState records the leader and the key for the leader-stop run.
func dpWriteState(t *testing.T, path string, state dpState) {
	t.Helper()
	content := fmt.Sprintf("%s=%d\n%s=%s\n%s=%s\n%s=%s\n%s=%s\n%s=%s\n%s=%s\n%s=%s\n",
		deploymentProofKeyLeaderNodeID, state.leaderNodeID,
		deploymentProofKeyLeaderURL, state.leaderURL,
		deploymentProofKeyKey, state.key,
		deploymentProofKeyTenantID, state.tenantID,
		deploymentProofKeyOperatorCert, state.operatorCertPath,
		deploymentProofKeyOperatorKey, state.operatorKeyPath,
		deploymentProofKeyAdminCert, state.adminCertPath,
		deploymentProofKeyAdminKey, state.adminKeyPath)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600), "write %s", path)
}

// dpReadState reads the state the formation run recorded. It fails the test
// when there is none: this test only has meaning after that run and a leader
// stop.
func dpReadState(t *testing.T) dpState {
	t.Helper()
	path := os.Getenv(deploymentProofStateEnv)
	require.NotEmpty(t, path, "%s must name the formation record; run 'make integration-test-cluster-failover'",
		deploymentProofStateEnv)
	file, err := os.Open(path)
	require.NoError(t, err, "open %s", path)
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if key, value, ok := strings.Cut(scanner.Text(), "="); ok {
			values[key] = value
		}
	}
	require.NoError(t, scanner.Err(), "read %s", path)

	leaderNodeID, err := strconv.ParseUint(values[deploymentProofKeyLeaderNodeID], 10, 64)
	require.NoError(t, err, "%s in %s", deploymentProofKeyLeaderNodeID, path)
	for _, key := range []string{
		deploymentProofKeyLeaderURL, deploymentProofKeyKey,
		deploymentProofKeyTenantID, deploymentProofKeyOperatorCert, deploymentProofKeyOperatorKey,
		deploymentProofKeyAdminCert, deploymentProofKeyAdminKey,
	} {
		require.NotEmpty(t, values[key], "%s in %s", key, path)
	}
	require.NotZero(t, leaderNodeID, "%s in %s", deploymentProofKeyLeaderNodeID, path)

	return dpState{
		leaderNodeID:     leaderNodeID,
		leaderURL:        values[deploymentProofKeyLeaderURL],
		key:              values[deploymentProofKeyKey],
		tenantID:         values[deploymentProofKeyTenantID],
		operatorCertPath: values[deploymentProofKeyOperatorCert],
		operatorKeyPath:  values[deploymentProofKeyOperatorKey],
		adminCertPath:    values[deploymentProofKeyAdminCert],
		adminKeyPath:     values[deploymentProofKeyAdminKey],
	}
}
