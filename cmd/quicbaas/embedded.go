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
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// embeddedServer manages the lifecycle of an embedded QuicBaaS server for CLI use.
type embeddedServer struct {
	server   *server.Server
	service  service.QuicBaaS
	tempDir  string // removed on shutdown; "" when stateDir persists
	stateDir string // where the node keeps its data, WAL and objects
	started  atomic.Bool
	mu       sync.Mutex
}

// embeddedServerHolder holds the singleton embedded server for the CLI.
var embeddedServerHolder atomic.Pointer[embeddedServer]

// embeddedServerInitMu serializes creation of the embedded server singleton
// (getOrCreateEmbeddedServer) and its shutdown (shutdownEmbeddedServer), so
// concurrent first callers share one server and a shutdown never races an
// in-flight creation.
var embeddedServerInitMu sync.Mutex

// embeddedCLITrustDomain is the SPIFFE trust domain the CLI's own embedded node
// issues its platform-admin certificate under.
//
// A trust domain is REQUIRED of any node that has a CA — first-boot fails closed
// without one and the boot is refused (go-quicbaas#57) — and EmbeddedConfig keeps
// TLS on precisely so that certificate is issued. Declaring one here does not
// synthesize a deployment identifier, which is forbidden because configuring a
// real trust domain later would silently invalidate every certificate issued
// under the guessed one. Nothing can be invalidated here: this node lives in a
// throwaway os.MkdirTemp directory that is removed on shutdown, binds no
// listener, and its admin credential is never presented to anything.
//
// `.invalid` is reserved by RFC 2606, so the value cannot collide with a real
// deployment's trust domain or resolve anywhere.
const embeddedCLITrustDomain = "cli.embedded.quicbaas.invalid"

// EmbeddedServerFailedError is returned when the embedded server fails to start.
type EmbeddedServerFailedError struct {
	Reason string
}

// Error implements the error interface.
func (e *EmbeddedServerFailedError) Error() string {
	return "embedded server failed: " + e.Reason
}

// EmbeddedPortError is returned when the listener address cannot be resolved to a TCP address.
type EmbeddedPortError struct{}

// Error implements the error interface.
func (e *EmbeddedPortError) Error() string {
	return "listener address is not a TCP address"
}

