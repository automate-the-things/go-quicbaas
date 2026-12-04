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

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ggrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	"github.com/jeremyhahn/go-qrdb/pkg/api/grpc/proto/qrdbv1"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// callAllBackupMethods calls each BackupServicer method once and returns the
// errors in method order.
func callAllBackupMethods(p qrdbservice.BackupServicer) []error {
	ctx := context.Background()
	_, e1 := p.CreateBackup(ctx, qrdbservice.BackupOptions{})
	_, e2 := p.ListBackups(ctx)
	_, e3 := p.GetBackup(ctx, "b")
	e4 := p.DeleteBackup(ctx, "b")
	_, e5 := p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "b"})
	_, e6 := p.VerifyBackup(ctx, "b")
	return []error{e1, e2, e3, e4, e5, e6}
}

func TestQRDBBackupServicerProxy_NotConfiguredWithoutNode(t *testing.T) {
	for name, p := range map[string]*qrdbBackupServicerProxy{
		"server without node": newQRDBBackupServicerProxy(&Server{logger: buildTestLogger(t)}),
		"nil server":          newQRDBBackupServicerProxy(nil),
	} {
		t.Run(name, func(t *testing.T) {
			for i, err := range callAllBackupMethods(p) {
				require.Error(t, err, "method %d", i)
				assert.True(t, errors.As(err, new(*qrdbgrpc.ServiceNotConfiguredError)),
					"method %d: want ServiceNotConfiguredError, got %T %v", i, err, err)
			}
		})
	}
}

type stubBackupServicer struct {
	calls   []string
	opts    qrdbservice.BackupOptions
	ids     []string
	restore qrdbservice.RestoreOptions

	info     *qrdbservice.BackupInfo
	list     []qrdbservice.BackupInfo
	result   *qrdbservice.RestoreResult
	verify   *qrdbservice.VerifyResult
	deleteEr error
}

func (s *stubBackupServicer) CreateBackup(_ context.Context, opts qrdbservice.BackupOptions) (*qrdbservice.BackupInfo, error) {
	s.calls = append(s.calls, "CreateBackup")
	s.opts = opts
	return s.info, nil
}

func (s *stubBackupServicer) ListBackups(context.Context) ([]qrdbservice.BackupInfo, error) {
	s.calls = append(s.calls, "ListBackups")
	return s.list, nil
}

func (s *stubBackupServicer) GetBackup(_ context.Context, id string) (*qrdbservice.BackupInfo, error) {
	s.calls = append(s.calls, "GetBackup")
	s.ids = append(s.ids, id)
	return s.info, nil
}

func (s *stubBackupServicer) DeleteBackup(_ context.Context, id string) error {
	s.calls = append(s.calls, "DeleteBackup")
	s.ids = append(s.ids, id)
	return s.deleteEr
}

func (s *stubBackupServicer) RestoreBackup(_ context.Context, opts qrdbservice.RestoreOptions) (*qrdbservice.RestoreResult, error) {
	s.calls = append(s.calls, "RestoreBackup")
	s.restore = opts
	return s.result, nil
}

func (s *stubBackupServicer) VerifyBackup(_ context.Context, id string) (*qrdbservice.VerifyResult, error) {
	s.calls = append(s.calls, "VerifyBackup")
	s.ids = append(s.ids, id)
	return s.verify, nil
}

func TestQRDBBackupServicerProxy_DelegatesToResolvedServicer(t *testing.T) {
	stub := &stubBackupServicer{
		info:     &qrdbservice.BackupInfo{ID: "bk-1"},
		list:     []qrdbservice.BackupInfo{{ID: "bk-1"}, {ID: "bk-2"}},
		result:   &qrdbservice.RestoreResult{BackupID: "bk-1", ShardsRestored: 2},
		verify:   &qrdbservice.VerifyResult{Valid: true, ChecksumMatch: true},
		deleteEr: errors.New("delete refused"),
	}
	durable := &stubDurableBackups{created: &backup.Backup{ID: "bk-durable"}, list: []*backup.Backup{{ID: "bk-1", Shards: map[uint64]*backup.ShardSnapshot{1: {}, 2: {}}}}, verify: &backup.VerificationResult{Valid: true, ChecksumValid: true}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	info, err := p.CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	assert.Equal(t, "bk-durable", info.ID)
	assert.Equal(t, []backup.BackupType{backup.BackupTypeFull}, durable.creates)

	restoreOpts := qrdbservice.RestoreOptions{BackupID: "bk-1", TargetShards: []uint64{1, 2}, ValidateFirst: true}
	res, err := p.RestoreBackup(ctx, restoreOpts)
	require.NoError(t, err)
	assert.Equal(t, "bk-1", res.BackupID)
	assert.Equal(t, []string{"bk-1"}, durable.restores)
	assert.Equal(t, []*backup.RestoreOptions{{VerifyChecksum: true, TargetShards: []uint64{1, 2}}}, durable.opts)

	// Without a durable manager every call but create goes to the node's
	// backup service.
	p.durable = nil
	list, err := p.ListBackups(ctx)
	require.NoError(t, err)
	assert.Equal(t, stub.list, list)

	got, err := p.GetBackup(ctx, "get-id")
	require.NoError(t, err)
	assert.Same(t, stub.info, got)

	assert.Same(t, stub.deleteEr, p.DeleteBackup(ctx, "delete-id"))

	res, err = p.RestoreBackup(ctx, restoreOpts)
	require.NoError(t, err)
	assert.Same(t, stub.result, res)
	assert.Equal(t, restoreOpts, stub.restore)

	vr, err := p.VerifyBackup(ctx, "verify-id")
	require.NoError(t, err)
	assert.Same(t, stub.verify, vr)

	assert.Equal(t, []string{"ListBackups", "GetBackup", "DeleteBackup", "RestoreBackup", "VerifyBackup"}, stub.calls)
	assert.Equal(t, []string{"get-id", "delete-id", "verify-id"}, stub.ids)
}

// serveQuicBaaSQRDBOverTCP registers srv's own qrdb.v1 surface through
// registerQRDBService (the path the Unix socket and sealed-window servers
// take) on a real gRPC server and returns a client for it.
func serveQuicBaaSQRDBOverTCP(t *testing.T, srv *Server) qrdbv1.QRDBServiceClient {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gs := ggrpc.NewServer()
	srv.registerQRDBService(gs)
	served := make(chan error, 1)
	go func() { served <- gs.Serve(listener) }()
	t.Cleanup(func() {
		gs.Stop()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("serve: %v", serveErr)
		}
	})
	conn, err := ggrpc.NewClient(listener.Addr().String(),
		ggrpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return qrdbv1.NewQRDBServiceClient(conn)
}

func TestQRDBBackupOverQuicBaaSGRPC_ServesNodeBackupService(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })
	require.NotNil(t, srv.GetQRDBBackupServicer(), "the embedded node must expose its backup service")

	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.BackupList(ctx, &emptypb.Empty{})
	require.NoError(t, err, "BackupList must reach the node's backup service")

	_, err = client.BackupGet(ctx, &qrdbv1.BackupGetRequest{Id: "missing-backup"})
	require.Error(t, err)
	assert.NotEqual(t, codes.Unimplemented, status.Code(err), "BackupGet must not be unimplemented: %v", err)
	assert.Contains(t, status.Convert(err).Message(), "missing-backup")
}

