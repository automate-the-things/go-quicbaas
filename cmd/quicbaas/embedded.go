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
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// embeddedDataDirEnv names a directory the CLI's embedded node keeps its
// store in across invocations. An explicit --data-dir takes precedence and is
// kept alike. With neither, the object verbs keep their store under
// <storage.data_dir>/embedded (embeddedObjectStateDir), and any other verb
// boots a throwaway node in a temporary directory removed at exit, so nothing
// it writes is there for the next. A named directory is created if missing and
// never removed, so a put in one invocation is read by a get in the next.
const embeddedDataDirEnv = "QUICBAAS_EMBEDDED_DATA_DIR"

// embeddedDataDir returns the directory the embedded node stores its data in
// and whether shutdown removes it. The store is the first that is set of the
// --data-dir flag on the command line, embeddedDataDirEnv and, for the object
// verbs only, embeddedStateDir; it is claimed (claimEmbeddedDataDir) and kept.
// storage.data_dir itself, from a config file or the environment, is a
// server's store, never the CLI's: only the object verbs' own directory below
// it is used. With none of the three the store is temporary. The caller holds
// embeddedServerInitMu, which guards embeddedStateDir and the store's lock.
func embeddedDataDir() (dir string, removeOnExit bool, err error) {
	flagDir := ""
	if f := rootCmd.PersistentFlags().Lookup("data-dir"); f != nil && f.Changed {
		flagDir = f.Value.String()
	}
	return embeddedDataDirFrom(flagDir)
}

// embeddedDataDirFrom is embeddedDataDir with the --data-dir the command
// line set (empty when it set none).
func embeddedDataDirFrom(flagDir string) (dir string, removeOnExit bool, err error) {
	for _, named := range []string{flagDir, os.Getenv(embeddedDataDirEnv), embeddedStateDir} {
		if named == "" {
			continue
		}
		if err := claimEmbeddedDataDir(named); err != nil {
			return "", false, err
		}
		return named, false, nil
	}
	dir, err = os.MkdirTemp("", "quicbaas-cli-embedded-*")
	if err != nil {
		return "", false, err
	}
	return dir, true, nil
}

// embeddedDataDirMarker names the file that marks a directory as the embedded
// CLI's store, holds the trust domain its node was issued under, and carries
// the lock one invocation holds while it uses the store.
const embeddedDataDirMarker = ".quicbaas-embedded-cli"

// embeddedDataDirLock is the marker file whose exclusive lock the running
// invocation holds; guarded by embeddedServerInitMu, released at shutdown.
var embeddedDataDirLock *os.File

// EmbeddedDataDirRefusedError reports a directory the embedded CLI will not
// keep its store in.
type EmbeddedDataDirRefusedError struct {
	Dir    string
	Reason string
	Cause  error
}

