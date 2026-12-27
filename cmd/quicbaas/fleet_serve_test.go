// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// TestStripURLScheme covers the URL-to-grpc-target normaliser used by
// the agent serve loop to convert the persisted "event_ingest_addr"
// (a full https URL set by the server) into the "host:port" form
// google.golang.org/grpc.NewClient consumes. Pass-through behaviour
// for already-normalised strings keeps the helper safe against
// either input shape.
func TestStripURLScheme(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"https_url", "https://198.51.100.7:19090", "198.51.100.7:19090"},
		{"http_url", "http://198.51.100.7:19090", "198.51.100.7:19090"},
		{"url_with_trailing_slash", "https://daemon.example.com:19090/", "daemon.example.com:19090"},
		{"already_host_port", "198.51.100.7:19090", "198.51.100.7:19090"},
		{"empty", "", ""},
		{"whitespace", "   ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripURLScheme(tc.in)
			if got != tc.want {
				t.Fatalf("stripURLScheme(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// captureLogger is a minimal interfaces.Logger that records Warnf/
// Infof messages so tests can assert on what the daemon serve path
// logged when event forwarding is disabled vs. started.
type captureLogger struct {
	fleetServeLogger
	warns atomic.Pointer[[]string]
	infos atomic.Pointer[[]string]
}

func newCaptureLogger() *captureLogger {
	cl := &captureLogger{}
	w := []string{}
	i := []string{}
	cl.warns.Store(&w)
	cl.infos.Store(&i)
	return cl
}

func (c *captureLogger) Warnf(format string, args ...interface{}) {
	cur := c.warns.Load()
	updated := append(*cur, formatLog(format, args...))
	c.warns.Store(&updated)
}

func (c *captureLogger) Infof(format string, args ...interface{}) {
	cur := c.infos.Load()
	updated := append(*cur, formatLog(format, args...))
	c.infos.Store(&updated)
}

// formatLog mirrors the fleetServeLogger output without writing to
// stderr so tests can introspect logger calls without leaking lines
// into the test runner output.
func formatLog(format string, args ...interface{}) string {
	const maxArgs = 16
	if len(args) > maxArgs {
		args = args[:maxArgs]
	}
	out := format
	for _, a := range args {
		switch v := a.(type) {
		case string:
			out += " " + v
		case error:
			out += " " + v.Error()
		default:
			b, _ := json.Marshal(v)
			out += " " + string(b)
		}
	}
	return out
}

// writeTestCredentialsForServe enrolls against a stub control plane so the
// production enroller stores its own credentials record, then returns a
// config pointed at that work dir.
func writeTestCredentialsForServe(t *testing.T, ingestAddr string) *fleet.Config {
	t.Helper()
	enrolled := map[string]any{
		"client_id":          "client-x",
		"client_secret":      "secret-x",
		"agent_id":           "agent-x",
		"service_account_id": "sa-x",
		"role":               "agent-runtime",
		"scopes":             []string{"agent:runtime:spawn"},
	}
	if ingestAddr != "" {
		enrolled["event_ingest_addr"] = ingestAddr
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := enrolled
		if strings.HasPrefix(r.URL.Path, "/oauth2/") {
			body = map[string]any{"access_token": "jwt", "token_type": "Bearer", "expires_in": 3600}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()

	cfg := &fleet.Config{
		ServerAddr: srv.URL,
		TenantID:   "tenant-a",
		WorkDir:    filepath.Join(t.TempDir(), "agent"),
	}
	enroller := fleet.NewProductionEnroller(fleet.ProductionEnrollerDeps{
		HTTPClient: srv.Client(),
		Logger:     newFleetServeLogger(),
	})
	if _, err := enroller.ReregisterWithConfig(context.Background(), cfg); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	cfg.ServerAddr = "https://localhost:18080"
	return cfg
}

// TestStartEventForwarder_DisablesWhenIngestAddrAbsent asserts that a
// daemon enrollment that did NOT advertise event_ingest_addr (older
// server, REST-only deployment) results in the forwarder NOT being
// installed on the runtime — and a clear warning logged. This is the
// "atomic cut" path: rather than dialing a fallback port that fails
// h2 ALPN, the daemon silently disables event forwarding and surfaces
// it to operators via the warn log.
func TestStartEventForwarder_DisablesWhenIngestAddrAbsent(t *testing.T) {
	t.Parallel()

	cfg := writeTestCredentialsForServe(t, "")
	enroller := fleet.NewProductionEnroller(fleet.ProductionEnrollerDeps{
		Logger: newFleetServeLogger(),
	})
	rt, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends:      map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}},
		SandboxPolicy: orchestration.SandboxPolicyOptIn,
		Logger:        newFleetServeLogger(),
		WorkDir:       cfg.WorkDir,
	})
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}

	logger := newCaptureLogger()
	stop, err := startEventForwarder(context.Background(), enroller, cfg, rt, &noopTokenSource{}, logger)
	if err != nil {
		t.Fatalf("startEventForwarder: %v", err)
	}
	if stop == nil {
		t.Fatal("startEventForwarder returned a nil stop function with forwarding disabled")
	}
	if err := stop(context.Background()); err != nil {
		t.Fatalf("stop with forwarding disabled: %v", err)
	}

	// Forwarder install must be skipped on the empty-addr path. The
	// runtime exposes no public probe today; we assert via the warn
	// log the disabled-forwarding path emitted instead so a future
	// refactor that silently re-enables forwarding fails the test.
	warns := *logger.warns.Load()
	found := false
	for _, w := range warns {
		if containsAll(w, "event ingest", "disabled") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected warning about disabled event forwarding, got warns=%v", warns)
	}
}