func TestQRDBBackupOverQuicBaaSGRPC_UnimplementedWithoutNode(t *testing.T) {
	srv := withTempServer(t)
	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.BackupList(ctx, &emptypb.Empty{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "want Unimplemented, not Internal: %v", err)
}

func TestQRDBBackupServicerProxy_RefusesEncryption(t *testing.T) {
	stub := &stubBackupServicer{info: &qrdbservice.BackupInfo{ID: "bk-1"}}
	durable := &stubDurableBackups{created: &backup.Backup{ID: "bk-1"}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	_, err := p.CreateBackup(ctx, qrdbservice.BackupOptions{Encryption: qrdbservice.EncryptionAES256})
	assert.True(t, errors.As(err, new(*qrdbBackupEncryptionUnsupportedError)), "aes256 create: got %v", err)

	_, err = p.CreateBackup(ctx, qrdbservice.BackupOptions{EncryptionKey: []byte("key")})
	assert.True(t, errors.As(err, new(*qrdbBackupEncryptionUnsupportedError)), "key-only create: got %v", err)

	_, err = p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1", DecryptionKey: []byte("key")})
	assert.True(t, errors.As(err, new(*qrdbBackupEncryptionUnsupportedError)), "restore with key: got %v", err)

	assert.Empty(t, stub.calls, "a refused request must never reach the node")
	assert.Empty(t, durable.creates, "a refused create must never reach the durable manager")

	_, err = p.CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	_, err = p.CreateBackup(ctx, qrdbservice.BackupOptions{Encryption: qrdbservice.EncryptionNone})
	require.NoError(t, err)
	assert.Len(t, durable.creates, 2)
	assert.Empty(t, stub.calls, "create goes to the durable manager, not the node's backup service")
}

func TestQRDBBackupOverQuicBaaSGRPC_RefusesEncryption(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })

	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.BackupCreate(ctx, &qrdbv1.BackupCreateRequest{
		Encryption:    string(qrdbservice.EncryptionAES256),
		EncryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "encrypted create: %v", err)
	assert.Contains(t, status.Convert(err).Message(), "backup encryption is not supported")

	_, err = client.BackupRestore(ctx, &qrdbv1.BackupRestoreRequest{
		BackupId:      "bk-1",
		DecryptionKey: []byte("0123456789abcdef0123456789abcdef"),
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "restore with key: %v", err)
	assert.Contains(t, status.Convert(err).Message(), "backup encryption is not supported")
}

func TestQRDBBackupServicerProxy_RefusesCreateWithoutDurableManager(t *testing.T) {
	stub := &stubBackupServicer{
		info: &qrdbservice.BackupInfo{ID: "bk-1"},
		list: []qrdbservice.BackupInfo{{ID: "bk-1"}},
	}
	ctx := context.Background()

	for name, durable := range map[string]func() qrdbDurableBackups{
		"no resolver":           nil,
		"resolver returns nil":  func() qrdbDurableBackups { return nil },
		"server without backup": newQRDBBackupServicerProxy(withTempServer(t)).durable,
	} {
		p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable}
		info, err := p.CreateBackup(ctx, qrdbservice.BackupOptions{})
		assert.Nil(t, info, name)
		assert.True(t, errors.As(err, new(*qrdbBackupNotDurableError)), "%s: got %v", name, err)
	}
	assert.Empty(t, stub.calls, "a refused create must never reach the node")

	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }}
	_, err := p.ListBackups(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"ListBackups"}, stub.calls)
}

// stubDurableBackups records calls the proxy makes to the durable backup
// manager.
type stubDurableBackups struct {
	created  *backup.Backup
	err      error // CreateBackup's error
	creates  []backup.BackupType
	restores []string
	opts     []*backup.RestoreOptions

	list      []*backup.Backup
	listTotal int // ListBackups' TotalCount when > 0, else len(list)

	compression backup.CompressionType // DefaultCompression's answer; "" means none
	verify      *backup.VerificationResult
	listErr     error
	getErr      error
	deleteErr   error
	verifyErr   error
	restoreErr  error

	data       map[string]bool // HasBackupData's answer per ID
	hasDataErr error           // HasBackupData's error

	deletes  []string
	verifies []string
	lists    int
}

func (s *stubDurableBackups) resolver() func() qrdbDurableBackups {
	return func() qrdbDurableBackups { return s }
}

func (s *stubDurableBackups) CreateBackup(_ context.Context, backupType backup.BackupType) (*backup.Backup, error) {
	s.creates = append(s.creates, backupType)
	if s.err != nil {
		return nil, s.err
	}
	return s.created, nil
}

func (s *stubDurableBackups) RestoreBackup(_ context.Context, backupID string, opts *backup.RestoreOptions) error {
	s.restores = append(s.restores, backupID)
	s.opts = append(s.opts, opts)
	return s.restoreErr
}

func (s *stubDurableBackups) DefaultCompression() backup.CompressionType {
	if s.compression == "" {
		return backup.CompressionNone
	}
	return s.compression
}

