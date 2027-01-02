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

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// startEmbeddedServerWithDEKKeyDir starts the process's embedded server with
// a DEK key directory holding a 32-byte random key file for each tenant, so
// the node's software key-wrap provider can serve those tenants' keyrings.
// getOrCreateEmbeddedServer then returns this server.
func startEmbeddedServerWithDEKKeyDir(t *testing.T, tenants ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, tenant := range tenants {
		key := make([]byte, 32)
		_, err := rand.Read(key)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, tenant), key, 0o600))
	}
	require.NoError(t, shutdownEmbeddedServer())

	embeddedServerInitMu.Lock()
	defer embeddedServerInitMu.Unlock()
	es, err := createEmbeddedServerWith(func(cfg *config.Config) {
		cfg.Storage.DEKKeyDir = dir
	})
	require.NoError(t, err)
	embeddedServerHolder.Store(es)
}

// TestEmbeddedQRDBWiringError verifies the typed error formats correctly
// in both wrapped and unwrapped forms so callers (and users) see a
// consistent diagnostic when the wiring helper cannot assemble the
// QRDBEmbeddedServicers payload.
func TestEmbeddedQRDBWiringError(t *testing.T) {
	t.Run("formats with only stage when cause is nil", func(t *testing.T) {
		err := &EmbeddedQRDBWiringError{Stage: "shard transport"}
		assert.Equal(t, "embedded qrdb wiring: shard transport unavailable", err.Error())
		assert.Nil(t, err.Unwrap())
	})

	t.Run("formats with stage and cause when cause is non-nil", func(t *testing.T) {
		cause := errors.New("disk on fire")
		err := &EmbeddedQRDBWiringError{Stage: "store materialisation", Cause: cause}
		assert.Equal(t, "embedded qrdb wiring: store materialisation: disk on fire", err.Error())
		assert.Same(t, cause, err.Unwrap())
	})
}

// TestBuildEmbeddedQRDBServicers_NilServer verifies the early-return guard
// rejects a nil embedded server pointer with a wiring error rather than
// dereferencing through to a panic.
func TestBuildEmbeddedQRDBServicers_NilServer(t *testing.T) {
	_, err := buildEmbeddedQRDBServicers(nil)
	require.Error(t, err)
	var wireErr *EmbeddedQRDBWiringError
	require.True(t, errors.As(err, &wireErr))
	assert.Equal(t, "embedded server", wireErr.Stage)
}

// TestBuildEmbeddedQRDBServicers_NilInnerServer verifies the early-return
// guard rejects an embedded server whose inner *server.Server is nil. This
// arises when the embedded server struct has been allocated but startup
// failed before the inner *server.Server was assigned.
func TestBuildEmbeddedQRDBServicers_NilInnerServer(t *testing.T) {
	_, err := buildEmbeddedQRDBServicers(&embeddedServer{})
	require.Error(t, err)
	var wireErr *EmbeddedQRDBWiringError
	require.True(t, errors.As(err, &wireErr))
	assert.Equal(t, "embedded server", wireErr.Stage)
}

// TestEmbeddedQRDBOption_NilServer verifies the user-facing option helper
// surfaces wiring errors through a wrapped error rather than panicking
// or silently returning a no-op option.
func TestEmbeddedQRDBOption_NilServer(t *testing.T) {
	opt, err := embeddedQRDBOption(nil)
	require.Error(t, err)
	assert.Nil(t, opt)
}

