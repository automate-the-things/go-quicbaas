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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
)

// fakeBackupNode is a QuicBaaS gRPC server that records every backup request
// it receives and answers with the values or error a test sets.
type fakeBackupNode struct {
	pb.UnimplementedQuicBaaSServer

	mu sync.Mutex

	createReqs  []*pb.CreateBackupRequest
	listReqs    []*pb.ListBackupsRequest
	restoreReqs []*pb.RestoreBackupRequest
	deleteReqs  []*pb.DeleteBackupRequest
	verifyReqs  []*pb.VerifyBackupRequest

	createResp  *pb.CreateBackupResponse
	listResp    *pb.ListBackupsResponse
	restoreResp *pb.RestoreBackupResponse
	deleteResp  *pb.DeleteBackupResponse
	verifyResp  *pb.VerifyBackupResponse

	// deleteAuth is the authorization metadata of the last delete.
	deleteAuth []string

	// err, when set, is the answer to every call.
	err error
}

func (f *fakeBackupNode) CreateBackup(_ context.Context, req *pb.CreateBackupRequest) (*pb.CreateBackupResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createReqs = append(f.createReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.createResp, nil
}

func (f *fakeBackupNode) ListBackups(_ context.Context, req *pb.ListBackupsRequest) (*pb.ListBackupsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listReqs = append(f.listReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.listResp, nil
}

func (f *fakeBackupNode) RestoreBackup(_ context.Context, req *pb.RestoreBackupRequest) (*pb.RestoreBackupResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restoreReqs = append(f.restoreReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.restoreResp, nil
}

func (f *fakeBackupNode) DeleteBackup(ctx context.Context, req *pb.DeleteBackupRequest) (*pb.DeleteBackupResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteAuth = metadata.ValueFromIncomingContext(ctx, "authorization")
	f.deleteReqs = append(f.deleteReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.deleteResp, nil
}

func (f *fakeBackupNode) VerifyBackup(_ context.Context, req *pb.VerifyBackupRequest) (*pb.VerifyBackupResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyReqs = append(f.verifyReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return f.verifyResp, nil
}

// calls returns how many requests of each kind the node received.
func (f *fakeBackupNode) calls() (create, list, restore, del, verify int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.createReqs), len(f.listReqs), len(f.restoreReqs), len(f.deleteReqs), len(f.verifyReqs)
}

// created, listed, restored, deleted and verified return copies of the
// requests the node received.
func (f *fakeBackupNode) created() []*pb.CreateBackupRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.CreateBackupRequest(nil), f.createReqs...)
}

func (f *fakeBackupNode) listed() []*pb.ListBackupsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.ListBackupsRequest(nil), f.listReqs...)
}

func (f *fakeBackupNode) restored() []*pb.RestoreBackupRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.RestoreBackupRequest(nil), f.restoreReqs...)
}

func (f *fakeBackupNode) deleted() []*pb.DeleteBackupRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.DeleteBackupRequest(nil), f.deleteReqs...)
}

func (f *fakeBackupNode) verified() []*pb.VerifyBackupRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.VerifyBackupRequest(nil), f.verifyReqs...)
}

// writeLoopbackServerCert writes a self-signed certificate for 127.0.0.1 to
// dir and returns the certificate path and the server's key pair.
func writeLoopbackServerCert(t *testing.T, dir string) (string, tls.Certificate) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1668),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	certPath := filepath.Join(dir, "node-ca.pem")
	require.NoError(t, os.WriteFile(certPath, certPEM, 0o600))
	privDER, err := x509.MarshalECPrivateKey(priv)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return certPath, pair
}

