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

// Package main: coverage for the buildServeConfig + TLS helper paths in
// agent_serve.go.
package main

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// withServeGlobals installs a clean set of serve* globals and restores
// the originals on cleanup.
func withServeGlobals(t *testing.T) {
	t.Helper()
	origs := struct {
		ServerAddr    string
		TenantID      string
		BindAddr      string
		Backends      string
		SandboxPolicy string
		ContainerRT   string
		ImageMap      string
		ImageRegistry string
		AutoPull      bool
		WorkDir       string
		ProjectsRoot  string
		NodeCertFile  string
		NodeKeyFile   string
		ServerCAFile  string
		Heartbeat     time.Duration
		Shutdown      time.Duration
		EnrollBase    time.Duration
		EnrollMax     time.Duration
		SandboxCapAdd []string
		SandboxPids   int64
		SandboxUlim   []string
		CRIEndpoint   string
	}{
		ServerAddr:    serveServerAddr,
		TenantID:      serveTenantID,
		BindAddr:      serveBindAddr,
		Backends:      serveBackendsCSV,
		SandboxPolicy: serveSandboxPolicy,
		ContainerRT:   serveContainerRT,
		ImageMap:      serveImageMapCSV,
		ImageRegistry: serveImageRegistry,
		AutoPull:      serveAutoPull,
		WorkDir:       serveWorkDir,
		ProjectsRoot:  serveProjectsRoot,
		NodeCertFile:  serveNodeCertFile,
		NodeKeyFile:   serveNodeKeyFile,
		ServerCAFile:  serveServerCAFile,
		Heartbeat:     serveHeartbeatEvery,
		Shutdown:      serveShutdownGrace,
		EnrollBase:    serveEnrollRetry,
		EnrollMax:     serveEnrollRetryMax,
		SandboxCapAdd: serveSandboxCapAdd,
		SandboxPids:   serveSandboxPidsLimit,
		SandboxUlim:   serveSandboxUlimits,
		CRIEndpoint:   serveCRIEndpoint,
	}
	t.Cleanup(func() {
		serveServerAddr = origs.ServerAddr
		serveTenantID = origs.TenantID
		serveBindAddr = origs.BindAddr
		serveBackendsCSV = origs.Backends
		serveSandboxPolicy = origs.SandboxPolicy
		serveContainerRT = origs.ContainerRT
		serveImageMapCSV = origs.ImageMap
		serveImageRegistry = origs.ImageRegistry
		serveAutoPull = origs.AutoPull
		serveWorkDir = origs.WorkDir
		serveProjectsRoot = origs.ProjectsRoot
		serveNodeCertFile = origs.NodeCertFile
		serveNodeKeyFile = origs.NodeKeyFile
		serveServerCAFile = origs.ServerCAFile
		serveHeartbeatEvery = origs.Heartbeat
		serveShutdownGrace = origs.Shutdown
		serveEnrollRetry = origs.EnrollBase
		serveEnrollRetryMax = origs.EnrollMax
		serveSandboxCapAdd = origs.SandboxCapAdd
		serveSandboxPidsLimit = origs.SandboxPids
		serveSandboxUlimits = origs.SandboxUlim
		serveCRIEndpoint = origs.CRIEndpoint
	})
	// Reset to safe defaults so tests don't inherit residue from prior runs.
	serveServerAddr = ""
	serveTenantID = ""
	serveBindAddr = ""
	serveBackendsCSV = ""
	serveSandboxPolicy = "opt-in"
	serveContainerRT = "podman"
	serveImageMapCSV = ""
	serveImageRegistry = ""
	serveAutoPull = false
	serveWorkDir = ""
	serveProjectsRoot = ""
	serveNodeCertFile = ""
	serveNodeKeyFile = ""
	serveServerCAFile = ""
	serveHeartbeatEvery = time.Second
	serveShutdownGrace = time.Second
	serveEnrollRetry = time.Second
	serveEnrollRetryMax = time.Minute
	serveSandboxCapAdd = nil
	serveSandboxPidsLimit = 0
	serveSandboxUlimits = nil
	serveCRIEndpoint = ""
	serveMaxJobs = 0
}

// =============================================================================
// buildServeConfig
// =============================================================================

