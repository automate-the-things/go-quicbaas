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

//go:build integration

// Package servicejobs runs service jobs on a real node, driven by the CLI.
//
// The node is the production server started in-process with its network
// listeners and its authorization gate on: its own scheduler starts the
// runs, its own placement plane places the instances, its own launcher
// starts them and its own grants give them their identity. A tenant admin
// holding a certificate the node issued calls the verbs over each network
// transport. Only the container engine is a stub (engine_test.go), so the
// suite decides how long an instance runs and how it exits.
package servicejobs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/netport"
	"github.com/jeremyhahn/go-quicbaas/pkg/transparency/transparencytest"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	tenant          = "acme"
	bootTimeout     = 90 * time.Second
	shutdownTimeout = 30 * time.Second
	// runTimeout bounds a run of a few instances: the node launches and
	// reads them on a tick of five seconds.
	runTimeout = 2 * time.Minute
)

// transports are the network transports that serve the job verbs.
var transports = []helpers.Transport{
	helpers.TransportGRPC, helpers.TransportREST, helpers.TransportQUIC, helpers.TransportMCP,
}

// shared is the node every test in the package uses; each test has jobs of
// its own.
var shared *node

// node is the running server and what a caller needs to reach it.
type node struct {
	dir     string
	engine  *stubEngine
	ports   map[helpers.Transport]int
	caFile  string
	srv     *server.Server
	started chan error
}

func TestMain(m *testing.M) {
	os.Exit(runPackage(m))
}

func runPackage(m *testing.M) (code int) {
	dir, err := os.MkdirTemp("", "qb-jobs-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "service-jobs: create the data directory:", err)
		return 1
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintln(os.Stderr, "service-jobs: remove the data directory:", err)
		}
	}()
	engine, err := installStubEngine(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "service-jobs: install the stub engine:", err)
		return 1
	}
	shared = &node{dir: dir, engine: engine, started: make(chan error, 1)}
	defer shared.stop()
	return m.Run()
}

// stop shuts the server down, if a test started it.
func (n *node) stop() {
	if n.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := n.srv.Shutdown(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "service-jobs: shut down:", err)
	}
	select {
	case <-n.started:
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr, "service-jobs: the server did not stop in time")
	}
}

// plane is the state startNode prepares once for the package.
type plane struct {
	*node
	rt        *serviceplanetest.Runtime
	placement string // the placement node this host is in the tenant
	cert, key string // the tenant admin's credential
}

var prepared *plane

// startNode answers the package's node, started and with the tenant
// provisioned and this host registered in it as a placement node. Tests
// call it before they run in parallel.
func startNode(t *testing.T) *plane {
	t.Helper()
	if prepared != nil {
		return prepared
	}
	require.Nil(t, shared.srv, "the node failed to start in an earlier test")
	n := shared
	rt := serviceplanetest.NewRuntime(t)

	ports, err := netport.Reserve(4)
	require.NoError(t, err)
	n.ports = map[helpers.Transport]int{
		helpers.TransportGRPC: ports[1], helpers.TransportREST: ports[2],
		// QUIC is served on REST's port number, over UDP.
		helpers.TransportQUIC: ports[2], helpers.TransportMCP: ports[3],
	}
	raft := net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[0]))

	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = helpers.SPIFFETrustDomain
	cfg.Server.Embedded = false
	cfg.Server.GRPC.Enabled, cfg.Server.GRPC.Port = true, ports[1]
	cfg.Server.REST.Enabled, cfg.Server.REST.Port = true, ports[2]
	cfg.Server.MCP.Enabled, cfg.Server.MCP.Port = true, ports[3]
	cfg.Storage.DataDir = filepath.Join(n.dir, "data")
	cfg.Storage.WALDir = filepath.Join(n.dir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Raft.RaftAddress, cfg.Raft.ListenAddress = raft, raft
	cfg.Logging.Level = "error"
	cfg.Security.RequireAuthz = true
	cfg.Scheduler.Enabled = true
	// The grants store an instance's credentials as secrets, which a node
	// refuses without a seal.
	cfg.Seal.Enabled = true
	cfg.Seal.Strategy = "passphrase"
	n.caFile = filepath.Join(cfg.Storage.DataDir, "certs", "ca-chain.crt")

	n.srv, err = server.NewServer(cfg,
		server.WithSealPassphrase([]byte("service-jobs-integration-test-passphrase")),
		server.WithServicePlane(service.ServicePlaneRuntime{
			Verifier: rt.Verifier, Domain: "svc.example.test", TransparencyLog: &transparencytest.Log{},
		}))
	require.NoError(t, err)
	// Start blocks until shutdown on a node that is not embedded.
	go func() { n.started <- n.srv.Start() }()

	p := &plane{node: n, rt: rt, cert: filepath.Join(n.dir, "tenant.crt"), key: filepath.Join(n.dir, "tenant.key")}
	p.provision(t, filepath.Join(cfg.Storage.DataDir, "admin"))

	p.placement, err = os.Hostname()
	require.NoError(t, err)
	p.must(t, helpers.TransportGRPC, nil, "scheduler", "node", "register", p.placement,
		"--capacity", "cpu_millis=64000", "--capacity", "memory_bytes=68719476736", "--ttl", "1800")
	prepared = p
	return p
}