// TestStartEventForwarder_MissingCredentialsIsTypedError asserts that
// invoking startEventForwarder before enrollment has produced
// credentials surfaces ErrEnrollmentMissingCredentials so the
// daemon serve loop can react with a precise log line rather than
// guessing at a generic IO error.
func TestStartEventForwarder_MissingCredentialsIsTypedError(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cfg := &fleet.Config{
		ServerAddr: "https://localhost:18080",
		TenantID:   "tenant-a",
		WorkDir:    filepath.Join(tmp, "agent"),
	}
	if err := os.MkdirAll(cfg.WorkDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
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
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}
	logger := newCaptureLogger()
	stop, err := startEventForwarder(context.Background(), enroller, cfg, rt, &noopTokenSource{}, logger)
	if !errors.Is(err, fleet.ErrEnrollmentMissingCredentials) {
		t.Fatalf("want ErrEnrollmentMissingCredentials, got %v", err)
	}
	if stop != nil {
		t.Fatal("startEventForwarder returned a stop function alongside an error")
	}
}

// noopTokenSource satisfies fleet.TokenSource without performing any
// network IO — startEventForwarder only consults it when wiring the
// forwarder, which the disabled path skips.
type noopTokenSource struct{}

func (n *noopTokenSource) Token(ctx context.Context) (string, error) {
	return "", nil
}

func (n *noopTokenSource) Invalidate() {}

// containsAll reports whether every needle is present somewhere in
// haystack — keeps the warning-text assertion robust to formatting
// differences without anchoring on the entire string.
func containsAll(haystack string, needles ...string) bool {
	for _, n := range needles {
		if !contains(haystack, n) {
			return false
		}
	}
	return true
}

// contains is a strings.Contains replacement to avoid an extra import
// here when the test file already pulls in the common deps.
func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// serveStubBackend is the minimum AgentBackend implementation needed
// to satisfy NewRuntime in tests that only exercise enrollment + the
// event-forwarder helper. None of its methods are actually invoked.
type serveStubBackend struct{}

func (s *serveStubBackend) Spawn(ctx context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	return nil, nil
}
func (s *serveStubBackend) Prompt(ctx context.Context, req *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return nil, nil
}
func (s *serveStubBackend) Status(ctx context.Context, sessionID string) (*orchestration.SessionStatus, error) {
	return nil, nil
}
func (s *serveStubBackend) Close(ctx context.Context, sessionID string) error {
	return nil
}
func (s *serveStubBackend) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{}
}
func (s *serveStubBackend) Type() string         { return "stub" }
func (s *serveStubBackend) ToolGuidance() string { return "" }

// Compile-time assertion the stub satisfies the production interface
// so a future contract drift surfaces here, not in a test runtime.
var _ orchestration.AgentBackend = (*serveStubBackend)(nil)

// =============================================================================
// Container runtime wiring (go-quicbaas#732)
// =============================================================================

// serveRuntimeConfig returns the minimum fleet.Config buildFleetRuntime needs,
// with the container-runtime selector and sandbox policy under test.
func serveRuntimeConfig(selector fleet.ContainerRuntimeSelector, policy orchestration.SandboxPolicy, workDir string) *fleet.Config {
	return &fleet.Config{
		ServerAddr:       "https://control.invalid:8443",
		TenantID:         "tenant-a",
		BindAddr:         "127.0.0.1:0",
		SandboxPolicy:    policy,
		ContainerRuntime: selector,
		WorkDir:          workDir,
	}
}