func TestBuildServeConfig_BadSandboxPolicy(t *testing.T) {
	withServeGlobals(t)
	serveSandboxPolicy = "bogus-policy"
	_, err := buildServeConfig()
	require.Error(t, err)
}

// TestBuildServeConfig_SandboxSecurityFlags: the remote fleet node's privilege
// policy is set by flags, and reaches the config every backend is built from.
func TestBuildServeConfig_SandboxSecurityFlags(t *testing.T) {
	withServeGlobals(t)
	cmd := newFleetServeCommand()
	require.NoError(t, cmd.Flags().Parse([]string{
		"--sandbox-cap-add", "SETUID,SETGID",
		"--sandbox-cap-add", "CHOWN",
		"--sandbox-pids-limit", "1024",
		"--sandbox-ulimit", "memlock=1073741824,nofile=1024:4096",
	}))

	cfg, err := buildServeConfig()
	require.NoError(t, err)
	assert.Equal(t, []string{"SETUID", "SETGID", "CHOWN"}, cfg.SandboxCapAdd)
	assert.Equal(t, int64(1024), cfg.SandboxPidsLimit)
	assert.Equal(t, []string{"memlock=1073741824", "nofile=1024:4096"}, cfg.SandboxUlimits)
	policy, err := cfg.EffectiveSandboxSecurity()
	require.NoError(t, err)
	assert.Equal(t, int64(1024), policy.EffectivePidsLimit())
	assert.Equal(t, []orchestration.ContainerUlimit{
		{Name: orchestration.UlimitMemlock, Soft: 1 << 30, Hard: 1 << 30},
		{Name: "nofile", Soft: 1024, Hard: 4096},
	}, policy.EffectiveUlimits())
}

// TestBuildServeConfig_SandboxSecurityDefaults: with neither flag the policy
// is the secure default, not "unbounded".
func TestBuildServeConfig_SandboxSecurityDefaults(t *testing.T) {
	withServeGlobals(t)
	cfg, err := buildServeConfig()
	require.NoError(t, err)
	policy, err := cfg.EffectiveSandboxSecurity()
	require.NoError(t, err)
	assert.Equal(t, orchestration.DefaultSandboxPidsLimit, policy.EffectivePidsLimit())
	capAdd, err := policy.EffectiveCapAdd()
	require.NoError(t, err)
	assert.Equal(t, []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}, capAdd)
	assert.Equal(t, []orchestration.ContainerUlimit{{
		Name: orchestration.UlimitMemlock,
		Soft: orchestration.DefaultSandboxMemlockBytes,
		Hard: orchestration.DefaultSandboxMemlockBytes,
	}}, policy.EffectiveUlimits())
}

func TestBuildServeConfig_BadImageMap(t *testing.T) {
	withServeGlobals(t)
	serveImageMapCSV = "no-equals-sign"
	_, err := buildServeConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "image-map entry")
}

func TestBuildServeConfig_TrailingEquals(t *testing.T) {
	withServeGlobals(t)
	serveImageMapCSV = "claude="
	_, err := buildServeConfig()
	require.Error(t, err)
}

func TestBuildServeConfig_Happy(t *testing.T) {
	withServeGlobals(t)
	serveServerAddr = "https://x:8443"
	serveTenantID = "t1"
	serveBackendsCSV = "claude,ollama"
	serveImageMapCSV = "claude=image-a, ollama=image-b"

	cfg, err := buildServeConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "https://x:8443", cfg.ServerAddr)
	assert.Equal(t, "t1", cfg.TenantID)
	assert.Equal(t, []fleet.BackendKind{"claude", "ollama"}, cfg.Backends)
	assert.Equal(t, "image-a", cfg.ImageMap["claude"])
	assert.Equal(t, "image-b", cfg.ImageMap["ollama"])
}

// =============================================================================
// buildFleetTLSConfig
// =============================================================================

func TestBuildAgentTLSConfig_NoCert(t *testing.T) {
	tc, err := buildFleetTLSConfig(&fleet.Config{})
	require.Error(t, err)
	assert.Nil(t, tc)
}