// startFakeBackupNode serves node on a loopback TLS listener and points the
// command's globals at it: --address, --tls-ca with the node's certificate,
// and no stored session. It returns the backup client the command builds.
func startFakeBackupNode(t *testing.T, node *fakeBackupNode) BackupClient {
	t.Helper()
	dir := t.TempDir()
	caPath, pair := writeLoopbackServerCert(t, dir)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpclib.NewServer(grpclib.Creds(credentials.NewServerTLSFromCert(&pair)))
	pb.RegisterQuicBaaSServer(server, node)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	origAddress, origCA, origCert, origKey := address, tlsCA, tlsCert, tlsKey
	origTimeout, origTokenFile := globalTimeout, authTokenFile
	t.Cleanup(func() {
		address, tlsCA, tlsCert, tlsKey = origAddress, origCA, origCert, origKey
		globalTimeout, authTokenFile = origTimeout, origTokenFile
	})
	address = listener.Addr().String()
	tlsCA = caPath
	tlsCert, tlsKey = "", ""
	globalTimeout = 10 * time.Second
	authTokenFile = filepath.Join(dir, "no-session.json")

	client, err := createGRPCBackupClient()
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestGRPCBackupAdapter_CreateSendsWireValues(t *testing.T) {
	for backupType, want := range map[string]pb.BackupType{
		"":            pb.BackupType_BACKUP_TYPE_FULL,
		"full":        pb.BackupType_BACKUP_TYPE_FULL,
		"incremental": pb.BackupType_BACKUP_TYPE_INCREMENTAL,
	} {
		t.Run("type "+backupType, func(t *testing.T) {
			node := &fakeBackupNode{createResp: &pb.CreateBackupResponse{
				BackupId: "bk-node", Duration: int64(1500 * time.Millisecond),
			}}
			client := startFakeBackupNode(t, node)

			resp, err := client.CreateBackup(context.Background(), &BackupCreateRequest{BackupType: backupType})
			require.NoError(t, err)
			assert.Equal(t, 1500*time.Millisecond, resp.Duration, "the wire duration is in nanoseconds")
			reqs := node.created()
			require.Len(t, reqs, 1)
			assert.Equal(t, want, reqs[0].GetBackupType())
			assert.Equal(t, pb.CompressionType_COMPRESSION_TYPE_UNSPECIFIED, reqs[0].GetCompression())
			assert.Equal(t, pb.EncryptionType_ENCRYPTION_TYPE_UNSPECIFIED, reqs[0].GetEncryption())
		})
	}
}

// TestGRPCBackupDuration_ReadsTheProtoUnit holds the duration conversion to
// the unit the proto gives for both duration fields.
func TestGRPCBackupDuration_ReadsTheProtoUnit(t *testing.T) {
	proto, err := os.ReadFile(filepath.Join("..", "..", "api", "proto", "quicbaas.proto"))
	require.NoError(t, err)
	durationField := regexp.MustCompile(`^int64\s+duration\s*=\s*\d+\s*;`)
	for _, message := range []string{"CreateBackupResponse", "RestoreBackupResponse"} {
		t.Run(message, func(t *testing.T) {
			_, body, found := strings.Cut(string(proto), "\nmessage "+message+" {")
			require.True(t, found, "the proto has no message %s", message)
			body, _, found = strings.Cut(body, "\n}")
			require.True(t, found, "message %s has no end", message)

			// comment is the comment block directly above the current line.
			var comment string
			for _, line := range strings.Split(body, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "//") {
					comment += line + "\n"
					continue
				}
				if durationField.MatchString(line) {
					assert.Contains(t, strings.ToLower(comment+line), "nanoseconds")
					return
				}
				comment = ""
			}
			t.Fatalf("message %s has no duration field", message)
		})
	}
	assert.Equal(t, 1500*time.Millisecond, grpcBackupDuration(1_500_000_000))
}

func TestGRPCBackupAdapter_CreateRefusesWhatTheNodeCannotDo(t *testing.T) {
	tests := map[string]*BackupCreateRequest{
		"zstd":           {Compression: "zstd"},
		"gzip":           {Compression: "gzip"},
		"aes256":         {Encryption: "aes256"},
		"storage path":   {StoragePath: "/mnt/backups"},
		"storage type":   {StorageType: "s3"},
		"storage config": {StorageConfig: map[string]interface{}{"bucket": "b"}},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			node := &fakeBackupNode{createResp: &pb.CreateBackupResponse{BackupId: "bk-node"}}
			client := startFakeBackupNode(t, node)

			resp, err := client.CreateBackup(context.Background(), req)
			var cliErr *BackupCLIError
			require.ErrorAs(t, err, &cliErr)
			assert.Contains(t, err.Error(), "is not supported")
			assert.Nil(t, resp)
			assert.Empty(t, node.created(), "a refused create must not reach the node")
		})
	}
}