func (s *stubDurableBackups) ListBackups(_ context.Context, _ int) (*backup.BackupList, error) {
	s.lists++
	if s.listErr != nil {
		return nil, s.listErr
	}
	total := len(s.list)
	if s.listTotal > 0 {
		total = s.listTotal
	}
	return &backup.BackupList{Backups: s.list, TotalCount: total}, nil
}

func (s *stubDurableBackups) GetBackup(_ context.Context, backupID string) (*backup.Backup, error) {
	s.lists++
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.listErr != nil {
		return nil, s.listErr
	}
	for _, b := range s.list {
		if b != nil && b.ID == backupID {
			return b, nil
		}
	}
	return nil, &backup.BackupNotFoundError{ID: backupID}
}

func (s *stubDurableBackups) DeleteBackup(_ context.Context, backupID string) error {
	s.deletes = append(s.deletes, backupID)
	return s.deleteErr
}

func (s *stubDurableBackups) HasBackupData(_ context.Context, backupID string) (bool, error) {
	if s.hasDataErr != nil {
		return false, s.hasDataErr
	}
	return s.data[backupID], nil
}

func (s *stubDurableBackups) VerifyBackup(_ context.Context, backupID string) (*backup.VerificationResult, error) {
	s.verifies = append(s.verifies, backupID)
	if s.verifyErr != nil {
		return nil, s.verifyErr
	}
	return s.verify, nil
}

func TestQRDBBackupServicerProxy_CreateUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{info: &qrdbservice.BackupInfo{ID: "node-bk"}}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	durable := &stubDurableBackups{created: &backup.Backup{
		ID:        "bk-durable",
		Timestamp: ts,
		Size:      1234,
		Checksum:  "sum",
		Shards:    map[uint64]*backup.ShardSnapshot{0: {}, 1: {}},
	}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}

	info, err := p.CreateBackup(context.Background(), qrdbservice.BackupOptions{Compression: qrdbservice.CompressionNone})
	require.NoError(t, err)
	assert.Equal(t, &qrdbservice.BackupInfo{
		ID:         "bk-durable",
		Timestamp:  ts,
		Size:       1234,
		ShardCount: 2,
		Checksum:   "sum",
		Status:     qrdbservice.BackupStatusComplete,
	}, info)
	assert.Equal(t, []backup.BackupType{backup.BackupTypeFull}, durable.creates)
	assert.Empty(t, stub.calls, "create must not reach the node's in-memory backup service")

	managerErr := errors.New("storage full")
	durable.err = managerErr
	_, err = p.CreateBackup(context.Background(), qrdbservice.BackupOptions{})
	assert.Same(t, managerErr, err, "manager errors are returned unchanged")
}

func TestQRDBBackupServicerProxy_CreateRefusesUnhonouredOptions(t *testing.T) {
	for name, opts := range map[string]qrdbservice.BackupOptions{
		"destination": {Destination: "/var/backups/x"},
		"shard IDs":   {ShardIDs: []uint64{1}},
		"metadata":    {Metadata: map[string]string{"k": "v"}},
		"compression": {Compression: qrdbservice.CompressionType("gzip")},
	} {
		durable := &stubDurableBackups{created: &backup.Backup{ID: "bk"}}
		p := &qrdbBackupServicerProxy{durable: durable.resolver()}
		info, err := p.CreateBackup(context.Background(), opts)
		assert.Nil(t, info, name)
		var optErr *qrdbBackupOptionUnsupportedError
		require.True(t, errors.As(err, &optErr), "%s: got %v", name, err)
		assert.Equal(t, errclass.InvalidArgument, optErr.ErrorClass(), name)
		assert.Contains(t, err.Error(), name)
		assert.Empty(t, durable.creates, "%s: a refused create must never reach the durable manager", name)
	}
}

func TestQRDBBackupServicerProxy_CreateWithRealManagerIsDurable(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/k1", []byte("v1")))

	info, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, info.ID)
	assert.Equal(t, qrdbservice.BackupStatusComplete, info.Status)
	assert.Equal(t, 1, info.ShardCount)
	assert.NotEmpty(t, info.Checksum)
	assert.Positive(t, info.Size)

	// A new manager over the same backup directory lists the backup.
	require.NoError(t, srv.stopBackupManager())
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	list, err := srv.backupManager.ListBackups(ctx, 0)
	require.NoError(t, err)
	ids := make([]string, 0, len(list.Backups))
	for _, item := range list.Backups {
		ids = append(ids, item.ID)
	}
	assert.Contains(t, ids, info.ID)

	// The same proxy lists, reads and verifies it after the restart.
	proxy := newQRDBBackupServicerProxy(srv)
	assert.Contains(t, qrdbBackupIDs(t, proxy), info.ID)
	gotInfo, err := proxy.GetBackup(ctx, info.ID)
	require.NoError(t, err)
	assert.Equal(t, info.ID, gotInfo.ID)
	assert.Equal(t, info.Checksum, gotInfo.Checksum)
	assert.Equal(t, info.ShardCount, gotInfo.ShardCount)
	vr, err := proxy.VerifyBackup(ctx, info.ID)
	require.NoError(t, err)
	assert.True(t, vr.Valid, "verify errors: %v", vr.Errors)
	assert.True(t, vr.ChecksumMatch)

	// The returned ID restores through the same proxy after the restart.
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/k1", []byte("v2")))
	res, err := newQRDBBackupServicerProxy(srv).RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID})
	require.NoError(t, err)
	assert.Equal(t, info.ID, res.BackupID)
	assert.Equal(t, info.ShardCount, res.ShardsRestored, "a whole-backup restore reports every shard")
	got, err := kv.Get(ctx, "qrdb-backup-proxy/k1")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))

	// Delete removes it from the durable set: list, get and restore no
	// longer find it.
	require.NoError(t, proxy.DeleteBackup(ctx, info.ID))
	assert.NotContains(t, qrdbBackupIDs(t, proxy), info.ID)
	_, err = proxy.GetBackup(ctx, info.ID)
	assert.True(t, errors.As(err, new(*qrdbservice.BackupNotFoundError)), "get after delete: got %v", err)
	assert.Equal(t, errclass.NotFound, errclass.Classify(err))
	_, err = proxy.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID})
	assert.True(t, errors.As(err, new(*qrdbservice.BackupNotFoundError)), "restore after delete: got %v", err)
	assert.Equal(t, errclass.NotFound, errclass.Classify(err))
}