// provision creates the tenant as the platform admin whose credential the
// node wrote to adminDir at first boot, and keeps the certificate the node
// issues to the tenant's admin. It retries until the node serves.
func (p *plane) provision(t *testing.T, adminDir string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "admin"}}, key)
	require.NoError(t, err)
	csrFile := filepath.Join(p.dir, "tenant.csr")
	require.NoError(t, os.WriteFile(p.key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
	require.NoError(t, os.WriteFile(csrFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}), 0o600))

	deadline := time.Now().Add(bootTimeout)
	for {
		select {
		case err := <-p.started:
			p.started <- err
			require.FailNow(t, "the server returned before it served", "%v", err)
		default:
		}
		res := p.runAs(t, helpers.TransportGRPC, filepath.Join(adminDir, "admin.crt"), filepath.Join(adminDir, "admin.key"),
			"iam", "tenant", "provision", tenant, "--isolation-type", "prefix", "--admin-csr", csrFile, "--admin-cert-out", p.cert)
		if res.ExitCode == 0 {
			return
		}
		require.True(t, time.Now().Before(deadline), "provision the tenant: %s%s", res.Stdout, res.Stderr)
		time.Sleep(time.Second)
	}
}

// runAs runs the CLI over transport with the given client certificate.
func (p *plane) runAs(t *testing.T, transport helpers.Transport, cert, key string, args ...string) *helpers.CLIResult {
	t.Helper()
	cli, err := helpers.NewCLIExecutor(t, transport,
		helpers.WithAddress(net.JoinHostPort("localhost", strconv.Itoa(p.ports[transport]))),
		helpers.WithExtraArgs("--tls-ca", p.caFile, "--tls-cert", cert, "--tls-key", key))
	require.NoError(t, err)
	res, err := cli.Execute(context.Background(), args...)
	require.NoError(t, err)
	return res
}

// run runs the CLI as the tenant's admin.
func (p *plane) run(t *testing.T, transport helpers.Transport, args ...string) *helpers.CLIResult {
	t.Helper()
	return p.runAs(t, transport, p.cert, p.key, args...)
}

// must runs the CLI as the tenant's admin, requires success and decodes the
// JSON it prints into out, unless out is nil.
func (p *plane) must(t *testing.T, transport helpers.Transport, out any, args ...string) {
	t.Helper()
	if out != nil {
		args = append(args, "--output", "json")
	}
	res := p.run(t, transport, args...)
	require.Zero(t, res.ExitCode, "%s: %v: %s%s", transport, args, res.Stdout, res.Stderr)
	if out != nil {
		require.NoError(t, res.JSON(out), "%s: %v printed %s", transport, args, res.Stdout)
	}
}

// jobRecord is what the job verbs print.
type jobRecord struct {
	Name         string `json:"name"`
	SchedulerJob uint64 `json:"scheduler_job"`
	Runs         int    `json:"runs"`
}

// execution is an entry of the scheduler job's history. The handler answers
// the run as Result when it succeeds, and the run's outcome as Error when it
// does not.
type execution struct {
	Error  string `json:"error"`
	Result []byte `json:"result"`
}

// run decodes the run an execution holds as its result.
func (e execution) run(t *testing.T) serviceplane.JobRun {
	t.Helper()
	require.Empty(t, e.Error)
	var run serviceplane.JobRun
	require.NoError(t, json.Unmarshal(e.Result, &run))
	return run
}

// placement is an entry of the tenant's placements.
type placement struct {
	WorkloadID string `json:"workload_id"`
	Group      string `json:"group"`
	NodeID     string `json:"node_id"`
}