// TestGRPCBackupClient_SendsTheStoredSession checks that the backup client
// authenticates as every other gRPC command does.
func TestGRPCBackupClient_SendsTheStoredSession(t *testing.T) {
	node := &fakeBackupNode{deleteResp: &pb.DeleteBackupResponse{Success: true}}
	startFakeBackupNode(t, node)
	authTokenFile = writeValidTokenFile(t)
	token := loadStoredAuthToken()
	require.NotEmpty(t, token)

	client, err := createGRPCBackupClient()
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	_, err = client.DeleteBackup(context.Background(), &BackupDeleteRequest{BackupID: "bk-1"})
	require.NoError(t, err)

	node.mu.Lock()
	defer node.mu.Unlock()
	assert.Equal(t, []string{"Bearer " + token}, node.deleteAuth)
}

func TestGRPCBackupAdapter_ServerErrorIsAnError(t *testing.T) {
	ops := map[string]func(BackupClient) error{
		"create": func(c BackupClient) error {
			_, err := c.CreateBackup(context.Background(), &BackupCreateRequest{})
			return err
		},
		"list": func(c BackupClient) error {
			_, err := c.ListBackups(context.Background(), &BackupListRequest{Limit: 5})
			return err
		},
		"restore": func(c BackupClient) error {
			_, err := c.RestoreBackup(context.Background(), &BackupRestoreRequest{BackupID: "bk-1"})
			return err
		},
		"delete": func(c BackupClient) error {
			_, err := c.DeleteBackup(context.Background(), &BackupDeleteRequest{BackupID: "bk-1"})
			return err
		},
		"verify": func(c BackupClient) error {
			_, err := c.VerifyBackup(context.Background(), &BackupVerifyRequest{BackupID: "bk-1"})
			return err
		},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			node := &fakeBackupNode{err: status.Error(codes.NotFound, "backup bk-1 not found")}
			client := startFakeBackupNode(t, node)

			err := op(client)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not found")
			create, list, restore, del, verify := node.calls()
			assert.Equal(t, 1, create+list+restore+del+verify, "the node received exactly one request")
		})
	}
}

func TestGRPCBackupAdapter_CreateIsNotRetried(t *testing.T) {
	node := &fakeBackupNode{err: status.Error(codes.Internal, "snapshot failed")}
	client := startFakeBackupNode(t, node)

	_, err := client.CreateBackup(context.Background(), &BackupCreateRequest{BackupType: "full"})
	require.Error(t, err)
	create, _, _, _, _ := node.calls()
	assert.Equal(t, 1, create, "a failed create runs once on the node")
}

func TestGRPCBackupAdapter_RestoreIsNotRetried(t *testing.T) {
	node := &fakeBackupNode{err: status.Error(codes.DeadlineExceeded, "restore still running")}
	client := startFakeBackupNode(t, node)

	_, err := client.RestoreBackup(context.Background(), &BackupRestoreRequest{BackupID: "bk-1"})
	require.Error(t, err)
	_, _, restore, _, _ := node.calls()
	assert.Equal(t, 1, restore, "a failed restore runs once on the node")
}

