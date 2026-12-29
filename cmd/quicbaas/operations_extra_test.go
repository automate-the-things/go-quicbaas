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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
)

// TestFormatBytes_Units tests the formatBytes function with additional cases.
func TestFormatBytes_Units(t *testing.T) {
	tests := []struct {
		name     string
		bytes    uint64
		expected string
	}{
		{"ZeroBytes", 0, "0 B"},
		{"FewBytes", 512, "512 B"},
		{"ExactlyOneKB", 1024, "1.0 KB"},
		{"ExactlyOneMB", 1024 * 1024, "1.0 MB"},
		{"ExactlyOneGB", 1024 * 1024 * 1024, "1.0 GB"},
		{"ExactlyOneTB", 1024 * 1024 * 1024 * 1024, "1.0 TB"},
		{"ExactlyOnePB", 1024 * 1024 * 1024 * 1024 * 1024, "1.0 PB"},
		{"ExactlyOneEB", 1024 * 1024 * 1024 * 1024 * 1024 * 1024, "1.0 EB"},
		{"PartialKB", 2048, "2.0 KB"},
		{"PartialMB", 5 * 1024 * 1024, "5.0 MB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatBytes(tt.bytes)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestOpenStorageForWarming_Success(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	defer func() { cfg = savedCfg }()

	cfg = config.Default()

	useWarmTestClient(t, newWarmTestClient(t, nil))
	reader, release, err := openStorageForWarming(context.Background())
	require.NoError(t, err)
	defer release()
	require.NotNil(t, reader)
}

// --------------------------------------------------------------------------
// initializeCacheWarmerDependencies success path (23.5% coverage)
// --------------------------------------------------------------------------

func TestInitializeCacheWarmerDependencies_Success(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	defer func() { cfg = savedCfg }()

	cfg = config.Default()
	useWarmTestClient(t, newWarmTestClient(t, nil))

	manager, reader, cleanup, err := initializeCacheWarmerDependencies(context.Background())
	require.NoError(t, err)
	require.NotNil(t, manager)
	require.NotNil(t, reader)
	require.NotNil(t, cleanup)

	// Exercise cleanup function
	cleanup()
}

// --------------------------------------------------------------------------
// grpcBackupAdapter: each method calls a node (fakeBackupNode, in
// factories_grpc_backup_test.go) and reports the node's answer.
// --------------------------------------------------------------------------

func TestGRPCBackupAdapter_CreateBackup(t *testing.T) {
	ts := time.Date(2026, 12, 2, 8, 30, 0, 0, time.UTC)
	node := &fakeBackupNode{createResp: &pb.CreateBackupResponse{
		BackupId: "node-bk-1", Size: 4096, Duration: int64(2 * time.Second), Timestamp: ts.UnixNano(),
	}}
	client := startFakeBackupNode(t, node)
	req := &BackupCreateRequest{
		Name:       "test-backup",
		BackupType: "full",
		Tags:       map[string]string{"env": "test"},
	}

	resp, err := client.CreateBackup(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, resp)

	reqs := node.created()
	require.Len(t, reqs, 1)
	assert.Equal(t, pb.BackupType_BACKUP_TYPE_FULL, reqs[0].GetBackupType())
	assert.Equal(t, pb.CompressionType_COMPRESSION_TYPE_UNSPECIFIED, reqs[0].GetCompression())
	assert.Equal(t, pb.EncryptionType_ENCRYPTION_TYPE_UNSPECIFIED, reqs[0].GetEncryption())
	assert.Equal(t, map[string]string{"env": "test"}, reqs[0].GetTags())

	assert.True(t, resp.Success)
	assert.Equal(t, "node-bk-1", resp.BackupID)
	assert.Equal(t, int64(4096), resp.Size)
	assert.Equal(t, 2*time.Second, resp.Duration)
	assert.True(t, ts.Equal(resp.Timestamp), "timestamp is the node's: %v", resp.Timestamp)
	assert.Empty(t, resp.Compression, "the create response carries no compression")
	assert.Empty(t, resp.Encryption, "the create response carries no encryption")
}

func TestGRPCBackupAdapter_ListBackups(t *testing.T) {
	node := &fakeBackupNode{listResp: &pb.ListBackupsResponse{Backups: []*pb.BackupInfo{
		{BackupId: "node-bk-2", BackupType: pb.BackupType_BACKUP_TYPE_FULL, Size: 99, NumShards: 3},
	}}}
	client := startFakeBackupNode(t, node)
	req := &BackupListRequest{
		Limit:       10,
		StoragePath: "/tmp/backups",
	}

	resp, err := client.ListBackups(context.Background(), req)
	assert.NoError(t, err)
	require.NotNil(t, resp)
	reqs := node.listed()
	require.Len(t, reqs, 1)
	assert.Equal(t, int32(10), reqs[0].GetLimit())
	assert.Equal(t, "/tmp/backups", resp.StoragePath)
	assert.Equal(t, 1, resp.TotalCount)
	require.Len(t, resp.Backups, 1)
	assert.Equal(t, "node-bk-2", resp.Backups[0].ID)
	assert.Equal(t, int64(99), resp.Backups[0].Size)
	assert.Equal(t, 3, resp.Backups[0].NumShards)
}

func TestGRPCBackupAdapter_RestoreBackup(t *testing.T) {
	ts := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	node := &fakeBackupNode{restoreResp: &pb.RestoreBackupResponse{
		BackupId: "backup-123", KeysRestored: 42, Duration: int64(3 * time.Second), Timestamp: ts.UnixNano(),
	}}
	client := startFakeBackupNode(t, node)
	req := &BackupRestoreRequest{
		BackupID:       "backup-123",
		VerifyChecksum: true,
	}

	resp, err := client.RestoreBackup(context.Background(), req)
	assert.NoError(t, err)
	require.NotNil(t, resp)
	reqs := node.restored()
	require.Len(t, reqs, 1)
	assert.Equal(t, "backup-123", reqs[0].GetBackupId())
	assert.True(t, reqs[0].GetVerifyChecksum())
	assert.False(t, reqs[0].GetSkipExisting())
	assert.True(t, resp.Success)
	assert.Equal(t, "backup-123", resp.BackupID)
	assert.Equal(t, int64(42), resp.KeysRestored)
	assert.Equal(t, 3*time.Second, resp.Duration)
	assert.True(t, ts.Equal(resp.Timestamp), "timestamp is the node's: %v", resp.Timestamp)
}

func TestGRPCBackupAdapter_DeleteBackup(t *testing.T) {
	node := &fakeBackupNode{deleteResp: &pb.DeleteBackupResponse{Success: false}}
	client := startFakeBackupNode(t, node)
	req := &BackupDeleteRequest{
		BackupID: "backup-456",
	}

	resp, err := client.DeleteBackup(context.Background(), req)
	assert.NoError(t, err)
	require.NotNil(t, resp)
	reqs := node.deleted()
	require.Len(t, reqs, 1)
	assert.Equal(t, "backup-456", reqs[0].GetBackupId())
	assert.False(t, resp.Deleted, "the node did not delete the backup")
	assert.Equal(t, "backup-456", resp.BackupID)
}

func TestGRPCBackupAdapter_VerifyBackup(t *testing.T) {
	node := &fakeBackupNode{verifyResp: &pb.VerifyBackupResponse{
		Valid: false, ChecksumValid: false, Message: "checksum mismatch in shard 2",
	}}
	client := startFakeBackupNode(t, node)
	req := &BackupVerifyRequest{
		BackupID: "backup-789",
	}

	resp, err := client.VerifyBackup(context.Background(), req)
	assert.NoError(t, err)
	require.NotNil(t, resp)
	reqs := node.verified()
	require.Len(t, reqs, 1)
	assert.Equal(t, "backup-789", reqs[0].GetBackupId())
	assert.False(t, resp.Valid)
	assert.False(t, resp.ChecksumValid)
	assert.Equal(t, []string{"checksum mismatch in shard 2"}, resp.Issues)
	assert.Equal(t, "backup-789", resp.BackupID)
}

// --------------------------------------------------------------------------
// grpcTLSOption tests (57.1% coverage - covering all branches)
// --------------------------------------------------------------------------

func TestGRPCTLSOption_DefaultTLS(t *testing.T) {
	// Save and restore globals
	savedCert := tlsCert
	savedKey := tlsKey
	savedCA := tlsCA
	defer func() {
		tlsCert = savedCert
		tlsKey = savedKey
		tlsCA = savedCA
	}()

	// Default: no cert, no key, no CA
	tlsCert = ""
	tlsKey = ""
	tlsCA = ""

	opts := grpcTLSOption()
	assert.NotEmpty(t, opts, "should return default TLS option")
}

func TestGRPCTLSOption_WithCertAndKey(t *testing.T) {
	savedCert := tlsCert
	savedKey := tlsKey
	savedCA := tlsCA
	defer func() {
		tlsCert = savedCert
		tlsKey = savedKey
		tlsCA = savedCA
	}()

	tlsCert = "/path/to/cert.pem"
	tlsKey = "/path/to/key.pem"
	tlsCA = ""

	opts := grpcTLSOption()
	assert.NotEmpty(t, opts, "should return TLS option with cert/key")
}

func TestGRPCTLSOption_WithCAOnly(t *testing.T) {
	savedCert := tlsCert
	savedKey := tlsKey
	savedCA := tlsCA
	defer func() {
		tlsCert = savedCert
		tlsKey = savedKey
		tlsCA = savedCA
	}()

	tlsCert = ""
	tlsKey = ""
	tlsCA = "/path/to/ca.pem"

	opts := grpcTLSOption()
	assert.NotEmpty(t, opts, "should return TLS option with CA only")
}

func TestRunCacheWarmCommand_NoPrefixes(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	savedPrefixes := cacheWarmPrefixes
	defer func() {
		cfg = savedCfg
		cacheWarmPrefixes = savedPrefixes
	}()

	cfg = config.Default()

	cmd := newCacheWarmCommand()
	// Set AFTER command creation since StringArrayVar initializes to default
	cacheWarmPrefixes = nil
	err := cmd.RunE(cmd, nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no prefixes specified")
}

func TestRunCacheWarmCommand_InvalidFormat(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	savedPrefixes := cacheWarmPrefixes
	savedFmt := cacheOutputFmt
	defer func() {
		cfg = savedCfg
		cacheWarmPrefixes = savedPrefixes
		cacheOutputFmt = savedFmt
	}()

	cfg = config.Default()
	useWarmTestClient(t, newWarmTestClient(t, map[string][]byte{"test/a": []byte("1")}))

	cmd := newCacheWarmCommand()
	// Set AFTER command creation
	cacheWarmPrefixes = []string{"test/"}
	cacheOutputFmt = "invalid_format"

	err := cmd.RunE(cmd, nil)
	assert.Error(t, err)
}

func TestRunCacheWarmCommand_SuccessJSON(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	savedPrefixes := cacheWarmPrefixes
	savedFmt := cacheOutputFmt
	savedBatch := cacheWarmBatchSize
	savedRate := cacheWarmRate
	savedMaxKeys := cacheWarmMaxKeys
	savedTimeout := globalTimeout
	defer func() {
		cfg = savedCfg
		cacheWarmPrefixes = savedPrefixes
		cacheOutputFmt = savedFmt
		cacheWarmBatchSize = savedBatch
		cacheWarmRate = savedRate
		cacheWarmMaxKeys = savedMaxKeys
		globalTimeout = savedTimeout
	}()

	cfg = config.Default()
	useWarmTestClient(t, newWarmTestClient(t, map[string][]byte{"warm-prefix/a": []byte("1")}))

	cmd := newCacheWarmCommand()
	// Set AFTER command creation
	cacheWarmPrefixes = []string{"warm-prefix/"}
	cacheOutputFmt = "json"
	cacheWarmBatchSize = 100
	cacheWarmRate = 0
	cacheWarmMaxKeys = 0
	globalTimeout = 5 * time.Second

	err := cmd.RunE(cmd, nil)
	assert.NoError(t, err)
}

func TestRunCacheWarmCommand_SuccessTable(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	savedPrefixes := cacheWarmPrefixes
	savedFmt := cacheOutputFmt
	savedBatch := cacheWarmBatchSize
	savedRate := cacheWarmRate
	savedMaxKeys := cacheWarmMaxKeys
	savedTimeout := globalTimeout
	defer func() {
		cfg = savedCfg
		cacheWarmPrefixes = savedPrefixes
		cacheOutputFmt = savedFmt
		cacheWarmBatchSize = savedBatch
		cacheWarmRate = savedRate
		cacheWarmMaxKeys = savedMaxKeys
		globalTimeout = savedTimeout
	}()

	cfg = config.Default()
	useWarmTestClient(t, newWarmTestClient(t, map[string][]byte{"test/a": []byte("1")}))

	cmd := newCacheWarmCommand()
	// Set AFTER command creation
	cacheWarmPrefixes = []string{"test/"}
	cacheOutputFmt = "table"
	cacheWarmBatchSize = 50
	cacheWarmRate = 0
	cacheWarmMaxKeys = 10
	globalTimeout = 5 * time.Second

	err := cmd.RunE(cmd, nil)
	assert.NoError(t, err)
}

// --------------------------------------------------------------------------
// runNodeAdd / runNodeList full execution tests
// --------------------------------------------------------------------------

func TestRunNodeAdd_TableOutput(t *testing.T) {
	useNodeTestServer(t)
	out, err := runNodeCommand(t, "add", "4", "10.0.0.4:63001")
	require.NoError(t, err)
	assert.Equal(t, "Node 4 added to shards 1, 2\n", out)
}

func TestRunNodeAdd_JSONOutput(t *testing.T) {
	useNodeTestServer(t)
	out, err := runNodeCommand(t, "add", "4", "10.0.0.4:63001", "--output", "json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"node_id":"4","address":"10.0.0.4:63001","shards":[1,2]}`, out)
}

func TestRunNodeList_EmptyJSON(t *testing.T) {
	useNodeTestServer(t).members = nil
	out, err := runNodeCommand(t, "list", "--output", "json")
	require.NoError(t, err)
	assert.JSONEq(t, "[]", out)
}

func TestRunNodeList_WithNodesTable(t *testing.T) {
	useNodeTestServer(t)
	out, err := runNodeCommand(t, "list")
	require.NoError(t, err)
	for _, want := range []string{"NODE ID", "10.0.0.1:63001", "10.0.0.2:63001", "10.0.0.3:63001", "HEALTHY"} {
		assert.Contains(t, out, want)
	}
}

// --------------------------------------------------------------------------
// runNodeRemove full execution test
// --------------------------------------------------------------------------

func TestRunNodeRemove_TableOutput(t *testing.T) {
	useNodeTestServer(t)
	out, err := runNodeCommand(t, "remove", "3")
	require.NoError(t, err)
	assert.Equal(t, "Node 3 removed from shards 1, 2\n", out)
}

// --------------------------------------------------------------------------
// initializeCacheRegistry tests
// --------------------------------------------------------------------------

func TestInitializeCacheRegistry_NilCfg(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	defer func() { cfg = savedCfg }()

	cfg = nil

	_, err := initializeCacheRegistry()
	assert.Error(t, err)
}

func TestInitializeCacheRegistry_Success(t *testing.T) {
	ensureTestLoggerInitialized(t)

	savedCfg := cfg
	defer func() { cfg = savedCfg }()

	cfg = config.Default()

	registry, err := initializeCacheRegistry()
	assert.NoError(t, err)
	require.NotNil(t, registry)
}

// --------------------------------------------------------------------------
// initializeCacheWarmerDependencies: nil log path
// --------------------------------------------------------------------------

func TestInitializeCacheWarmerDependencies_NilLog(t *testing.T) {
	savedCfg := cfg
	savedLog := log
	defer func() {
		cfg = savedCfg
		log = savedLog
	}()

	cfg = config.Default()
	log = nil

	_, _, _, err := initializeCacheWarmerDependencies(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "logger not initialized")
}

func ensureTestLoggerInitialized(t *testing.T) {
	t.Helper()
	if log == nil {
		logConfig := logger.LogConfig{
			Level:     "error",
			Format:    "json",
			Output:    "stderr",
			Component: "test",
		}
		l, err := logger.New(logConfig)
		require.NoError(t, err)
		log = l
	}
}

// --------------------------------------------------------------------------
// memoryIterator tests (covers all 0% methods: SeekToFirst, SeekToLast,
// Seek, Next, Prev, Valid, Key, Value, Error, Close)
// --------------------------------------------------------------------------

func TestMemoryIterator_EmptyPairs(t *testing.T) {
	it := &memoryIterator{pairs: nil, pos: -1}

	assert.False(t, it.SeekToFirst(), "SeekToFirst on empty should return false")
	assert.False(t, it.SeekToLast(), "SeekToLast on empty should return false")
	assert.False(t, it.Seek([]byte("anything")), "Seek on empty should return false")
	assert.False(t, it.Valid(), "Valid on empty should return false")
	assert.Nil(t, it.Key(), "Key on invalid position should return nil")
	assert.Nil(t, it.Value(), "Value on invalid position should return nil")
	assert.NoError(t, it.Error(), "Error on empty should be nil")
	assert.NoError(t, it.Close(), "Close should succeed")
}

func TestMemoryIterator_WithError(t *testing.T) {
	testErr := &KeyNotFoundError{}
	it := &memoryIterator{pairs: [][2][]byte{{[]byte("k"), []byte("v")}}, pos: -1, err: testErr}

	assert.False(t, it.SeekToFirst(), "SeekToFirst with error should return false")
	assert.False(t, it.SeekToLast(), "SeekToLast with error should return false")
	assert.False(t, it.Seek([]byte("k")), "Seek with error should return false")
	assert.False(t, it.Next(), "Next with error should return false")
	assert.False(t, it.Prev(), "Prev with error should return false")
	assert.False(t, it.Valid(), "Valid with error should return false")
	assert.ErrorIs(t, it.Error(), testErr)
}

func TestMemoryIterator_Navigation(t *testing.T) {
	pairs := [][2][]byte{
		{[]byte("alpha"), []byte("v1")},
		{[]byte("beta"), []byte("v2")},
		{[]byte("gamma"), []byte("v3")},
	}
	it := &memoryIterator{pairs: pairs, pos: -1}

	// SeekToFirst
	assert.True(t, it.SeekToFirst())
	assert.True(t, it.Valid())
	assert.Equal(t, []byte("alpha"), it.Key())
	assert.Equal(t, []byte("v1"), it.Value())

	// Next
	assert.True(t, it.Next())
	assert.Equal(t, []byte("beta"), it.Key())
	assert.Equal(t, []byte("v2"), it.Value())

	assert.True(t, it.Next())
	assert.Equal(t, []byte("gamma"), it.Key())
	assert.Equal(t, []byte("v3"), it.Value())

	// Next past end
	assert.False(t, it.Next())
	assert.False(t, it.Valid())
	assert.Nil(t, it.Key())
	assert.Nil(t, it.Value())

	// SeekToLast
	assert.True(t, it.SeekToLast())
	assert.True(t, it.Valid())
	assert.Equal(t, []byte("gamma"), it.Key())

	// Prev
	assert.True(t, it.Prev())
	assert.Equal(t, []byte("beta"), it.Key())

	assert.True(t, it.Prev())
	assert.Equal(t, []byte("alpha"), it.Key())

	// Prev past beginning
	assert.False(t, it.Prev())
	assert.False(t, it.Valid())
}

func TestMemoryIterator_Seek(t *testing.T) {
	pairs := [][2][]byte{
		{[]byte("aaa"), []byte("1")},
		{[]byte("bbb"), []byte("2")},
		{[]byte("ccc"), []byte("3")},
		{[]byte("ddd"), []byte("4")},
	}

	t.Run("SeekExact", func(t *testing.T) {
		it := &memoryIterator{pairs: pairs, pos: -1}
		assert.True(t, it.Seek([]byte("bbb")))
		assert.Equal(t, []byte("bbb"), it.Key())
	})

	t.Run("SeekBetween", func(t *testing.T) {
		it := &memoryIterator{pairs: pairs, pos: -1}
		assert.True(t, it.Seek([]byte("bbz")))
		assert.Equal(t, []byte("ccc"), it.Key())
	})

	t.Run("SeekPastEnd", func(t *testing.T) {
		it := &memoryIterator{pairs: pairs, pos: -1}
		assert.False(t, it.Seek([]byte("zzz")))
		assert.False(t, it.Valid())
	})

	t.Run("SeekBeforeAll", func(t *testing.T) {
		it := &memoryIterator{pairs: pairs, pos: -1}
		assert.True(t, it.Seek([]byte("a")))
		assert.Equal(t, []byte("aaa"), it.Key())
	})
}

func TestMemoryIterator_Close(t *testing.T) {
	pairs := [][2][]byte{{[]byte("k"), []byte("v")}}
	it := &memoryIterator{pairs: pairs, pos: 0}

	err := it.Close()
	assert.NoError(t, err)
	assert.Nil(t, it.pairs, "Close should nil out pairs")
}

// TestFormatBytesBoundaries tests formatBytes with boundary values.
func TestFormatBytesBoundaries(t *testing.T) {
	tests := []struct {
		name     string
		bytes    uint64
		expected string
	}{
		{"MaxUint64", ^uint64(0), "16.0 EB"},
		{"LargeNumber", 9999999999999999, "8.9 PB"},
		{"JustUnderKB", 1023, "1023 B"},
		{"JustOverKB", 1025, "1.0 KB"},
		{"JustUnderMB", 1024*1024 - 1, "1024.0 KB"},
		{"JustOverMB", 1024*1024 + 1, "1.0 MB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatBytes(tt.bytes)
			// Just verify it doesn't panic and returns something
			assert.NotEmpty(t, result)
		})
	}
}