// deploy signs j, deploys it over transport and undeploys it when the test
// ends, if the test has not.
func (p *plane) deploy(t *testing.T, transport helpers.Transport, j *serviceplane.JobManifest) jobRecord {
	t.Helper()
	data, err := json.Marshal(p.rt.SignJob(t, j))
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "job.json")
	require.NoError(t, os.WriteFile(file, data, 0o600))
	var rec jobRecord
	p.must(t, transport, &rec, "services", "job", "deploy", "--manifest", file)
	require.NotEmpty(t, rec.SchedulerJob, "a deployed job has a scheduler job")
	t.Cleanup(func() { p.run(t, helpers.TransportGRPC, "services", "job", "undeploy", j.Name) })
	return rec
}

// get answers the job's record, which counts the runs opened.
func (p *plane) get(t *testing.T, transport helpers.Transport, name string) jobRecord {
	t.Helper()
	var rec jobRecord
	p.must(t, transport, &rec, "services", "job", "get", name)
	return rec
}

// history answers the executions of a scheduler job.
func (p *plane) history(t *testing.T, transport helpers.Transport, schedulerJob uint64) []execution {
	t.Helper()
	var out struct {
		Executions []execution `json:"executions"`
	}
	p.must(t, transport, &out, "scheduler", "job", "history", strconv.FormatUint(schedulerJob, 10))
	return out.Executions
}

// placements answers the tenant's placements in group.
func (p *plane) placements(t *testing.T, group string) []placement {
	t.Helper()
	var out []placement
	p.must(t, helpers.TransportGRPC, &out, "scheduler", "placement", "list", "--group", group)
	return out
}

// eventually polls cond until it holds or the run's time is over.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(runTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			require.FailNow(t, "timed out waiting for "+what)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ended answers the executions of rec's scheduler job that have ended.
func (p *plane) ended(t *testing.T, transport helpers.Transport, rec jobRecord) []execution {
	t.Helper()
	return slices.DeleteFunc(p.history(t, transport, rec.SchedulerJob), func(e execution) bool {
		return e.Error == "" && len(e.Result) == 0
	})
}

// finished waits for the one run of a job without a schedule to end and
// answers the execution that recorded it.
func (p *plane) finished(t *testing.T, transport helpers.Transport, rec jobRecord) execution {
	t.Helper()
	var execs []execution
	eventually(t, rec.Name+" to finish its run", func() bool {
		execs = p.ended(t, transport, rec)
		return len(execs) > 0
	})
	require.Len(t, execs, 1, "a job without a schedule runs once")
	assert.Equal(t, 1, p.get(t, transport, rec.Name).Runs, "a job without a schedule runs once")
	return execs[0]
}

// job is a manifest for name in the tenant.
func job(name string, completions, parallelism, backoff int) *serviceplane.JobManifest {
	j := serviceplanetest.JobManifest(tenant, name)
	j.Completions, j.Parallelism, j.BackoffLimit = &completions, &parallelism, &backoff
	return j
}

// TestServiceJobs_RunsToCompletions deploys a job of four instances, two at
// a time, over each network transport: the scheduler starts its one run, the
// run ends when four instances have exited zero, never more than two run at
// once, and the scheduler's execution holds the run as its result.
func TestServiceJobs_RunsToCompletions(t *testing.T) {
	p := startNode(t)
	t.Parallel()
	for _, transport := range transports {
		t.Run(string(transport), func(t *testing.T) {
			t.Parallel()
			name := "sums-" + string(transport)
			p.engine.plan(t, name, instance{seconds: 3})

			rec := p.deploy(t, transport, job(name, 4, 2, 0))
			run := p.finished(t, transport, rec).run(t)

			assert.EqualValues(t, "succeeded", run.Phase, "reason: %s", run.Reason)
			assert.Equal(t, 4, run.Succeeded)
			assert.Zero(t, run.Failed)
			active := p.engine.active(t, name)
			require.Len(t, active, 4, "one container starts per completion")
			assert.Equal(t, 2, slices.Max(active), "two instances run at once, and no more")

			var jobs []jobRecord
			p.must(t, transport, &jobs, "services", "job", "list")
			assert.True(t, slices.ContainsFunc(jobs, func(r jobRecord) bool { return r.Name == name }), "the list holds the job")

			p.must(t, transport, nil, "services", "job", "undeploy", name)
			res := p.run(t, transport, "services", "job", "get", name)
			assert.NotZero(t, res.ExitCode, "an undeployed job is gone")
		})
	}
}

