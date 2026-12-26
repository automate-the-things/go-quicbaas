//go:build linux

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
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/agentcert"
)

// serveExitLimit bounds how long a test waits for waitForSignalAndStop.
const serveExitLimit = 10 * time.Second

// serveExitEnroller enrolls every daemon under one fixed identity.
type serveExitEnroller struct {
	identity *orchestration.AgentIdentity
}

func (e *serveExitEnroller) Enroll(context.Context, *fleet.Config) (*orchestration.AgentIdentity, error) {
	return e.identity, nil
}

// serveExitSpawnServer records its Stop and returns stopErr from it.
type serveExitSpawnServer struct {
	stopErr error
	stopped atomic.Bool
}

func (f *serveExitSpawnServer) Start(context.Context) error { return nil }

func (f *serveExitSpawnServer) Stop(context.Context) error {
	f.stopped.Store(true)
	return f.stopErr
}

func (f *serveExitSpawnServer) Addr() string { return "127.0.0.1:0" }

// serveExitReregisterer counts its calls and refuses every one.
type serveExitReregisterer struct {
	calls atomic.Int32
}

func (r *serveExitReregisterer) Reregister(context.Context) (*orchestration.AgentIdentity, error) {
	r.calls.Add(1)
	return nil, errors.New("enroll refused")
}

// startServeExitDaemon starts a daemon whose real heartbeat sender talks to a
// control plane that answers every request with status.
func startServeExitDaemon(t *testing.T, status int, spawn *serveExitSpawnServer, rereg *serveExitReregisterer) *fleet.Daemon {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cert, key, ca := agentcert.Write(t, dir)
	cfg := &fleet.Config{
		ServerAddr:        srv.URL,
		TenantID:          "tenant-a",
		BindAddr:          "127.0.0.1:0",
		WorkDir:           filepath.Join(dir, "agent"),
		ContainerRuntime:  fleet.ContainerRuntimeNone,
		HeartbeatInterval: 10 * time.Millisecond,
		ShutdownGrace:     5 * time.Second,
		NodeCertFile:      cert,
		NodeKeyFile:       key,
		ServerCAFile:      ca,
	}
	logger := newCaptureLogger()
	rt, err := fleet.NewRuntime(fleet.RuntimeConfig{
		Backends: map[string]orchestration.AgentBackend{"stub": &serveStubBackend{}},
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	heartbeat, err := fleet.NewHTTPHeartbeatSender(fleet.HTTPHeartbeatConfig{
		ServerAddr: srv.URL,
		TenantID:   cfg.TenantID,
		HTTPClient: srv.Client(),
		Tokens: &fleet.CachingTokenSource{
			Refresh: func(context.Context) (string, time.Time, error) {
				return "token", time.Now().Add(time.Hour), nil
			},
		},
		Logger:       logger,
		Reregisterer: rereg,
	})
	if err != nil {
		t.Fatalf("NewHTTPHeartbeatSender: %v", err)
	}
	d, err := fleet.NewDaemon(cfg, fleet.DaemonDeps{
		Runtime:     rt,
		Enroller:    &serveExitEnroller{identity: &orchestration.AgentIdentity{AgentID: "a", TenantID: cfg.TenantID}},
		Heartbeat:   heartbeat,
		SpawnServer: spawn,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Only the first Stop does the teardown, so after a test that passed this
	// one returns nil.
	t.Cleanup(func() {
		if err := d.Stop(context.Background()); err != nil {
			t.Logf("Stop in cleanup: %v", err)
		}
	})
	return d
}

// TestWaitForSignalAndStop_ReturnsTheReregisterFailure verifies fleet serve
// stops the daemon and returns its run error once the node can no longer
// re-register, so the process exits non-zero (go-quicbaas#1680).
func TestWaitForSignalAndStop_ReturnsTheReregisterFailure(t *testing.T) {
	errStop := errors.New("spawn server stop refused")
	for _, tc := range []struct {
		name    string
		stopErr error
	}{
		{name: "clean stop"},
		{name: "stop error is joined", stopErr: errStop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spawn := &serveExitSpawnServer{stopErr: tc.stopErr}
			rereg := &serveExitReregisterer{}
			d := startServeExitDaemon(t, http.StatusNotFound, spawn, rereg)

			result := make(chan error, 1)
			go func() { result <- waitForSignalAndStop(d) }()

			var err error
			select {
			case err = <-result:
			case <-time.After(serveExitLimit):
				t.Fatal("fleet serve kept running after the last failed re-registration")
			}

			if err == nil {
				t.Fatal("err = nil; want the re-registration failure")
			}
			if !errors.Is(err, fleet.ErrNodeReRegisterFailed) {
				t.Errorf("err = %v; want fleet.ErrNodeReRegisterFailed", err)
			}
			var failed *fleet.ReregisterFailedError
			if !errors.As(err, &failed) {
				t.Fatalf("err = %v; want *fleet.ReregisterFailedError", err)
			}
			if failed.Attempts < 3 {
				t.Errorf("Attempts = %d; want at least 3", failed.Attempts)
			}
			if !strings.Contains(err.Error(), "enroll refused") {
				t.Errorf("err = %q; want it to name the cause", err)
			}
			if tc.stopErr != nil && !errors.Is(err, tc.stopErr) {
				t.Errorf("err = %v; want it to carry the stop error too", err)
			}
			if got := rereg.calls.Load(); got < 3 {
				t.Errorf("re-registrations = %d; want at least 3", got)
			}
			if !spawn.stopped.Load() {
				t.Error("the spawn server was not stopped")
			}
		})
	}
}

// TestWaitForSignalAndStop_SignalIsACleanStop verifies a stop asked for by
// SIGTERM stops the daemon and returns no error.
func TestWaitForSignalAndStop_SignalIsACleanStop(t *testing.T) {
	// While this channel is registered SIGTERM cannot end the test binary,
	// whether or not waitForSignalAndStop is listening at that moment.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(guard) })

	spawn := &serveExitSpawnServer{}
	d := startServeExitDaemon(t, http.StatusOK, spawn, &serveExitReregisterer{})

	result := make(chan error, 1)
	go func() { result <- waitForSignalAndStop(d) }()

	limit := time.After(serveExitLimit)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-result:
			if err != nil {
				t.Errorf("err = %v; want nil after SIGTERM", err)
			}
			if !spawn.stopped.Load() {
				t.Error("the spawn server was not stopped")
			}
			return
		case <-tick.C:
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				t.Fatalf("kill: %v", err)
			}
		case <-limit:
			t.Fatal("fleet serve kept running after SIGTERM")
		}
	}
}