// TestBuildAgentRuntime_SelectorReachesRuntime is the regression for the
// reported defect: `fleet serve` parsed --container-runtime and never handed it
// to the runtime, so every sandboxed spawn was refused for want of an engine.
// Selecting "none" is the host-independent proof that the selector is read at
// all — under a required policy it must abort the daemon at boot.
func TestBuildAgentRuntime_SelectorReachesRuntime(t *testing.T) {
	t.Parallel()

	backends := map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}}

	t.Run("none under required policy refuses to start", func(t *testing.T) {
		t.Parallel()
		logger := newCaptureLogger()
		cfg := serveRuntimeConfig(fleet.ContainerRuntimeNone, orchestration.SandboxPolicyRequired, t.TempDir())

		rt, err := buildFleetRuntime(cfg, backends, logger)
		if rt != nil {
			t.Fatal("a required-policy daemon with no container runtime must not start")
		}
		if !errors.Is(err, fleet.ErrRuntimeSandboxRequiredNoRuntime) {
			t.Fatalf("expected ErrRuntimeSandboxRequiredNoRuntime, got %v", err)
		}
		if !loggedContains(logger, "container runtime: none") {
			t.Fatalf("boot log must report the resolved runtime, got %v", *logger.infos.Load())
		}
	})

	t.Run("none under opt-in policy starts without an engine", func(t *testing.T) {
		t.Parallel()
		logger := newCaptureLogger()
		cfg := serveRuntimeConfig(fleet.ContainerRuntimeNone, orchestration.SandboxPolicyOptIn, t.TempDir())

		rt, err := buildFleetRuntime(cfg, backends, logger)
		if err != nil {
			t.Fatalf("buildFleetRuntime: %v", err)
		}
		if rt.SandboxResolver().HasContainerRuntime() {
			t.Fatal("selector none must leave the daemon without a container runtime")
		}
	})

	t.Run("unknown selector is a typed error", func(t *testing.T) {
		t.Parallel()
		logger := newCaptureLogger()
		cfg := serveRuntimeConfig(fleet.ContainerRuntimeSelector("runc"), orchestration.SandboxPolicyOptIn, t.TempDir())

		rt, err := buildFleetRuntime(cfg, backends, logger)
		if rt != nil {
			t.Fatal("an unknown --container-runtime must not produce a runtime")
		}
		if !errors.Is(err, fleet.ErrConfigUnknownRuntime) {
			t.Fatalf("expected ErrConfigUnknownRuntime, got %v", err)
		}
	})
}

// loggedContains reports whether any INFO line the serve path emitted contains
// substr.
func loggedContains(logger *captureLogger, substr string) bool {
	for _, line := range *logger.infos.Load() {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

// TestStopAgent covers the order, the bound and the error handling of the
// agent's shutdown: the daemon first, then the event forwarder.
func TestStopAgent(t *testing.T) {
	t.Parallel()

	errDaemon := errors.New("daemon stop failed")
	errForwarder := errors.New("forwarder stop failed")
	cases := []struct {
		name         string
		daemonErr    error
		forwarderErr error
		wantWarns    int
	}{
		{name: "both stop"},
		{name: "daemon fails", daemonErr: errDaemon},
		{name: "forwarder fails", forwarderErr: errForwarder, wantWarns: 1},
		{name: "both fail", daemonErr: errDaemon, forwarderErr: errForwarder, wantWarns: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logger := newCaptureLogger()
			var calls []string
			stopDaemon := func() error {
				calls = append(calls, "daemon")
				return tc.daemonErr
			}
			stopForwarder := func(ctx context.Context) error {
				calls = append(calls, "forwarder")
				if _, ok := ctx.Deadline(); !ok {
					t.Error("the forwarder's context has no deadline")
				}
				return tc.forwarderErr
			}

			err := stopAgent(stopDaemon, stopForwarder, time.Minute, logger)
			if !errors.Is(err, tc.daemonErr) {
				t.Errorf("stopAgent: error = %v, want %v", err, tc.daemonErr)
			}
			if got := strings.Join(calls, ","); got != "daemon,forwarder" {
				t.Errorf("stop order = %q, want %q", got, "daemon,forwarder")
			}
			warns := *logger.warns.Load()
			if len(warns) != tc.wantWarns {
				t.Fatalf("warnings = %v, want %d", warns, tc.wantWarns)
			}
			if tc.wantWarns > 0 && !strings.Contains(warns[0], errForwarder.Error()) {
				t.Errorf("warning %q does not name the forwarder error", warns[0])
			}
		})
	}
}