// embeddedServerConfig returns the configuration the CLI's in-process server
// boots with, its data and WAL under tempDir.
//
// It reserves no port. The server runs in standalone mode, where the qrdb node
// is built without a Raft host and binds no listener at all, so a Raft address
// here would never be bound. The CLI used to pick one anyway -- by listening on
// ":0" and closing the listener -- which left a release-then-rebind window for
// a port nothing then used.
func embeddedServerConfig(tempDir string) *config.Config {
	cfg := config.EmbeddedConfig()
	cfg.Storage.DataDir = filepath.Join(tempDir, "data")
	cfg.Storage.WALDir = filepath.Join(tempDir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Logging.Level = "error" // Reduce noise
	cfg.Server.Embedded = true
	// Without this the node has a CA and no trust domain, so first-boot cannot
	// issue a usable admin certificate and refuses the boot — see
	// embeddedCLITrustDomain.
	cfg.IAM.SPIFFETrustDomain = embeddedCLITrustDomain
	// The object verbs run on this node too. With object storage off the
	// server skips the catalog manager and the embedded handler answers every
	// object verb with service-not-configured. Enabled with no backend, the
	// server creates one memory backend as the primary; the object verbs
	// replace it with a store kept under the data directory
	// (persistEmbeddedObjectStorage), so an object outlives the invocation
	// that put it.
	cfg.ObjectStorage.Enabled = true
	return cfg
}

// ErrEmbeddedServerNotStarted is returned when operations are attempted before the server starts.
var ErrEmbeddedServerNotStarted = errors.New(errors.ErrInternal, "getEmbeddedService",
	"embedded server not started")

// getOrCreateEmbeddedServer returns the singleton embedded server, creating it if needed.
func getOrCreateEmbeddedServer() (*embeddedServer, error) {
	// Fast path: check if server already exists
	if srv := embeddedServerHolder.Load(); srv != nil {
		return srv, nil
	}

	// Slow path: serialize creation. The process runs one embedded go-qrdb
	// node, so a second concurrent creation would be refused by the node
	// guard while the first is still starting; instead every concurrent
	// first caller waits here for the one creation and shares its result.
	embeddedServerInitMu.Lock()
	defer embeddedServerInitMu.Unlock()
	if srv := embeddedServerHolder.Load(); srv != nil {
		return srv, nil
	}

	srv, err := createEmbeddedServer()
	if err != nil {
		return nil, err
	}
	embeddedServerHolder.Store(srv)
	return srv, nil
}

// createEmbeddedServer creates and starts a new embedded QuicBaaS server.
// embeddedStateDir is the directory the next embedded node keeps its data,
// WAL and objects in, kept across CLI invocations. Empty means a throwaway
// temporary directory removed on shutdown. Guarded by embeddedServerInitMu.
var embeddedStateDir string

// setEmbeddedStateDir sets the directory the next embedded node keeps its
// state in ("" for a throwaway one). A node already running keeps its own.
func setEmbeddedStateDir(dir string) {
	embeddedServerInitMu.Lock()
	defer embeddedServerInitMu.Unlock()
	embeddedStateDir = dir
}

// persistEmbeddedObjectStorage gives the embedded node an object store that
// outlives it: a local backend under stateDir/objects as the primary, beside
// the catalog the node keeps in stateDir/data. Without it the node would
// create a memory backend and an object put by one invocation would be gone
// in the next.
func persistEmbeddedObjectStorage(cfg *config.Config, stateDir string) {
	cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{
		"primary": {
			Type:        "local",
			Config:      map[string]string{"path": filepath.Join(stateDir, "objects")},
			Description: "embedded CLI object store",
		},
	}
	cfg.ObjectStorage.PrimaryBackend = "primary"
}

// removeEmbeddedTempDir removes a throwaway node directory; "" (a persistent
// state directory) is left alone.
func removeEmbeddedTempDir(dir string) {
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func createEmbeddedServer() (*embeddedServer, error) {
	// The node keeps its state in embeddedStateDir when a verb asked for
	// state that outlives the process (see setEmbeddedStateDir), else in a
	// throwaway temporary directory removed on shutdown.
	stateDir := embeddedStateDir
	var tempDir string
	if stateDir == "" {
		dir, err := os.MkdirTemp("", "quicbaas-cli-embedded-*")
		if err != nil {
			return nil, &EmbeddedServerFailedError{Reason: "failed to create temp dir: " + err.Error()}
		}
		tempDir, stateDir = dir, dir
	} else if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, &EmbeddedServerFailedError{Reason: "failed to create state dir " + stateDir + ": " + err.Error()}
	}

	cfg := embeddedServerConfig(stateDir)
	if tempDir == "" {
		persistEmbeddedObjectStorage(cfg, stateDir)
	}

	// Create server
	srv, err := server.NewServer(cfg)
	if err != nil {
		removeEmbeddedTempDir(tempDir)
		return nil, &EmbeddedServerFailedError{Reason: "failed to create server: " + err.Error()}
	}

	// Start server. A failed Start does not unwind itself (see
	// server.Server.Start), so the partial start is released here exactly as
	// the ready-timeout and nil-service paths below do — and before the temp
	// dir is removed, so no store is still open over the files being deleted.
	if err := srv.Start(); err != nil {
		srv.Shutdown(context.Background())
		removeEmbeddedTempDir(tempDir)
		return nil, &EmbeddedServerFailedError{Reason: "failed to start server: " + err.Error()}
	}

	// Wait for server to be ready with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ready := make(chan struct{})
	go func() {
		for {
			if srv.IsStarted() {
				close(ready)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()

	select {
	case <-ready:
		// Server is ready
	case <-ctx.Done():
		srv.Shutdown(context.Background())
		removeEmbeddedTempDir(tempDir)
		return nil, &EmbeddedServerFailedError{Reason: "server startup timed out"}
	}

	// Wait for Raft leader election (single-node becomes leader quickly)
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		srv.Shutdown(context.Background())
		removeEmbeddedTempDir(tempDir)
		return nil, &EmbeddedServerFailedError{Reason: "server startup timed out waiting for leader election"}
	}

	// Get the service
	svc := srv.Service()
	if svc == nil {
		srv.Shutdown(context.Background())
		removeEmbeddedTempDir(tempDir)
		return nil, &EmbeddedServerFailedError{Reason: "service is nil after server start"}
	}

	es := &embeddedServer{
		server:   srv,
		service:  svc,
		tempDir:  tempDir,
		stateDir: stateDir,
	}
	es.started.Store(true)

	return es, nil
}

// getEmbeddedService returns the service from the embedded server.
func getEmbeddedService() (service.QuicBaaS, error) {
	srv, err := getOrCreateEmbeddedServer()
	if err != nil {
		return nil, err
	}
	return srv.service, nil
}

// shutdown shuts down the embedded server and cleans up resources.
func (es *embeddedServer) shutdown() error {
	es.mu.Lock()
	defer es.mu.Unlock()

	if !es.started.Load() {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var firstErr error

	if es.server != nil {
		if err := es.server.Shutdown(ctx); err != nil {
			firstErr = errors.Wrapf(err, errors.ErrInternal, "shutdown", "failed to shutdown embedded server")
		}
	}

	if es.tempDir != "" {
		if err := os.RemoveAll(es.tempDir); err != nil && firstErr == nil {
			firstErr = errors.Wrapf(err, errors.ErrInternal, "shutdown", "failed to remove temp dir")
		}
	}

	es.started.Store(false)
	return firstErr
}

// shutdownEmbeddedServer shuts down the global embedded server if running.
func shutdownEmbeddedServer() error {
	embeddedServerInitMu.Lock()
	defer embeddedServerInitMu.Unlock()
	srv := embeddedServerHolder.Swap(nil)
	if srv == nil {
		return nil
	}
	return srv.shutdown()
}