// A restore through the real manager that targets the live platform shard,
// which the whole-store backup does not hold under that ID, is refused and
// leaves the live value; a restore targeting the backup's own shard IDs
// restores them.
func TestQRDBBackupServicerProxy_TargetedRestoreWithRealManager(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/target", []byte("v1")))

	proxy := newQRDBBackupServicerProxy(srv)
	info, err := proxy.CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/target", []byte("v2")))

	_, err = proxy.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID, TargetShards: []uint64{qbshards.PlatformShardID}})
	require.Error(t, err, "a restore of a shard the backup does not hold must not succeed")
	assert.Equal(t, errclass.InvalidArgument, errclass.Classify(err), "got %v", err)
	got, err := kv.Get(ctx, "qrdb-backup-proxy/target")
	require.NoError(t, err)
	assert.Equal(t, "v2", string(got), "a refused restore leaves the live value")

	b, err := srv.backupManager.GetBackup(ctx, info.ID)
	require.NoError(t, err)
	held := slices.Sorted(maps.Keys(b.Shards))
	require.NotEmpty(t, held)
	res, err := proxy.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID, TargetShards: held})
	require.NoError(t, err)
	assert.Equal(t, len(held), res.ShardsRestored)
	got, err = kv.Get(ctx, "qrdb-backup-proxy/target")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))
}

// A ValidateFirst restore through the real manager verifies a good backup
// and restores it.
func TestQRDBBackupServicerProxy_ValidateFirstRestoreWithRealManager(t *testing.T) {
	srv := newBackupTestServer(t)
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/validate", []byte("v1")))

	proxy := newQRDBBackupServicerProxy(srv)
	info, err := proxy.CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/validate", []byte("v2")))

	_, err = proxy.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID, ValidateFirst: true})
	require.NoError(t, err)
	got, err := kv.Get(ctx, "qrdb-backup-proxy/validate")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))
}

// With backup.work_dir set, a backup created through the proxy survives a
// graceful stop: the work directory is scratch space the manager removes on
// close, so it never holds the durable backups.
func TestQRDBBackupServicerProxy_DurableAcrossRestartWithWorkDir(t *testing.T) {
	srv := newBackupTestServer(t)
	srv.config.Backup.WorkDir = filepath.Join(t.TempDir(), "backup-work")
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/k1", []byte("v1")))

	info, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, info.ID)

	require.NoError(t, srv.stopBackupManager())
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	proxy := newQRDBBackupServicerProxy(srv)
	assert.Contains(t, qrdbBackupIDs(t, proxy), info.ID)
	vr, err := proxy.VerifyBackup(ctx, info.ID)
	require.NoError(t, err)
	assert.True(t, vr.Valid, "verify errors: %v", vr.Errors)
}

// A backup the node writes with AES-256-GCM and zstd restores through the
// proxy.
func TestQRDBBackupServicerProxy_EncryptedCompressedRoundTrip(t *testing.T) {
	srv := newBackupTestServer(t)
	srv.config.Backup.DefaultEncryption = "aes-256-gcm"
	srv.config.Backup.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	srv.config.Backup.DefaultCompression = "zstd"
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	ctx := context.Background()
	kv := srv.GetKVStore(qbshards.PlatformShardID)
	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/enc", []byte("v1")))

	proxy := newQRDBBackupServicerProxy(srv)
	info, err := proxy.CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)

	require.NoError(t, kv.Put(ctx, "qrdb-backup-proxy/enc", []byte("v2")))
	_, err = proxy.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: info.ID})
	require.NoError(t, err)
	got, err := kv.Get(ctx, "qrdb-backup-proxy/enc")
	require.NoError(t, err)
	assert.Equal(t, "v1", string(got))
}

// TestUnifiedModuleServerOptions_ServesDurableBackupProxy pins that the node's
// unified server receives exactly one backup option, and that the proxy it
// carries sends a create to the node's durable backup manager.
func TestUnifiedModuleServerOptions_ServesDurableBackupProxy(t *testing.T) {
	srv := newBackupTestServer(t)
	opts := srv.nodeBackupServerOptions()
	require.Len(t, opts, 1)
	require.NotNil(t, opts[0])

	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })

	ctx := context.Background()
	info, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, info.ID)

	list, err := srv.backupManager.ListBackups(ctx, 0)
	require.NoError(t, err)
	ids := make([]string, 0, len(list.Backups))
	for _, item := range list.Backups {
		ids = append(ids, item.ID)
	}
	assert.Contains(t, ids, info.ID, "the proxy's create must land in the durable manager")
}

// qrdbBackupIDs lists the backup IDs the proxy answers.
func qrdbBackupIDs(t *testing.T, p *qrdbBackupServicerProxy) []string {
	t.Helper()
	infos, err := p.ListBackups(context.Background())
	require.NoError(t, err)
	ids := make([]string, 0, len(infos))
	for _, info := range infos {
		ids = append(ids, info.ID)
	}
	return ids
}

func TestQRDBBackupServicerProxy_RestoreUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{result: &qrdbservice.RestoreResult{BackupID: "node"}}
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1", Shards: map[uint64]*backup.ShardSnapshot{0: {}, 1: {}}}}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	_, err := p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1", DecryptionKey: []byte("key")})
	assert.True(t, errors.As(err, new(*qrdbBackupEncryptionUnsupportedError)), "restore with key: got %v", err)
	assert.Empty(t, durable.restores, "a refused restore must never reach the durable manager")

	res, err := p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1", TargetShards: []uint64{0}})
	require.NoError(t, err)
	assert.Equal(t, "bk-1", res.BackupID)
	assert.Equal(t, 1, res.ShardsRestored, "a targeted restore reports only the targeted shards")
	assert.Equal(t, []string{"bk-1"}, durable.restores)
	assert.Equal(t, []*backup.RestoreOptions{{VerifyChecksum: true, TargetShards: []uint64{0}}}, durable.opts)
	assert.Empty(t, stub.calls, "restore must not reach the node's in-memory backup service")

	// An unknown ID answers NotFound and never reaches the manager's restore.
	_, err = p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "missing"})
	var notFound *qrdbservice.BackupNotFoundError
	require.True(t, errors.As(err, &notFound), "restore of an unknown ID: got %v", err)
	assert.Equal(t, "missing", notFound.ID)
	assert.Equal(t, errclass.NotFound, errclass.Classify(err))
	assert.Equal(t, []string{"bk-1"}, durable.restores)

	// A restore with no target shards restores, and reports, every shard.
	res, err = p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1"})
	require.NoError(t, err)
	assert.Equal(t, 2, res.ShardsRestored, "a whole-backup restore reports every shard")
	assert.Equal(t, []string{"bk-1", "bk-1"}, durable.restores)
	assert.Equal(t, []*backup.RestoreOptions{{VerifyChecksum: true, TargetShards: []uint64{0}}, {VerifyChecksum: true}}, durable.opts)

	managerErr := errors.New("restore failed")
	durable.restoreErr = managerErr
	_, err = p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1"})
	assert.Same(t, managerErr, err, "manager errors are returned unchanged")
}