// TestServiceJobs_RetryLimit covers both sides of the limit: failures within
// it are retried and the run succeeds, one more fails the run, and the
// scheduler's execution fails with the exit codes.
func TestServiceJobs_RetryLimit(t *testing.T) {
	p := startNode(t)
	t.Parallel()
	t.Run("within", func(t *testing.T) {
		t.Parallel()
		p.engine.plan(t, "flaky", instance{code: 3}, instance{code: 4}, instance{})
		run := p.finished(t, helpers.TransportGRPC, p.deploy(t, helpers.TransportGRPC, job("flaky", 1, 1, 2))).run(t)

		assert.EqualValues(t, "succeeded", run.Phase, "reason: %s", run.Reason)
		assert.Equal(t, 1, run.Succeeded)
		assert.Equal(t, 2, run.Failed)
		assert.Len(t, p.engine.active(t, "flaky"), 3)
	})
	t.Run("beyond", func(t *testing.T) {
		t.Parallel()
		p.engine.plan(t, "broken", instance{code: 7})
		exec := p.finished(t, helpers.TransportGRPC, p.deploy(t, helpers.TransportGRPC, job("broken", 1, 1, 1)))

		assert.Contains(t, exec.Error, "0 instances succeeded, 2 failed", "the first failure is retried, the second is over the limit")
		assert.Contains(t, exec.Error, "exit codes [7", "the execution says how the instances exited")
		assert.Len(t, p.engine.active(t, "broken"), 2, "a failed run starts no more instances")
	})
}

// TestServiceJobs_Schedule deploys a job with a schedule: each firing is a
// run and an execution of its own, and none follows once the job is
// undeployed.
func TestServiceJobs_Schedule(t *testing.T) {
	p := startNode(t)
	t.Parallel()
	p.engine.plan(t, "ticker", instance{})
	j := job("ticker", 1, 1, 0)
	j.Schedule = "@every 8s"
	rec := p.deploy(t, helpers.TransportREST, j)

	var ended []execution
	eventually(t, "two runs of the schedule", func() bool {
		ended = p.ended(t, helpers.TransportREST, rec)
		return len(ended) >= 2
	})
	first, second := ended[0].run(t), ended[1].run(t)
	assert.EqualValues(t, "succeeded", first.Phase, "reason: %s", first.Reason)
	assert.EqualValues(t, "succeeded", second.Phase, "reason: %s", second.Reason)
	assert.NotEqual(t, first.ID, second.ID, "each firing is a run of its own")

	p.must(t, helpers.TransportREST, nil, "services", "job", "undeploy", "ticker")
	launched := len(p.engine.active(t, "ticker"))
	time.Sleep(15 * time.Second)
	assert.Len(t, p.engine.active(t, "ticker"), launched, "an undeployed job is not started again")
}

// TestServiceJobs_PlacedWithJobAsGroup reads the tenant's placements while a
// run is going: each instance is placed on this host's node with the job as
// its group, and the placements are released when the run ends.
func TestServiceJobs_PlacedWithJobAsGroup(t *testing.T) {
	p := startNode(t)
	t.Parallel()
	p.engine.plan(t, "spread", instance{seconds: 12})
	j := job("spread", 2, 2, 0)
	group := j.FullName()
	rec := p.deploy(t, helpers.TransportGRPC, j)

	var placed []placement
	eventually(t, "both instances to be placed", func() bool {
		placed = p.placements(t, group)
		return len(placed) == 2
	})
	for _, pl := range placed {
		assert.Equal(t, group, pl.Group)
		assert.Equal(t, p.placement, pl.NodeID)
	}

	run := p.finished(t, helpers.TransportGRPC, rec).run(t)
	assert.EqualValues(t, "succeeded", run.Phase, "reason: %s", run.Reason)
	var ids []string
	for _, pl := range placed {
		ids = append(ids, pl.WorkloadID)
	}
	for _, in := range run.Instances {
		assert.True(t, slices.ContainsFunc(ids, func(id string) bool { return id == in.ID }), "instance %s was placed: %v", in.ID, ids)
		assert.Equal(t, p.placement, in.Node)
	}
	eventually(t, "the placements to be released", func() bool { return len(p.placements(t, group)) == 0 })
}