// Error implements the error interface.
func (e *EmbeddedDataDirRefusedError) Error() string {
	msg := "embedded CLI data directory " + e.Dir + " refused: " + e.Reason
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the cause.
func (e *EmbeddedDataDirRefusedError) Unwrap() error { return e.Cause }

// claimEmbeddedDataDir makes dir the embedded CLI's store, or refuses it. The
// directory holds the node's CA, admin credential and KMS keys, so it is
// created with mode 0700 if missing. One that belongs to another user, or whose
// mode is not exactly 0700, be it open to group or others or, as a umask can
// leave a new one, closed to its owner, is refused before anything in it is
// read or written: the mode is the owner's to change, never the CLI's, and the
// refusal names the command. A non-empty directory without the marker holds
// some other store (a server's, say) and is refused; one whose marker names
// another trust domain is refused; and one another invocation is using (its
// marker locked) is refused.
//
// Every step acts on the directory opened here and on the marker's one
// descriptor, so the directory whose mode is checked is the one that is used,
// and the marker that is checked is the one that is locked.
func claimEmbeddedDataDir(dir string) error {
	refuse := func(reason string, cause error) error {
		return &EmbeddedDataDirRefusedError{Dir: dir, Reason: reason, Cause: cause}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return refuse("create", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return refuse("open", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(".")
	if err != nil {
		return refuse("read", err)
	}
	if reason := embeddedDirUnsafe(info); reason != "" {
		return refuse(reason, nil)
	}
	if mode := info.Mode().Perm(); mode != 0o700 {
		why := "its owner cannot use it"
		if mode&0o077 != 0 {
			why = "group or others can reach it"
		}
		// The command can be pasted whatever the path holds: single quotes
		// for the shell, and no leading dash chmod would read as an option.
		path := dir
		if strings.HasPrefix(path, "-") {
			path = "./" + path
		}
		quoted := "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
		return refuse(fmt.Sprintf("its mode is %04o, so %s; run: chmod 700 %s", mode, why, quoted), nil)
	}
	f, reason, err := openEmbeddedMarker(root)
	if reason != "" {
		return refuse(reason, err)
	}
	if reason, err := claimEmbeddedMarker(root, f); reason != "" {
		_ = f.Close()
		return refuse(reason, err)
	}
	// The node opens its store by name, so the name must still lead here.
	if named, err := os.Stat(dir); err != nil || !os.SameFile(named, info) {
		_ = f.Close()
		return refuse("it was replaced while it was claimed", err)
	}
	releaseEmbeddedDataDir()
	embeddedDataDirLock = f
	return nil
}

// openEmbeddedMarker opens the marker in root, creating it when root is empty.
// An existing marker is opened only when it is a regular file, never through a
// link, and is never truncated. A non-empty reason says why it was not opened.
func openEmbeddedMarker(root *os.Root) (f *os.File, reason string, err error) {
	_, err = root.Lstat(embeddedDataDirMarker)
	if os.IsNotExist(err) {
		others, readErr := embeddedDirHoldsOthers(root)
		if readErr != nil {
			return nil, "read", readErr
		}
		if others {
			return nil, embeddedDirForeign, nil
		}
		f, err = root.OpenFile(embeddedDataDirMarker, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, "", nil
		}
		if !os.IsExist(err) {
			return nil, "mark", err
		}
		// Another invocation created it first; the lock decides between them.
	}
	entry, err := root.Lstat(embeddedDataDirMarker)
	if err != nil {
		return nil, "read marker", err
	}
	if !entry.Mode().IsRegular() {
		return nil, "its marker " + embeddedDataDirMarker + " is not a regular file", nil
	}
	f, err = root.OpenFile(embeddedDataDirMarker, os.O_RDWR, 0)
	if err != nil {
		return nil, "open marker", err
	}
	return f, "", nil
}

// claimEmbeddedMarker locks the open marker f, then checks its content through
// f, writing the trust domain into one that was just created. A non-empty
// reason says why the store is refused.
func claimEmbeddedMarker(root *os.Root, f *os.File) (reason string, err error) {
	if err := lockEmbeddedMarker(f); err != nil {
		return "another invocation is using it", err
	}
	opened, err := f.Stat()
	if err != nil {
		return "read marker", err
	}
	if entry, err := root.Lstat(embeddedDataDirMarker); err != nil || !os.SameFile(entry, opened) {
		return "its marker was replaced while it was claimed", err
	}
	content, err := io.ReadAll(io.LimitReader(f, embeddedMarkerReadLimit))
	if err != nil {
		return "read marker", err
	}
	switch string(content) {
	case embeddedCLITrustDomain:
		return "", nil
	case "":
		// Just created, or by an invocation that ended before it wrote.
		others, err := embeddedDirHoldsOthers(root)
		if err != nil {
			return "read", err
		}
		if others {
			return embeddedDirForeign, nil
		}
		if _, err := f.WriteAt([]byte(embeddedCLITrustDomain), 0); err != nil {
			return "mark", err
		}
		return "", nil
	default:
		return "its store was issued under trust domain " + strconv.Quote(string(content)), nil
	}
}

// embeddedDirForeign is the reason a directory with other data is refused.
const embeddedDirForeign = "it holds data that is not an embedded CLI store"

// embeddedMarkerReadLimit bounds what is read of a marker: the longest domain
// name, and more than embeddedCLITrustDomain.
const embeddedMarkerReadLimit = 256

// embeddedDirHoldsOthers reports whether root holds anything but the marker.
func embeddedDirHoldsOthers(root *os.Root) (bool, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != embeddedDataDirMarker {
			return true, nil
		}
	}
	return false, nil
}

// releaseEmbeddedDataDir drops the running invocation's store lock.
func releaseEmbeddedDataDir() {
	if embeddedDataDirLock != nil {
		_ = embeddedDataDirLock.Close()
		embeddedDataDirLock = nil
	}
}

// embeddedServer manages the lifecycle of an embedded QuicBaaS server for CLI use.
type embeddedServer struct {
	server  *server.Server
	service service.QuicBaaS
	// tempDir is removed at shutdown; empty for a persistent store.
	tempDir string
	started atomic.Bool
	mu      sync.Mutex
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
// under the guessed one. Nothing can be invalidated here: the value is fixed, so
// a persistent store (embeddedDataDir) reboots under the domain it was issued
// under, which its marker records; a directory holding any other store, or one
// issued under another domain, is refused (claimEmbeddedDataDir), so a real
// deployment's store is never booted under this domain; the node binds no listener, and its admin credential is never
// presented to anything.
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
	// server creates one memory backend as the primary; a persistent store
	// replaces it with one kept under the data directory
	// (persistEmbeddedObjectStorage), so an object outlives the invocation
	// that put it.
	cfg.ObjectStorage.Enabled = true
	// KMS on: the services that sign with a tenant key (policy documents)
	// answer Unavailable on a node without one. Its keys live under the data
	// directory, so a persistent store (embeddedDataDirEnv) keeps them.
	cfg.KMS.Enabled = true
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

// embeddedStateDir is the store the next embedded node uses when the
// invocation names none: neither --data-dir nor embeddedDataDirEnv
// (embeddedDataDir). The object verbs set it; empty, as for every other verb,
// the store is temporary. Guarded by embeddedServerInitMu, which
// getOrCreateEmbeddedServer holds while the node is created.
var embeddedStateDir string

// setEmbeddedStateDir sets the store the next embedded node uses when neither
// --data-dir nor embeddedDataDirEnv names one ("" for a temporary one). A node
// already running keeps its own.
func setEmbeddedStateDir(dir string) {
	embeddedServerInitMu.Lock()
	defer embeddedServerInitMu.Unlock()
	embeddedStateDir = dir
}

// embeddedObjectStoreKey is the KMS key that encrypts the objects of a
// persistent embedded store. Objects already stored name it, so it must not
// change.
const embeddedObjectStoreKey = "embedded-object-store"

// persistEmbeddedObjectStorage gives the embedded node an object store that
// outlives it: a local backend under dataDir/objects as the primary, beside
// the catalog the node keeps in dataDir/data. Every persistent store gets it,
// whichever verb starts the node. Without it the node would create a memory
// backend and an object put by one invocation would be gone in the next.
//
// The objects are encrypted with a key the node's KMS keeps, like the store,
// under the data directory.
func persistEmbeddedObjectStorage(cfg *config.Config, dataDir string) {
	primary := &config.StorageBackendConfig{
		Type:        "local",
		Config:      map[string]string{"path": filepath.Join(dataDir, "objects")},
		Description: "embedded CLI object store",
	}
	primary.SetEncryptionKey(embeddedObjectStoreKey)
	cfg.ObjectStorage.Backends = map[string]*config.StorageBackendConfig{"primary": primary}
	cfg.ObjectStorage.PrimaryBackend = "primary"
}

// createEmbeddedServer creates and starts a new embedded QuicBaaS server.
func createEmbeddedServer() (*embeddedServer, error) {
	dataDir, removeOnExit, err := embeddedDataDir()
	if err != nil {
		return nil, &EmbeddedServerFailedError{Reason: "failed to create data dir: " + err.Error()}
	}
	// tempDir is what a failed start and shutdown remove: never a persistent
	// store.
	tempDir := ""
	if removeOnExit {
		tempDir = dataDir
	}
	cleanup := func() {
		releaseEmbeddedDataDir()
		if tempDir != "" {
			os.RemoveAll(tempDir)
		}
	}

	cfg := embeddedServerConfig(dataDir)
	if !removeOnExit {
		persistEmbeddedObjectStorage(cfg, dataDir)
	}

	// Create server
	srv, err := server.NewServer(cfg)
	if err != nil {
		cleanup()
		return nil, &EmbeddedServerFailedError{Reason: "failed to create server: " + err.Error()}
	}

	// Start server. A failed Start does not unwind itself (see
	// server.Server.Start), so the partial start is released here exactly as
	// the ready-timeout and nil-service paths below do — and before the temp
	// dir is removed, so no store is still open over the files being deleted.
	if err := srv.Start(); err != nil {
		srv.Shutdown(context.Background())
		cleanup()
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
		cleanup()
		return nil, &EmbeddedServerFailedError{Reason: "server startup timed out"}
	}

	// Wait for Raft leader election (single-node becomes leader quickly)
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		srv.Shutdown(context.Background())
		cleanup()
		return nil, &EmbeddedServerFailedError{Reason: "server startup timed out waiting for leader election"}
	}

	// Get the service
	svc := srv.Service()
	if svc == nil {
		srv.Shutdown(context.Background())
		cleanup()
		return nil, &EmbeddedServerFailedError{Reason: "service is nil after server start"}
	}

	es := &embeddedServer{
		server:  srv,
		service: svc,
		tempDir: tempDir,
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

	releaseEmbeddedDataDir()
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