func TestBuildAgentTLSConfig_LoadsCA(t *testing.T) {
	dir := t.TempDir()
	caPath := filepath.Join(dir, "ca.pem")
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	writeSelfSignedCertPEM(t, caPath)
	writeSelfSignedKeyPair(t, certPath, keyPath)
	tc, err := buildFleetTLSConfig(&fleet.Config{NodeCertFile: certPath, NodeKeyFile: keyPath, ServerCAFile: caPath})
	require.NoError(t, err)
	require.NotNil(t, tc)
	assert.NotNil(t, tc.RootCAs)
	assert.Equal(t, uint16(tls.VersionTLS13), tc.MinVersion)
}

func TestBuildAgentTLSConfig_LoadsClientCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	tc, err := buildFleetTLSConfig(&fleet.Config{NodeCertFile: certPath, NodeKeyFile: keyPath})
	require.NoError(t, err)
	require.NotNil(t, tc)
	assert.Len(t, tc.Certificates, 1)
}

func TestBuildAgentTLSConfig_LoadsCAAndClientCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	caPath := filepath.Join(dir, "ca.pem")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	writeSelfSignedCertPEM(t, caPath)
	tc, err := buildFleetTLSConfig(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: caPath,
	})
	require.NoError(t, err)
	assert.Len(t, tc.Certificates, 1)
	assert.NotNil(t, tc.RootCAs)
	assert.Equal(t, uint16(tls.VersionTLS13), tc.MinVersion)
}

func TestBuildAgentTLSConfig_UnreadableCARefused(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	tc, err := buildFleetTLSConfig(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: filepath.Join(dir, "no-such-ca.pem"),
	})
	require.Error(t, err)
	assert.Nil(t, tc)
	assert.True(t, errors.Is(err, os.ErrNotExist), "err = %v", err)
}

// TestStartEventForwarder_UnusableTLSFileRefusesStart asserts that a
// certificate, key or CA file the event stream cannot use stops the node
// with an error naming it, and the forwarder never starts. It never dials
// without the client certificate or against other roots.
func TestStartEventForwarder_UnusableTLSFileRefusesStart(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setup func(t *testing.T, dir, certPath, keyPath, caPath string)
		unset func(cfg *fleet.Config)
		want  string
	}{
		{
			name: "no certificate configured",
			unset: func(cfg *fleet.Config) {
				cfg.NodeCertFile, cfg.NodeKeyFile, cfg.ServerCAFile = "", "", ""
			},
			want: "load agent key pair",
		},
		{
			name: "certificate without key",
			unset: func(cfg *fleet.Config) {
				cfg.NodeKeyFile, cfg.ServerCAFile = "", ""
			},
			want: "load agent key pair",
		},
		{
			name: "certificate file missing",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.Remove(certPath))
			},
			want: "load agent key pair",
		},
		{
			name: "certificate file not PEM",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.WriteFile(certPath, []byte("not a certificate"), 0o600))
			},
			want: "load agent key pair",
		},
		{
			name: "key file missing",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.Remove(keyPath))
			},
			want: "load agent key pair",
		},
		{
			name: "CA file missing",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.Remove(caPath))
			},
			want: "read server CA",
		},
		{
			name: "CA file empty",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.WriteFile(caPath, nil, 0o600))
			},
			want: "no PEM certificates parsed",
		},
		{
			name: "CA file not PEM",
			setup: func(t *testing.T, dir, certPath, keyPath, caPath string) {
				require.NoError(t, os.WriteFile(caPath, []byte("not a certificate"), 0o600))
			},
			want: "no PEM certificates parsed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := writeTestCredentialsForServe(t, "https://127.0.0.1:1")
			dir := t.TempDir()
			certPath := filepath.Join(dir, "node.crt")
			keyPath := filepath.Join(dir, "node.key")
			caPath := filepath.Join(dir, "ca.pem")
			writeSelfSignedKeyPair(t, certPath, keyPath)
			writeSelfSignedCertPEM(t, caPath)
			if tc.setup != nil {
				tc.setup(t, dir, certPath, keyPath, caPath)
			}
			cfg.NodeCertFile = certPath
			cfg.NodeKeyFile = keyPath
			cfg.ServerCAFile = caPath
			if tc.unset != nil {
				tc.unset(cfg)
			}

			enroller := fleet.NewProductionEnroller(fleet.ProductionEnrollerDeps{
				Logger: newFleetServeLogger(),
			})
			rt, err := fleet.NewRuntime(fleet.RuntimeConfig{
				Backends:      map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}},
				SandboxPolicy: orchestration.SandboxPolicyOptIn,
				Logger:        newFleetServeLogger(),
				WorkDir:       cfg.WorkDir,
			})
			require.NoError(t, err)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			logger := newCaptureLogger()
			stop, err := startEventForwarder(ctx, enroller, cfg, rt, &noopTokenSource{}, logger)
			require.Error(t, err)
			assert.Nil(t, stop, "a stop function was returned alongside an error")
			assert.Contains(t, err.Error(), tc.want)
			for _, line := range *logger.infos.Load() {
				assert.NotContains(t, line, "event forwarder started")
			}
		})
	}
}