// TestBuildEmbeddedQRDBServicers_EndToEnd starts a real embedded server,
// builds the QRDBEmbeddedServicers, and validates that:
//
//  1. KV and Admin are populated and non-nil (required by WithEmbeddedQRDB).
//  2. The bootstrap ceremony services are populated when the embedded server
//     successfully wires them (the typical case for first-boot).
//  3. The returned KV adapter sees the same in-process store the QuicBaaS
//     facade does — locking in the architectural contract that the qrdb
//     sub-client and the QuicBaaS facade share one in-process backing store
//     in embedded mode.
//
// This test creates a real embedded server, which makes it heavier than a
// pure unit test, but it exercises the full wiring path the CLI takes when
// a user invokes any command with `--transport=embedded`. Without this
// test, the wiring path is only exercised in integration tests.
func TestBuildEmbeddedQRDBServicers_EndToEnd(t *testing.T) {
	startEmbeddedServerWithDEKKeyDir(t, qrdbsdk.SystemTenantID)
	es, err := getOrCreateEmbeddedServer()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = shutdownEmbeddedServer()
	})

	servicers, err := buildEmbeddedQRDBServicers(es)
	require.NoError(t, err)
	require.NotNil(t, servicers.KV, "WithEmbeddedQRDB requires non-nil KV")
	require.NotNil(t, servicers.Admin, "WithEmbeddedQRDB requires non-nil Admin")
	require.NotNil(t, servicers.Data, "QRDBData() needs the node's own client")
	data, ok := servicers.Data.(*nodeDataService)
	require.True(t, ok, "servicers.Data is %T, want *nodeDataService", servicers.Data)
	assert.Same(t, es.server.GetQRDBNodeClient(), data.collections, "collections go through the node's own client")
	assert.NotSame(t, es.server.GetQRDBNodeClient(), data.data, "KV and friends go through the data registry, not the node's client")

	// Isolation probes on the real node: the node's client must refuse an
	// absent database and an unknown tenant.
	ctx := context.Background()
	_, err = servicers.Data.Collections().ListCollections(ctx, "row1652-no-such-db")
	assert.Error(t, err, "an absent database must be refused")
	_, err = servicers.Data.Collections().ListCollections(qrdbsdk.ContextWithTenant(ctx, "row1652-no-such-tenant"), "row1652db")
	assert.Error(t, err, "an unknown tenant must be refused")

	// A KV write through QRDBData() lands in the data registry's default
	// database, the keyspace the network data RPCs read.
	require.NoError(t, servicers.Data.KV().Put(ctx, "row1652/cli", []byte("v")))
	dc, err := es.server.QRDBDataClient()
	require.NoError(t, err)
	got, err := dc.KV().Get(ctx, "row1652/cli")
	require.NoError(t, err)
	assert.Equal(t, "v", string(got))
	require.NotNil(t, servicers.DEK, "Security().TenantDEK() needs the node's go-qrdb DEK keyring")
	// The empty tenant is the caller's own: the system tenant in-process.
	dekStatus, err := servicers.DEK.Status(ctx, "")
	require.NoError(t, err, "DEK must be served by the node's keyring")
	nodeSvc := es.server.GetQRDBDEKServicer()
	require.NotNil(t, nodeSvc)
	nodeStatus, err := nodeSvc.Status(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, nodeStatus.Current, dekStatus.Current,
		"DEK must report the node's own keyring")

	// The bootstrap ceremony services should be wired on a healthy first
	// boot. If they are not, the CLI's first-boot SDK path falls back to
	// NotSupported errors, which is the regression we are guarding against.
	ceremonyStack := es.server.GetCeremonyServices()
	if ceremonyStack != nil {
		assert.NotNil(t, servicers.Ceremony, "ceremony should be wired when bootstrap stack is available")
		assert.NotNil(t, servicers.Credential, "credential should be wired when bootstrap stack is available")
	}
	assert.Equal(t, es.server.GetQRDBEmbeddingServicer() != nil, servicers.Embedding != nil,
		"the embedding servicer is wired exactly when the node serves one")
	assert.Equal(t, es.server.GetQRDBRAGServicer() != nil, servicers.RAG != nil,
		"the go-qrdb RAG servicer is wired exactly when the node serves one")

	// The rebalance service and membership's lease, watch and MVCC services
	// are the node's own, so QRDBRebalance and QRDBMembership work over the
	// embedded transport.
	assert.Equal(t, es.server.GetQRDBRebalanceServicer(), servicers.Rebalance, "rebalance")
	assert.Equal(t, es.server.GetQRDBLeaseServicer(), servicers.Lease, "lease")
	assert.Equal(t, es.server.GetQRDBWatchServicer(), servicers.Watch, "watch")
	assert.Equal(t, es.server.GetQRDBMVCCServicer(), servicers.MVCC, "MVCC")
	if es.server.GetQRDBRebalanceServicer() != nil {
		assert.NotNil(t, servicers.Rebalance, "an unsealed node serves rebalance")
	}
}

// TestEmbeddedQRDBOption_EndToEnd verifies the SDK option helper returns a
// usable option value when the embedded server is healthy. The option's
// Apply path is exercised indirectly through createSDKClient in the
// existing CLI client tests.
func TestEmbeddedQRDBOption_EndToEnd(t *testing.T) {
	es, err := getOrCreateEmbeddedServer()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = shutdownEmbeddedServer()
	})

	opt, err := embeddedQRDBOption(es)
	require.NoError(t, err)
	require.NotNil(t, opt)
}

func TestNodeDataService_DeclaresTenantResolution(t *testing.T) {
	var data any = &nodeDataService{}
	_, ok := data.(quicbaas.QRDBTenantResolvingData)
	assert.True(t, ok, "nodeDataService does not declare that it resolves the tenant per call")
}

// TestEmbeddedQRDBOption_TenantDEKServedByNodeKeyring proves the embedded
// composition serves Security().TenantDEK() from the node's go-qrdb keyring:
// a rotation adds a version and the next status reports it as current.
func TestEmbeddedQRDBOption_TenantDEKServedByNodeKeyring(t *testing.T) {
	startEmbeddedServerWithDEKKeyDir(t, qrdbsdk.SystemTenantID)
	es, err := getOrCreateEmbeddedServer()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = shutdownEmbeddedServer()
	})

	opt, err := embeddedQRDBOption(es)
	require.NoError(t, err)
	client, err := quicbaas.NewClient("embedded", quicbaas.WithEmbedded(testutil.NewMockQuicBaaS()), opt)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	keyring, err := client.Security().TenantDEK()
	require.NoError(t, err)

	ctx := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	before, err := keyring.TenantDEKStatus(ctx, &quicbaas.QRDBTenantDEKRequest{})
	require.NoError(t, err)

	rotated, err := keyring.TenantDEKRotate(ctx, &quicbaas.QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, before.CurrentVersion+1, rotated.CurrentVersion, "rotate adds a version and makes it current")

	after, err := keyring.TenantDEKStatus(ctx, &quicbaas.QRDBTenantDEKRequest{})
	require.NoError(t, err)
	assert.Equal(t, rotated.CurrentVersion, after.CurrentVersion)
	assert.Equal(t, rotated.TenantID, after.TenantID)
}