// A targeted restore naming a shard the backup does not hold would restore
// nothing; the proxy refuses it before the manager is reached.
func TestQRDBBackupServicerProxy_RestoreRefusesTargetsOutsideBackup(t *testing.T) {
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1", Shards: map[uint64]*backup.ShardSnapshot{0: {}, 1: {}}}}}
	p := &qrdbBackupServicerProxy{durable: durable.resolver()}

	res, err := p.RestoreBackup(context.Background(), qrdbservice.RestoreOptions{BackupID: "bk-1", TargetShards: []uint64{5}})
	assert.Nil(t, res)
	var targetErr *qrdbBackupRestoreTargetError
	require.True(t, errors.As(err, &targetErr), "restore of a shard outside the backup: got %v", err)
	assert.Equal(t, errclass.InvalidArgument, targetErr.ErrorClass())
	assert.Equal(t, errclass.InvalidArgument, errclass.Classify(err))
	assert.Equal(t, []uint64{5}, targetErr.Missing)
	assert.Equal(t, []uint64{0, 1}, targetErr.Have)
	assert.Empty(t, durable.restores, "a refused restore must never reach the durable manager")
}

// With ValidateFirst set, a backup that fails verification is never
// restored, so no shard is written.
func TestQRDBBackupServicerProxy_RestoreValidateFirstVerifiesBeforeWriting(t *testing.T) {
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1", Checksum: "c1", Shards: map[uint64]*backup.ShardSnapshot{0: {}}}}}
	p := &qrdbBackupServicerProxy{durable: durable.resolver()}
	ctx := context.Background()
	opts := qrdbservice.RestoreOptions{BackupID: "bk-1", ValidateFirst: true}

	// A checksum failure answers a checksum mismatch.
	durable.verify = &backup.VerificationResult{Valid: false, ChecksumValid: false, Errors: []string{"shard 0 checksum mismatch"}}
	res, err := p.RestoreBackup(ctx, opts)
	assert.Nil(t, res)
	var mismatch *qrdbservice.BackupChecksumMismatchError
	require.True(t, errors.As(err, &mismatch), "checksum failure: got %v", err)
	assert.Equal(t, "c1", mismatch.Expected)
	assert.Equal(t, []string{"bk-1"}, durable.verifies)
	assert.Empty(t, durable.restores, "an invalid backup must never reach the manager's restore")

	// Any other verification failure answers a restore error naming the backup.
	durable.verify = &backup.VerificationResult{Valid: false, ChecksumValid: true, Errors: []string{"decode error: bad"}}
	res, err = p.RestoreBackup(ctx, opts)
	assert.Nil(t, res)
	var restoreErr *qrdbservice.BackupRestoreError
	require.True(t, errors.As(err, &restoreErr), "invalid backup: got %v", err)
	assert.Equal(t, "bk-1", restoreErr.BackupID)
	assert.Contains(t, err.Error(), "decode error: bad")
	assert.Empty(t, durable.restores, "an invalid backup must never reach the manager's restore")

	// A verification that cannot run refuses the restore too.
	verifyErr := errors.New("verify read failed")
	durable.verifyErr = verifyErr
	res, err = p.RestoreBackup(ctx, opts)
	assert.Nil(t, res)
	assert.ErrorIs(t, err, verifyErr)
	restoreErr = nil
	require.True(t, errors.As(err, &restoreErr), "verify error: got %v", err)
	assert.Empty(t, durable.restores, "a backup that could not be verified must never be restored")
	durable.verifyErr = nil

	// No verification result is not a valid backup.
	durable.verify = nil
	res, err = p.RestoreBackup(ctx, opts)
	assert.Nil(t, res)
	require.Error(t, err)
	assert.Empty(t, durable.restores, "a backup without a verification result must never be restored")

	// A valid backup is restored.
	durable.verify = &backup.VerificationResult{Valid: true, ChecksumValid: true}
	res, err = p.RestoreBackup(ctx, opts)
	require.NoError(t, err)
	assert.Equal(t, 1, res.ShardsRestored)
	assert.Equal(t, []string{"bk-1"}, durable.restores)
	assert.Len(t, durable.verifies, 5)

	// Without ValidateFirst the restore does not verify first.
	opts.ValidateFirst = false
	_, err = p.RestoreBackup(ctx, opts)
	require.NoError(t, err)
	assert.Len(t, durable.verifies, 5, "a restore without ValidateFirst does not verify first")
	assert.Len(t, durable.restores, 2)
}