// startTLSServerCappedAt serves HTTPS up to maxVersion and returns its URL and
// the path of a CA file that trusts it.
func startTLSServerCappedAt(t *testing.T, maxVersion uint16) (url, caPath string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	srv.TLS = &tls.Config{MaxVersion: maxVersion}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	caPath = filepath.Join(t.TempDir(), "server-ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(block), 0o600))
	return srv.URL, caPath
}

// requireTLS13Only asserts that a client build returns, given a server's CA
// file, reaches a TLS 1.3 server and refuses one that stops at TLS 1.2.
func requireTLS13Only(t *testing.T, build func(caPath string) *http.Client) {
	t.Helper()
	get := func(maxVersion uint16) error {
		url, caPath := startTLSServerCappedAt(t, maxVersion)
		client := build(caPath)
		defer client.CloseIdleConnections()
		resp, err := client.Get(url)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return err
	}
	require.NoError(t, get(tls.VersionTLS13), "a TLS 1.3 server is reached")
	require.ErrorContains(t, get(tls.VersionTLS12), "protocol version")
}

// =============================================================================
// buildFleetHTTPClient
// =============================================================================

func TestBuildAgentHTTPClient_Happy(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	caPath := filepath.Join(dir, "ca.pem")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	writeSelfSignedCertPEM(t, caPath)

	c, err := buildFleetHTTPClient(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: caPath,
	})
	require.NoError(t, err)
	require.NotNil(t, c)
}

func TestBuildAgentHTTPClient_RefusesTLS12Server(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	requireTLS13Only(t, func(caPath string) *http.Client {
		c, err := buildFleetHTTPClient(&fleet.Config{NodeCertFile: certPath, NodeKeyFile: keyPath, ServerCAFile: caPath})
		require.NoError(t, err)
		return c
	})
}

