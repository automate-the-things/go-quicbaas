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

//go:build integration && linux && cgo

// Package kubernetes_cri_test drives the Kubernetes CRI endpoint of a node
// agent built with the kubernetes tag through the upstream k8s.io/cri-api
// client. The agent's container runtime needs root, so the suite runs in the
// privileged container that `make integration-test-kubernetes-cri` starts.
package kubernetes_cri_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"

	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
)

const (
	// criAgentEnv names the agent binary built with the kubernetes tag.
	criAgentEnv = "KUBERNETES_CRI_AGENT"
	// plainAgentEnv names the agent binary built without it.
	plainAgentEnv = "KUBERNETES_CRI_PLAIN_AGENT"

	tenantID    = "cri-tenant"
	trustDomain = "cri.test"
	// waitLimit bounds the agent's start and its stop.
	waitLimit = time.Minute
)

// agent is one `quicbaas fleet serve` process and where it logs.
type agent struct {
	cmd    *exec.Cmd
	log    string
	exited chan struct{}
	err    error // set before exited closes
}

// startAgent starts the agent binary env names with its CRI endpoint on
// socket. Its control plane is unreachable: the endpoint must not wait for
// enrollment.
// unmountStorageHome removes the bind mount the overlay storage driver puts on
// its own directory under the agent's work directory. The mount outlives the
// agent, as podman's does, and would keep the test's directory busy.
func unmountStorageHome(t *testing.T, work string) {
	t.Helper()
	home := filepath.Join(work, "containers", "images", "overlay")
	if _, err := os.Stat(home); errors.Is(err, fs.ErrNotExist) {
		return // no runtime was started
	}
	// EINVAL: home is not a mount point.
	if err := syscall.Unmount(home, 0); err != nil && !errors.Is(err, syscall.EINVAL) {
		assert.NoError(t, err, "unmount %s", home)
	}
}

func startAgent(t *testing.T, env, socket string) *agent {
	t.Helper()
	bin := os.Getenv(env)
	require.NotEmpty(t, bin, "%s must name the agent binary", env)
	dir, ctx := t.TempDir(), context.Background()
	work := filepath.Join(dir, "work")
	// Registered before the agent's kill, so it runs once the agent is gone
	// and before dir is removed.
	t.Cleanup(func() { unmountStorageHome(t, work) })

	authority, err := certfixture.Open(ctx, certfixture.Config{Dir: filepath.Join(dir, "certs"), SPIFFETrustDomain: trustDomain})
	require.NoError(t, err)
	node, err := authority.IssueClient(ctx, certfixture.ClientFixture{File: "node", CommonName: "node@cri.test", TenantID: tenantID})
	require.NoError(t, err)
	caPEM, err := authority.CACertificatePEM()
	require.NoError(t, err)
	write := func(name string, pem []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem, 0o600))
		return path
	}

	ca := write("ca.crt", caPEM)

	a := &agent{log: filepath.Join(dir, "agent.log"), exited: make(chan struct{})}
	out, err := os.Create(a.log)
	require.NoError(t, err)
	a.cmd = exec.Command(bin, "fleet", "serve",
		"--server", "https://127.0.0.1:1",
		"--tenant", tenantID,
		"--bind", "127.0.0.1:0",
		"--backends", "ollama",
		"--sandbox-policy", "opt-in",
		"--container-runtime", "none",
		"--work-dir", work,
		"--node-cert", write("agent.crt", node.CertificatePEM),
		"--node-key", write("agent.key", node.PrivateKeyPEM),
		"--server-ca", ca,
		"--member-ca", ca,
		"--cri-endpoint", "unix://"+socket,
	)
	a.cmd.Stdout, a.cmd.Stderr = out, out
	a.cmd.Env = append(os.Environ(), "HOME="+dir)
	require.NoError(t, a.cmd.Start())
	go func() {
		a.err = a.cmd.Wait()
		close(a.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-a.exited:
		default:
			assert.NoError(t, a.cmd.Process.Kill())
			<-a.exited
		}
		assert.NoError(t, out.Close())
		if t.Failed() {
			t.Logf("agent log:\n%s", a.output(t))
		}
	})
	return a
}

func (a *agent) output(t *testing.T) string {
	t.Helper()
	out, err := os.ReadFile(a.log)
	require.NoError(t, err)
	return string(out)
}

// waitExit waits for the agent to exit and returns its exit code.
func (a *agent) waitExit(t *testing.T) int {
	t.Helper()
	select {
	case <-a.exited:
	case <-time.After(waitLimit):
		t.Fatal("the agent did not exit")
	}
	return a.cmd.ProcessState.ExitCode()
}

// criSocket is short enough to bind whatever TMPDIR is.
func criSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cri")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })
	return filepath.Join(dir, "cri.sock")
}

// TestAgentServesCRIEndpoint: an agent started with --cri-endpoint answers the
// upstream client before it has enrolled, reports what a kubelet asks at
// startup, and removes the socket when it is stopped.
func TestAgentServesCRIEndpoint(t *testing.T) {
	socket := criSocket(t)
	a := startAgent(t, criAgentEnv, socket)

	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	client := runtimeapi.NewRuntimeServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()

	var v *runtimeapi.VersionResponse
	for v == nil {
		got, err := client.Version(ctx, &runtimeapi.VersionRequest{})
		if err == nil {
			v = got
			break
		}
		select {
		case <-a.exited:
			t.Fatalf("the agent exited: %v", a.err)
		case <-ctx.Done():
			t.Fatalf("the endpoint did not answer: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
	}
	assert.Equal(t, "0.1.0", v.Version)
	assert.Equal(t, "quicbaas", v.RuntimeName)
	assert.Equal(t, "v1", v.RuntimeApiVersion)
	assert.NotEmpty(t, v.RuntimeVersion)

	st, err := client.Status(ctx, &runtimeapi.StatusRequest{})
	require.NoError(t, err)
	ready := map[string]bool{}
	for _, c := range st.Status.Conditions {
		ready[c.Type] = c.Status
	}
	assert.Equal(t, map[string]bool{runtimeapi.RuntimeReady: true, runtimeapi.NetworkReady: false}, ready)

	rc, err := client.RuntimeConfig(ctx, &runtimeapi.RuntimeConfigRequest{})
	require.NoError(t, err)
	assert.Equal(t, runtimeapi.CgroupDriver_CGROUPFS, rc.Linux.CgroupDriver)

	_, err = client.CheckpointContainer(ctx, &runtimeapi.CheckpointContainerRequest{})
	assert.Equal(t, codes.Unimplemented, status.Code(err))

	require.NoError(t, a.cmd.Process.Signal(syscall.SIGTERM))
	assert.Zero(t, a.waitExit(t))
	assert.NoFileExists(t, socket)
}

// TestAgentWithoutTheTagRefusesCRIEndpoint: the default build does not start
// with an endpoint it cannot serve.
func TestAgentWithoutTheTagRefusesCRIEndpoint(t *testing.T) {
	socket := criSocket(t)
	a := startAgent(t, plainAgentEnv, socket)
	assert.NotZero(t, a.waitExit(t))
	assert.Contains(t, a.output(t), "kubernetes")
	assert.NoFileExists(t, socket)
}