func TestQRDBBackupServicerProxy_ListUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{list: []qrdbservice.BackupInfo{{ID: "node"}}}
	ts := time.Unix(1700000000, 0).UTC()
	durable := &stubDurableBackups{list: []*backup.Backup{
		{ID: "bk-1", Timestamp: ts, Size: 42, Checksum: "c1", Shards: map[uint64]*backup.ShardSnapshot{0: {}, 1: {}}},
		{ID: "bk-2", Checksum: "c2"},
	}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	list, err := p.ListBackups(ctx)
	require.NoError(t, err)
	assert.Equal(t, []qrdbservice.BackupInfo{
		{ID: "bk-1", Timestamp: ts, Size: 42, ShardCount: 2, Checksum: "c1", Status: qrdbservice.BackupStatusComplete},
		{ID: "bk-2", Checksum: "c2", Status: qrdbservice.BackupStatusComplete},
	}, list)

	durable.list = nil
	list, err = p.ListBackups(ctx)
	require.NoError(t, err)
	assert.NotNil(t, list, "an empty durable set lists as an empty slice")
	assert.Empty(t, list)

	managerErr := errors.New("list failed")
	durable.listErr = managerErr
	_, err = p.ListBackups(ctx)
	assert.Same(t, managerErr, err, "manager errors are returned unchanged")
	assert.Empty(t, stub.calls, "list must not reach the node's in-memory backup service")

	p.durable = nil
	list, err = p.ListBackups(ctx)
	require.NoError(t, err)
	assert.Equal(t, stub.list, list)
	assert.Equal(t, []string{"ListBackups"}, stub.calls)
}

func TestQRDBBackupServicerProxy_GetUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{info: &qrdbservice.BackupInfo{ID: "node"}}
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1", Size: 7, Checksum: "c1"}}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	got, err := p.GetBackup(ctx, "bk-1")
	require.NoError(t, err)
	assert.Equal(t, &qrdbservice.BackupInfo{ID: "bk-1", Size: 7, Checksum: "c1", Status: qrdbservice.BackupStatusComplete}, got)

	_, err = p.GetBackup(ctx, "missing")
	var notFound *qrdbservice.BackupNotFoundError
	require.True(t, errors.As(err, &notFound), "get of an unknown ID: got %v", err)
	assert.Equal(t, "missing", notFound.ID)

	lists := durable.lists
	_, err = p.GetBackup(ctx, "")
	assert.True(t, errors.As(err, new(*qrdbservice.BackupEmptyIDError)), "get of an empty ID: got %v", err)
	assert.Equal(t, lists, durable.lists, "an empty ID must never reach the manager")

	managerErr := errors.New("list failed")
	durable.listErr = managerErr
	_, err = p.GetBackup(ctx, "bk-1")
	assert.Same(t, managerErr, err, "manager errors are returned unchanged")
	assert.Empty(t, stub.calls, "get must not reach the node's in-memory backup service")

	p.durable = nil
	got, err = p.GetBackup(ctx, "node-id")
	require.NoError(t, err)
	assert.Same(t, stub.info, got)
	assert.Equal(t, []string{"GetBackup"}, stub.calls)
	assert.Equal(t, []string{"node-id"}, stub.ids)
}

func TestQRDBBackupServicerProxy_DeleteUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{}
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1"}}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	require.NoError(t, p.DeleteBackup(ctx, "bk-1"))
	assert.Equal(t, []string{"bk-1"}, durable.deletes)

	err := p.DeleteBackup(ctx, "missing")
	var notFound *qrdbservice.BackupNotFoundError
	require.True(t, errors.As(err, &notFound), "delete of an unknown ID: got %v", err)
	assert.Equal(t, "missing", notFound.ID)

	lists := durable.lists
	err = p.DeleteBackup(ctx, "")
	assert.True(t, errors.As(err, new(*qrdbservice.BackupEmptyIDError)), "delete of an empty ID: got %v", err)
	assert.Equal(t, lists, durable.lists, "an empty ID must never reach the manager")
	assert.Equal(t, []string{"bk-1"}, durable.deletes, "a refused delete must never reach the manager's delete")

	managerErr := errors.New("delete failed")
	durable.deleteErr = managerErr
	assert.Same(t, managerErr, p.DeleteBackup(ctx, "bk-1"), "manager errors are returned unchanged")
	assert.Empty(t, stub.calls, "delete must not reach the node's in-memory backup service")

	p.durable = nil
	require.NoError(t, p.DeleteBackup(ctx, "node-id"))
	assert.Equal(t, []string{"DeleteBackup"}, stub.calls)
	assert.Equal(t, []string{"node-id"}, stub.ids)
}

func TestQRDBBackupServicerProxy_DeleteRetryRemovesOrphanedData(t *testing.T) {
	stub := &stubBackupServicer{}
	durable := &stubDurableBackups{data: map[string]bool{"bk-orphan": true}}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}

	require.NoError(t, p.DeleteBackup(context.Background(), "bk-orphan"),
		"a retried delete of a backup whose metadata is gone removes its data")
	assert.Equal(t, []string{"bk-orphan"}, durable.deletes)
	assert.Empty(t, stub.calls)
}

func TestQRDBBackupServicerProxy_DeleteDataCheckFailureIsNotNotFound(t *testing.T) {
	stub := &stubBackupServicer{}
	checkErr := errors.New("store unavailable")
	durable := &stubDurableBackups{hasDataErr: checkErr}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}

	err := p.DeleteBackup(context.Background(), "bk-unlisted")
	assert.Same(t, checkErr, err, "a data check failure is returned unchanged")
	assert.False(t, errors.As(err, new(*qrdbservice.BackupNotFoundError)), "a storage error is never not found")
	assert.Empty(t, durable.deletes)
}

// TestServer_BackupManagerPublishIsSynchronized drives the backup manager's
// publish and clear against the proxy's per-request durable resolver; under
// -race it fails if the field is read or written without the lock.
func TestServer_BackupManagerPublishIsSynchronized(t *testing.T) {
	s := &Server{}
	mgr := &backup.BackupManager{}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if i%2 == 0 {
				s.setBackupManager(mgr)
			} else {
				s.setBackupManager(nil)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			_ = newQRDBBackupServicerProxy(s).durableManager()
		}
	}()
	wg.Wait()

	s.setBackupManager(mgr)
	assert.Same(t, mgr, s.GetBackupManager())
}