func TestGRPCBackupAdapter_ListMapsUnsetToEmpty(t *testing.T) {
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	node := &fakeBackupNode{listResp: &pb.ListBackupsResponse{Backups: []*pb.BackupInfo{
		{BackupId: "bk-a", BackupType: pb.BackupType_BACKUP_TYPE_FULL, Size: 10, NumShards: 2,
			Timestamp: ts.UnixNano(), Compression: pb.CompressionType_COMPRESSION_TYPE_GZIP,
			Encryption: pb.EncryptionType_ENCRYPTION_TYPE_AES256},
		{BackupId: "bk-b", BackupType: pb.BackupType_BACKUP_TYPE_INCREMENTAL, Size: 20},
	}}}
	client := startFakeBackupNode(t, node)

	resp, err := client.ListBackups(context.Background(), &BackupListRequest{Limit: 7})
	require.NoError(t, err)
	reqs := node.listed()
	require.Len(t, reqs, 1)
	assert.Equal(t, int32(7), reqs[0].GetLimit())
	require.Len(t, resp.Backups, 2)
	assert.Equal(t, 2, resp.TotalCount)

	a, b := resp.Backups[0], resp.Backups[1]
	assert.Equal(t, "bk-a", a.ID)
	assert.Equal(t, "full", a.Type)
	assert.Equal(t, int64(10), a.Size)
	assert.Equal(t, 2, a.NumShards)
	assert.True(t, ts.Equal(a.Timestamp), "timestamp is the node's: %v", a.Timestamp)
	assert.Equal(t, "gzip", a.Compression)
	assert.Equal(t, "aes256", a.Encryption)

	assert.Equal(t, "bk-b", b.ID)
	assert.Equal(t, "incremental", b.Type)
	assert.Empty(t, b.Compression, "an unset compression is not reported as none")
	assert.Empty(t, b.Encryption, "an unset encryption is not reported as none")
}

func TestGRPCBackupAdapter_RestoreRefusesWhatTheNodeCannotDo(t *testing.T) {
	tests := map[string]*BackupRestoreRequest{
		"skip existing":  {BackupID: "bk-1", SkipExisting: true},
		"point in time":  {BackupID: "bk-1", PointInTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		"encrypt key":    {BackupID: "bk-1", EncryptionKey: "12345678901234567890123456789012"},
		"storage path":   {BackupID: "bk-1", StoragePath: "/mnt/backups"},
		"storage type":   {BackupID: "bk-1", StorageType: "s3"},
		"storage config": {BackupID: "bk-1", StorageConfig: map[string]interface{}{"bucket": "b"}},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			node := &fakeBackupNode{restoreResp: &pb.RestoreBackupResponse{BackupId: "bk-1"}}
			client := startFakeBackupNode(t, node)

			resp, err := client.RestoreBackup(context.Background(), req)
			require.Error(t, err)
			assert.Nil(t, resp)
			var cliErr *BackupCLIError
			assert.True(t, errors.As(err, &cliErr), "want a BackupCLIError, got %T", err)
			assert.Contains(t, err.Error(), "is not supported")
			_, _, restore, _, _ := node.calls()
			assert.Zero(t, restore, "a refused restore must not reach the node")
		})
	}
}

func TestGRPCBackupAdapter_DeleteReportsTheNodesAnswer(t *testing.T) {
	for _, success := range []bool{true, false} {
		node := &fakeBackupNode{deleteResp: &pb.DeleteBackupResponse{Success: success}}
		client := startFakeBackupNode(t, node)

		resp, err := client.DeleteBackup(context.Background(), &BackupDeleteRequest{BackupID: "bk-del"})
		require.NoError(t, err)
		reqs := node.deleted()
		require.Len(t, reqs, 1)
		assert.Equal(t, "bk-del", reqs[0].GetBackupId())
		assert.Equal(t, success, resp.Deleted)
	}
}

func TestGRPCBackupAdapter_VerifyMessageIsAnIssueOnlyWhenInvalid(t *testing.T) {
	node := &fakeBackupNode{verifyResp: &pb.VerifyBackupResponse{Valid: true, ChecksumValid: true, Message: "backup verified"}}
	client := startFakeBackupNode(t, node)

	resp, err := client.VerifyBackup(context.Background(), &BackupVerifyRequest{BackupID: "bk-ok"})
	require.NoError(t, err)
	reqs := node.verified()
	require.Len(t, reqs, 1)
	assert.Equal(t, "bk-ok", reqs[0].GetBackupId())
	assert.True(t, resp.Valid)
	assert.True(t, resp.ChecksumValid)
	assert.Empty(t, resp.Issues, "a valid backup has no issues")
}