func TestBuildAgentHTTPClient_BadCert(t *testing.T) {
	_, err := buildFleetHTTPClient(&fleet.Config{
		NodeCertFile: "/no/cert.crt",
		NodeKeyFile:  "/no/key.key",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load agent key pair")
}

func TestBuildAgentHTTPClient_BadCA(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	writeSelfSignedKeyPair(t, certPath, keyPath)

	_, err := buildFleetHTTPClient(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: "/no/such/ca.pem",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read server CA")
}

func TestBuildAgentHTTPClient_BadCABundle(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "client.crt")
	keyPath := filepath.Join(dir, "client.key")
	caPath := filepath.Join(dir, "ca.pem")
	writeSelfSignedKeyPair(t, certPath, keyPath)
	require.NoError(t, os.WriteFile(caPath, []byte("not a PEM"), 0o600))

	_, err := buildFleetHTTPClient(&fleet.Config{
		NodeCertFile: certPath,
		NodeKeyFile:  keyPath,
		ServerCAFile: caPath,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no PEM certificates parsed")
}

// TestBuildServeConfig_EnrollRetryWindow asserts the enrollment backoff
// flags reach the daemon config. Without them an operator could not tune
// how long an agent waits for a server that boots after it.
func TestBuildServeConfig_EnrollRetryWindow(t *testing.T) {
	withServeGlobals(t)
	serveServerAddr = "https://x:8443"
	serveTenantID = "t1"
	serveEnrollRetry = 250 * time.Millisecond
	serveEnrollRetryMax = 90 * time.Second

	cfg, err := buildServeConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, 250*time.Millisecond, cfg.EnrollRetryBase)
	assert.Equal(t, 90*time.Second, cfg.EnrollRetryMax)
	assert.Equal(t, 250*time.Millisecond, cfg.EffectiveEnrollRetryBase())
	assert.Equal(t, 90*time.Second, cfg.EffectiveEnrollRetryMax())
}

// TestAgentServeCommand_EnrollRetryFlagDefaults pins the shipped defaults:
// a one-second first wait so a server that starts moments later is joined
// promptly, capped at a minute so a long outage costs one journal line per
// minute rather than thousands.
func TestAgentServeCommand_EnrollRetryFlagDefaults(t *testing.T) {
	withServeGlobals(t)
	cmd := newFleetServeCommand()
	for _, tc := range []struct {
		flag string
		want string
	}{
		{"enroll-retry-base", "1s"},
		{"enroll-retry-max", "1m0s"},
	} {
		f := cmd.Flags().Lookup(tc.flag)
		require.NotNil(t, f, "flag --%s must be registered", tc.flag)
		assert.Equal(t, tc.want, f.DefValue, "--%s default", tc.flag)
	}
}

// TestAgentServe_ProjectsRoot: --projects-root is registered with an empty
// default (which takes <work-dir>/projects), reaches the config, and the
// runtime refuses to start over a root it could not provision under — rather
// than refusing every job workspace later, one spawn at a time.
func TestAgentServe_ProjectsRoot(t *testing.T) {
	withServeGlobals(t)
	flag := newFleetServeCommand().Flags().Lookup("projects-root")
	require.NotNil(t, flag, "flag --projects-root must be registered")
	assert.Equal(t, "", flag.DefValue, "--projects-root defaults under --work-dir")

	serveServerAddr = "https://x:8443"
	serveTenantID = "t1"
	serveWorkDir = "/var/lib/quicbaas-agent"
	serveProjectsRoot = "/srv/quicbaas/projects"
	cfg, err := buildServeConfig()
	require.NoError(t, err)
	assert.Equal(t, "/srv/quicbaas/projects", cfg.EffectiveProjectsRoot())
	assert.Equal(t, "/srv/quicbaas/projects", cfg.MountPolicy().ProjectsRoot)

	serveProjectsRoot = ""
	cfg, err = buildServeConfig()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/var/lib/quicbaas-agent", "projects"), cfg.EffectiveProjectsRoot())

	relative := serveRuntimeConfig(fleet.ContainerRuntimeNone, orchestration.SandboxPolicyOptIn, "relative/work")
	_, err = buildFleetRuntime(relative, map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}}, newCaptureLogger())
	var rootErr *orchestration.WorkspaceRootError
	require.ErrorAs(t, err, &rootErr, "a relative projects root must refuse the daemon at start")
}

// TestFleetServeHelp_AllowedMountRoot holds the help of --allowed-mount-root to
// the mount policy the daemon builds without the flag: the requesting tenant's
// own workspaces under the projects root are admitted, every other directory
// is refused.
func TestFleetServeHelp_AllowedMountRoot(t *testing.T) {
	withServeGlobals(t)
	flag := newFleetServeCommand().Flags().Lookup("allowed-mount-root")
	require.NotNil(t, flag, "flag --allowed-mount-root must be registered")

	serveServerAddr = "https://x:8443"
	serveTenantID = "t1"
	serveWorkDir = t.TempDir()
	cfg, err := buildServeConfig()
	require.NoError(t, err)
	require.Empty(t, cfg.AllowedMountRoots)

	workspace := filepath.Join(cfg.EffectiveProjectsRoot(), "t1", "p1", "workspace", "k1")
	require.NoError(t, os.MkdirAll(workspace, 0o700))
	foreign := filepath.Join(cfg.EffectiveProjectsRoot(), "t2", "p1", "workspace", "k1")
	require.NoError(t, os.MkdirAll(foreign, 0o700))

	policy := cfg.MountPolicy()
	require.NoError(t, policy.AuthorizeSource("t1", orchestration.MountFieldWorkDir, workspace))
	for _, refused := range []string{t.TempDir(), foreign} {
		var notAllowed *orchestration.MountNotAllowedError
		require.ErrorAs(t, policy.AuthorizeSource("t1", orchestration.MountFieldWorkDir, refused), &notAllowed)
	}

	assert.NotContains(t, flag.Usage, "denies all host mounts")
	assert.Contains(t, flag.Usage, "Without the flag only the requesting tenant's own workspaces under the projects root (--projects-root)")
	assert.Contains(t, flag.Usage, "every other host directory is refused")
}

// TestFleetServeHelp_BackendURLs holds the help of the model server URLs to the
// backend selection: a URL alone selects no backend, --backends does.
func TestFleetServeHelp_BackendURLs(t *testing.T) {
	withServeGlobals(t)
	flags := newFleetServeCommand().Flags()
	for name, kind := range map[string]fleet.BackendKind{
		"openvino-url": fleet.BackendOpenVINO,
		"vllm-url":     fleet.BackendVLLM,
	} {
		cfg := &fleet.Config{OpenVINOBaseURL: "http://inference.example:9000", VLLMBaseURL: "http://inference.example:11435"}
		cfg.Backends = []fleet.BackendKind{fleet.BackendOllama}
		assert.False(t, cfg.Serves(kind), "%s: the URL alone selects no backend", name)
		cfg.Backends = []fleet.BackendKind{fleet.BackendACP}
		assert.True(t, cfg.Serves(kind), "%s: acp includes the backend when its URL is set", name)
		cfg.OpenVINOBaseURL, cfg.VLLMBaseURL = "", ""
		assert.False(t, cfg.Serves(kind), "%s: acp leaves the backend out without its URL", name)

		usage := flags.Lookup(name).Usage
		assert.NotContains(t, usage, "Registers the", name)
		assert.Contains(t, usage, "served when --backends names it or acp", name)
	}
	assert.Contains(t, flags.Lookup("ollama-url").Usage, `the "ollama" and "ollama-agent" backends use`)
}

// TestFleetServeHelp_Images holds the help of the image flags to how a node
// picks an image: the map is keyed by the name of a served backend, and the
// registry prefixes only a map image that has no slash.
func TestFleetServeHelp_Images(t *testing.T) {
	withServeGlobals(t)
	flags := newFleetServeCommand().Flags()

	mapUsage := flags.Lookup("image-map").Usage
	_, example, found := strings.Cut(mapUsage, "e.g., ")
	require.True(t, found, "the help of --image-map gives an example")
	serveServerAddr = "https://x:8443"
	serveTenantID = "t1"
	serveBackendsCSV = "acp,ollama"
	serveImageMapCSV = strings.TrimSuffix(example, ")")
	cfg, err := buildServeConfig()
	require.NoError(t, err)
	require.Len(t, cfg.ImageMap, 1)
	for backend := range cfg.ImageMap {
		assert.True(t, cfg.Serves(fleet.BackendKind(backend)), "the example maps %q, which no node serves", backend)
	}

	runtime, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		ImageMap:      map[string]string{"claude": "claude-code:v1", "codex": "quicbaas/codex:v1"},
		ImageRegistry: "registry.example",
		Logger:        newCaptureLogger(),
	})
	require.NoError(t, err)
	prefixed, _ := runtime.ImageFor("claude")
	assert.Equal(t, "registry.example/claude-code:v1", prefixed)
	kept, _ := runtime.ImageFor("codex")
	assert.Equal(t, "quicbaas/codex:v1", kept)
	assert.Contains(t, flags.Lookup("image-registry").Usage, "--image-map images that contain no slash")

	assert.Contains(t, flags.Lookup("auto-pull").Usage, "Pull every --image-map image at startup")
}

// TestBuildServeConfig_JobCapFlag: the declared job count reaches the config
// the heartbeat reports from, and a negative one is refused by validation.
func TestBuildServeConfig_JobCapFlag(t *testing.T) {
	withServeGlobals(t)
	cmd := newFleetServeCommand()
	require.NoError(t, cmd.Flags().Parse([]string{"--max-concurrent-jobs", "2"}))
	cfg, err := buildServeConfig()
	require.NoError(t, err)
	assert.Equal(t, 2, cfg.MaxConcurrentJobs)

	cfg.MaxConcurrentJobs = -1
	require.Error(t, cfg.Validate())
}