func TestQRDBBackupServicerProxy_VerifyUsesDurableManager(t *testing.T) {
	stub := &stubBackupServicer{verify: &qrdbservice.VerifyResult{Valid: true}}
	durable := &stubDurableBackups{
		list:   []*backup.Backup{{ID: "bk-1", Checksum: "c1"}},
		verify: &backup.VerificationResult{Valid: true, ChecksumValid: true, Errors: []string{}},
	}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	vr, err := p.VerifyBackup(ctx, "bk-1")
	require.NoError(t, err)
	assert.Equal(t, &qrdbservice.VerifyResult{Valid: true, ChecksumMatch: true, ExpectedChecksum: "c1", ActualChecksum: "c1", Errors: []string{}}, vr)
	assert.Equal(t, []string{"bk-1"}, durable.verifies)

	durable.verify = &backup.VerificationResult{Valid: false, ChecksumValid: false, Errors: []string{"main backup checksum mismatch"}}
	vr, err = p.VerifyBackup(ctx, "bk-1")
	require.NoError(t, err)
	assert.Equal(t, &qrdbservice.VerifyResult{ExpectedChecksum: "c1", Errors: []string{"main backup checksum mismatch"}}, vr)

	_, err = p.VerifyBackup(ctx, "missing")
	var notFound *qrdbservice.BackupNotFoundError
	require.True(t, errors.As(err, &notFound), "verify of an unknown ID: got %v", err)
	assert.Equal(t, "missing", notFound.ID)

	lists := durable.lists
	_, err = p.VerifyBackup(ctx, "")
	assert.True(t, errors.As(err, new(*qrdbservice.BackupEmptyIDError)), "verify of an empty ID: got %v", err)
	assert.Equal(t, lists, durable.lists, "an empty ID must never reach the manager")
	assert.Equal(t, []string{"bk-1", "bk-1"}, durable.verifies, "a refused verify must never reach the manager's verify")

	managerErr := errors.New("verify failed")
	durable.verifyErr = managerErr
	_, err = p.VerifyBackup(ctx, "bk-1")
	assert.Same(t, managerErr, err, "manager errors are returned unchanged")
	assert.Empty(t, stub.calls, "verify must not reach the node's in-memory backup service")

	p.durable = nil
	vr, err = p.VerifyBackup(ctx, "node-id")
	require.NoError(t, err)
	assert.Same(t, stub.verify, vr)
	assert.Equal(t, []string{"VerifyBackup"}, stub.calls)
	assert.Equal(t, []string{"node-id"}, stub.ids)
}

// A durable backup whose metadata cannot be read answers the read failure,
// not BackupNotFoundError, and the operation never reaches the manager.
func TestQRDBBackupServicerProxy_ReadFailureIsNotNotFound(t *testing.T) {
	readErr := errors.New("metadata read refused")
	durable := &stubDurableBackups{
		list:   []*backup.Backup{{ID: "bk-1", Shards: map[uint64]*backup.ShardSnapshot{0: {}}}},
		getErr: readErr,
	}
	p := &qrdbBackupServicerProxy{durable: durable.resolver()}
	ctx := context.Background()

	_, getErr := p.GetBackup(ctx, "bk-1")
	deleteErr := p.DeleteBackup(ctx, "bk-1")
	_, restoreErr := p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: "bk-1"})
	_, verifyErr := p.VerifyBackup(ctx, "bk-1")
	for name, err := range map[string]error{"get": getErr, "delete": deleteErr, "restore": restoreErr, "verify": verifyErr} {
		assert.ErrorIs(t, err, readErr, name)
		assert.False(t, errors.As(err, new(*qrdbservice.BackupNotFoundError)), "%s: a read failure must not answer not found: %v", name, err)
	}
	assert.Empty(t, durable.deletes, "a failed read must never reach the manager's delete")
	assert.Empty(t, durable.restores, "a failed read must never reach the manager's restore")
	assert.Empty(t, durable.verifies, "a failed read must never reach the manager's verify")
}

func TestQRDBBackupOverQuicBaaSGRPC_RefusesNonDurableCreate(t *testing.T) {
	srv := withTempServer(t)
	require.NoError(t, srv.initStandaloneQRDBNode())
	t.Cleanup(func() { _ = srv.stopQRDBNode() })

	client := serveQuicBaaSQRDBOverTCP(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.BackupCreate(ctx, &qrdbv1.BackupCreateRequest{})
	require.Error(t, err)
	assert.Equal(t, codes.Unimplemented, status.Code(err), "non-durable create: %v", err)
	assert.Contains(t, status.Convert(err).Message(), "would not survive a restart")

	_, err = client.BackupCreate(ctx, &qrdbv1.BackupCreateRequest{Destination: t.TempDir()})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "create with a destination: %v", err)

	resp, err := client.BackupList(ctx, &emptypb.Empty{})
	require.NoError(t, err)
	assert.Empty(t, resp.GetBackups(), "a refused create must not leave a backup behind")
}

// TestQRDBBackupServicerProxy_RejectsPathEscapingIDs pins that an ID that is
// not a single path component is refused as InvalidArgument before the
// durable manager is called, on every by-ID operation.
func TestQRDBBackupServicerProxy_RejectsPathEscapingIDs(t *testing.T) {
	stub := &stubBackupServicer{}
	durable := &stubDurableBackups{
		list: []*backup.Backup{{ID: "bk-1"}},
		data: map[string]bool{"../x": true, "a/b": true, "..": true},
	}
	p := &qrdbBackupServicerProxy{resolve: func() qrdbservice.BackupServicer { return stub }, durable: durable.resolver()}
	ctx := context.Background()

	for _, id := range []string{"../x", "a/b", ".."} {
		checkRefused := func(op string, err error) {
			t.Helper()
			var invalid *qrdbBackupInvalidIDError
			require.True(t, errors.As(err, &invalid), "%s of %q: got %v", op, id, err)
			assert.Equal(t, errclass.InvalidArgument, invalid.ErrorClass())
		}
		_, err := p.GetBackup(ctx, id)
		checkRefused("get", err)
		checkRefused("delete", p.DeleteBackup(ctx, id))
		_, err = p.RestoreBackup(ctx, qrdbservice.RestoreOptions{BackupID: id, ValidateFirst: true})
		checkRefused("restore", err)
		_, err = p.VerifyBackup(ctx, id)
		checkRefused("verify", err)
	}
	assert.Zero(t, durable.lists, "no invalid ID may reach the manager's GetBackup")
	assert.Empty(t, durable.deletes)
	assert.Empty(t, durable.restores)
	assert.Empty(t, durable.verifies)
	assert.Empty(t, stub.calls)
}

// countBackupFiles counts the regular files under dir; a missing dir holds none.
func countBackupFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	require.NoError(t, err)
	return n
}

// TestQRDBBackupServicerProxy_CreateGuardRefusesBeforeManager pins that a
// create guard's refusal stops the create before the durable manager.
func TestQRDBBackupServicerProxy_CreateGuardRefusesBeforeManager(t *testing.T) {
	durable := &stubDurableBackups{created: &backup.Backup{ID: "bk-1"}}
	p := &qrdbBackupServicerProxy{
		durable:     durable.resolver(),
		createGuard: func() error { return &qrdbBackupEncryptionKeyMissingError{} },
	}
	_, err := p.CreateBackup(context.Background(), qrdbservice.BackupOptions{})
	require.True(t, errors.As(err, new(*qrdbBackupEncryptionKeyMissingError)), "got %v", err)
	assert.Equal(t, errclass.FailedPrecondition, errclass.Classify(err))
	assert.Empty(t, durable.creates)
}

// TestQRDBBackupServicerProxy_CreateRefusesEncryptionWithoutKey pins that a
// node configured for AES-256-GCM backups without a key refuses a network
// create instead of writing a plaintext backup, and that a node configured
// for no encryption still creates.
func TestQRDBBackupServicerProxy_CreateRefusesEncryptionWithoutKey(t *testing.T) {
	srv := newBackupTestServer(t)
	srv.config.Backup.DefaultEncryption = "aes-256-gcm"
	srv.config.Backup.EncryptionKey = ""
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })
	ctx := context.Background()
	storeDir := filepath.Join(srv.config.Storage.DataDir, "backups")

	_, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.True(t, errors.As(err, new(*qrdbBackupEncryptionKeyMissingError)), "got %v", err)
	assert.Equal(t, errclass.FailedPrecondition, errclass.Classify(err))
	assert.Zero(t, countBackupFiles(t, storeDir), "a refused create must write no object")

	srv.config.Backup.DefaultEncryption = "none"
	info, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{})
	require.NoError(t, err)
	assert.NotEmpty(t, info.ID)
	assert.Positive(t, countBackupFiles(t, storeDir))
}

// TestQRDBBackupServicerProxy_MockManagerIsNotDurable pins that a manager on
// the in-memory mock backend is not used as the durable network sink: a
// create is refused as not durable.
func TestQRDBBackupServicerProxy_MockManagerIsNotDurable(t *testing.T) {
	srv := newBackupTestServer(t)
	srv.config.Backup.StorageBackend = "mock"
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })
	require.NotNil(t, srv.GetBackupManager())

	_, err := newQRDBBackupServicerProxy(srv).CreateBackup(context.Background(), qrdbservice.BackupOptions{})
	require.True(t, errors.As(err, new(*qrdbBackupNotDurableError)), "got %v", err)
}

// TestQRDBBackupServicerProxy_ValidateFirstStorageErrorIsNotChecksumMismatch
// pins that a ValidateFirst restore whose verification could not read the
// backup answers the storage failure, not a checksum mismatch.
func TestQRDBBackupServicerProxy_ValidateFirstStorageErrorIsNotChecksumMismatch(t *testing.T) {
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1", Checksum: "c1", Shards: map[uint64]*backup.ShardSnapshot{0: {}}}}}
	p := &qrdbBackupServicerProxy{durable: durable.resolver()}
	cause := errors.New("access denied")
	durable.verify = &backup.VerificationResult{Valid: false, ChecksumValid: false, StorageError: cause, Errors: []string{"download error: access denied"}}

	_, err := p.RestoreBackup(context.Background(), qrdbservice.RestoreOptions{BackupID: "bk-1", ValidateFirst: true})
	require.Error(t, err)
	assert.False(t, errors.As(err, new(*qrdbservice.BackupChecksumMismatchError)), "a storage failure is not a checksum mismatch: %v", err)
	var restoreErr *qrdbservice.BackupRestoreError
	require.True(t, errors.As(err, &restoreErr), "got %v", err)
	assert.Equal(t, "bk-1", restoreErr.BackupID)
	assert.ErrorIs(t, err, cause)
	assert.Empty(t, durable.restores)
}

// TestQRDBBackupServicerProxy_ListIncompleteIsAnError pins that a durable
// list missing backups whose metadata could not be read fails as
// Unavailable instead of answering a partial list.
func TestQRDBBackupServicerProxy_ListIncompleteIsAnError(t *testing.T) {
	durable := &stubDurableBackups{list: []*backup.Backup{{ID: "bk-1"}, {ID: "bk-2"}}, listTotal: 3}
	p := &qrdbBackupServicerProxy{durable: durable.resolver()}

	got, err := p.ListBackups(context.Background())
	assert.Nil(t, got)
	var incomplete *qrdbBackupListIncompleteError
	require.True(t, errors.As(err, &incomplete), "got %v", err)
	assert.Equal(t, 2, incomplete.Listed)
	assert.Equal(t, 3, incomplete.Total)
	assert.Equal(t, errclass.Unavailable, errclass.Classify(err))
}

// TestQRDBBackupServicerProxy_CreateCompressionHonouredOrRefused pins that a
// requested compression other than the manager's is refused and writes no
// object, and that the manager's own compression is honoured.
func TestQRDBBackupServicerProxy_CreateCompressionHonouredOrRefused(t *testing.T) {
	srv := newBackupTestServer(t)
	srv.config.Backup.DefaultCompression = "zstd"
	startBackupTestNode(t, srv)
	require.NoError(t, srv.startBackupManager())
	t.Cleanup(func() { _ = srv.stopBackupManager() })
	ctx := context.Background()
	storeDir := filepath.Join(srv.config.Storage.DataDir, "backups")

	_, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{Compression: qrdbservice.CompressionNone})
	var optErr *qrdbBackupOptionUnsupportedError
	require.True(t, errors.As(err, &optErr), "got %v", err)
	assert.Equal(t, "compression", optErr.Option)
	assert.Zero(t, countBackupFiles(t, storeDir), "a refused create must write no object")

	info, err := newQRDBBackupServicerProxy(srv).CreateBackup(ctx, qrdbservice.BackupOptions{Compression: qrdbservice.CompressionType("zstd")})
	require.NoError(t, err)
	assert.NotEmpty(t, info.ID)
}
