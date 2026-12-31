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

package grpc

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/backup"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// fakeBackupServer records the backup RPCs it receives. A non-OK code makes
// every RPC fail with that code.
type fakeBackupServer struct {
	pb.UnimplementedQuicBaaSServer
	code codes.Code

	calls       int
	lastCreate  *pb.CreateBackupRequest
	lastList    *pb.ListBackupsRequest
	lastRestore *pb.RestoreBackupRequest
	lastDelete  *pb.DeleteBackupRequest
	lastVerify  *pb.VerifyBackupRequest
	backups     []*pb.BackupInfo
	deleteResp  *pb.DeleteBackupResponse
	verifyResp  *pb.VerifyBackupResponse

	// pageSize, when positive, is the largest page ListBackups answers.
	pageSize int
	// stuckToken, when set, is the next_token of every page.
	stuckToken string
	listLimits []int32
	listTokens []string
}

func (f *fakeBackupServer) fail() error {
	f.calls++
	if f.code != codes.OK {
		return status.Error(f.code, "refused")
	}
	return nil
}

func (f *fakeBackupServer) CreateBackup(_ context.Context, req *pb.CreateBackupRequest) (*pb.CreateBackupResponse, error) {
	f.lastCreate = req
	if err := f.fail(); err != nil {
		return nil, err
	}
	return &pb.CreateBackupResponse{BackupId: "b-1", Size: 4096, Timestamp: backupCreatedAt.UnixNano()}, nil
}

func (f *fakeBackupServer) ListBackups(_ context.Context, req *pb.ListBackupsRequest) (*pb.ListBackupsResponse, error) {
	f.lastList = req
	if err := f.fail(); err != nil {
		return nil, err
	}
	f.listLimits = append(f.listLimits, req.GetLimit())
	f.listTokens = append(f.listTokens, req.GetContinuationToken())
	if f.stuckToken != "" {
		return &pb.ListBackupsResponse{Backups: f.backups, NextToken: f.stuckToken}, nil
	}
	if f.pageSize <= 0 {
		return &pb.ListBackupsResponse{Backups: f.backups}, nil
	}
	start := 0
	for i, b := range f.backups {
		if b.GetBackupId() == req.GetContinuationToken() {
			start = i + 1
		}
	}
	size := f.pageSize
	if limit := int(req.GetLimit()); limit > 0 && limit < size {
		size = limit
	}
	end := min(start+size, len(f.backups))
	resp := &pb.ListBackupsResponse{Backups: f.backups[start:end]}
	if end < len(f.backups) {
		resp.NextToken = f.backups[end-1].GetBackupId()
	}
	return resp, nil
}

func (f *fakeBackupServer) RestoreBackup(_ context.Context, req *pb.RestoreBackupRequest) (*pb.RestoreBackupResponse, error) {
	f.lastRestore = req
	if err := f.fail(); err != nil {
		return nil, err
	}
	return &pb.RestoreBackupResponse{
		BackupId:     req.GetBackupId(),
		KeysRestored: 7,
		Duration:     int64(3 * time.Second),
	}, nil
}

func (f *fakeBackupServer) DeleteBackup(_ context.Context, req *pb.DeleteBackupRequest) (*pb.DeleteBackupResponse, error) {
	f.lastDelete = req
	if err := f.fail(); err != nil {
		return nil, err
	}
	if f.deleteResp != nil {
		return f.deleteResp, nil
	}
	return &pb.DeleteBackupResponse{Success: true}, nil
}

func (f *fakeBackupServer) VerifyBackup(_ context.Context, req *pb.VerifyBackupRequest) (*pb.VerifyBackupResponse, error) {
	f.lastVerify = req
	if err := f.fail(); err != nil {
		return nil, err
	}
	if f.verifyResp != nil {
		return f.verifyResp, nil
	}
	return &pb.VerifyBackupResponse{Valid: true, ChecksumValid: true, Message: "ok"}, nil
}

// newBackupClient serves fake on a bufconn listener and returns the real SDK
// backup client over the gRPC transport.
func newBackupClient(t *testing.T, fake *fakeBackupServer) (backup.Client, *Transport) {
	t.Helper()
	srv := newHandlerServer(t, func(s *grpc.Server) {
		pb.RegisterQuicBaaSServer(s, fake)
	})
	tr := &Transport{cfg: &transport.Config{Timeout: 5 * time.Second}, conn: srv.dial(t)}
	return backup.NewClient(tr), tr
}

var backupCreatedAt = time.Date(2026, 12, 2, 9, 30, 0, 7, time.UTC)

// A backup to the node's configured storage (the request the client sends
// for an empty BackupRequest) reaches CreateBackup, and its answer maps
// onto the SDK response.
func TestBackupHandler_CreateWritesABackup(t *testing.T) {
	fake := &fakeBackupServer{}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Create(context.Background(), &backup.BackupRequest{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if fake.lastCreate == nil {
		t.Fatal("Create did not reach CreateBackup")
	}
	if resp.BackupID != "b-1" || resp.Size != 4096 || resp.Status != backupCreateCompleted || !resp.CreatedAt.Equal(backupCreatedAt) {
		t.Errorf("Create = %+v, want b-1, 4096 bytes, %s, created %v", resp, backupCreateCompleted, backupCreatedAt)
	}
}

func TestBackupHandler_RestoreCarriesTheBackupID(t *testing.T) {
	fake := &fakeBackupServer{}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Restore(context.Background(), &backup.RestoreRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fake.lastRestore.GetBackupId(); got != "b-42" {
		t.Errorf("RestoreBackup backup_id = %q, want b-42", got)
	}
	// RestoreBackup answers once the restore has finished, so the handler
	// reports it completed at full progress; the gRPC RPC carries no job id.
	want := &backup.RestoreResponse{Restored: true, Status: backupRestoreCompleted, Progress: 100}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("Restore = %+v, want %+v", resp, want)
	}
}

func TestBackupHandler_ListMapsEveryBackup(t *testing.T) {
	created := time.Date(2026, 10, 19, 12, 0, 0, 5, time.UTC)
	fake := &fakeBackupServer{backups: []*pb.BackupInfo{
		{BackupId: "b-1", Size: 1024, Timestamp: created.UnixNano(), Encryption: pb.EncryptionType_ENCRYPTION_TYPE_AES256},
		{BackupId: "b-2", Size: 2048, Encryption: pb.EncryptionType_ENCRYPTION_TYPE_NONE},
	}}
	client, _ := newBackupClient(t, fake)

	resp, err := client.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if fake.lastList.GetLimit() != 0 || fake.lastList.GetContinuationToken() != "" {
		t.Errorf("ListBackups must ask for every backup, got %+v", fake.lastList)
	}
	// The service list response the client reads has no encryption field, so
	// Encrypted stays false on every transport.
	// A backup with no timestamp has the zero CreatedAt.
	want := []backup.BackupInfo{
		{ID: "b-1", Size: 1024, CreatedAt: created},
		{ID: "b-2", Size: 2048},
	}
	if len(resp.Backups) != len(want) {
		t.Fatalf("List = %+v, want %+v", resp, want)
	}
	for i, got := range resp.Backups {
		w := want[i]
		if got.ID != w.ID || got.Size != w.Size || got.Encrypted != w.Encrypted || !got.CreatedAt.Equal(w.CreatedAt) {
			t.Errorf("List[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func listBackups(t *testing.T, tr *Transport, req *service.ListBackupsRequest) (*service.ListBackupsResponse, error) {
	t.Helper()
	resp, err := tr.Request(context.Background(), "quicbaas.Backup", "List", req)
	if err != nil {
		return nil, err
	}
	list, ok := resp.(*service.ListBackupsResponse)
	if !ok {
		t.Fatalf("List answered %T, want *service.ListBackupsResponse", resp)
	}
	return list, nil
}

func backupIDs(list *service.ListBackupsResponse) []string {
	ids := make([]string, 0, len(list.Backups))
	for _, b := range list.Backups {
		ids = append(ids, b.BackupID)
	}
	return ids
}

func TestBackupHandler_ListCarriesTheLimit(t *testing.T) {
	fake := &fakeBackupServer{backups: []*pb.BackupInfo{{BackupId: "b-1"}, {BackupId: "b-2"}}}
	_, tr := newBackupClient(t, fake)

	if _, err := listBackups(t, tr, &service.ListBackupsRequest{Limit: 2}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := fake.lastList.GetLimit(); got != 2 {
		t.Errorf("ListBackups limit = %d, want 2", got)
	}
}

// The service's list response has no field for the wire's next_token, so the
// handler reads the pages it announces.
func TestBackupHandler_ListReadsTheNextPages(t *testing.T) {
	for _, tc := range []struct {
		name       string
		limit      uint64
		wantIDs    []string
		wantLimits []int32
		wantTokens []string
	}{
		{"every backup", 0, []string{"b-1", "b-2", "b-3", "b-4", "b-5"}, []int32{0, 0, 0}, []string{"", "b-2", "b-4"}},
		{"up to the limit", 3, []string{"b-1", "b-2", "b-3"}, []int32{3, 1}, []string{"", "b-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeBackupServer{pageSize: 2, backups: []*pb.BackupInfo{
				{BackupId: "b-1"}, {BackupId: "b-2"}, {BackupId: "b-3"}, {BackupId: "b-4"}, {BackupId: "b-5"},
			}}
			_, tr := newBackupClient(t, fake)

			list, err := listBackups(t, tr, &service.ListBackupsRequest{Limit: tc.limit})
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if got := backupIDs(list); !reflect.DeepEqual(got, tc.wantIDs) {
				t.Errorf("List = %v, want %v", got, tc.wantIDs)
			}
			if !reflect.DeepEqual(fake.listLimits, tc.wantLimits) || !reflect.DeepEqual(fake.listTokens, tc.wantTokens) {
				t.Errorf("ListBackups limits %v and tokens %q, want %v and %q", fake.listLimits, fake.listTokens, tc.wantLimits, tc.wantTokens)
			}
		})
	}
}

func TestBackupHandler_ListRefusesARepeatedToken(t *testing.T) {
	fake := &fakeBackupServer{stuckToken: "b-1", backups: []*pb.BackupInfo{{BackupId: "b-1"}}}
	_, tr := newBackupClient(t, fake)

	if _, err := listBackups(t, tr, &service.ListBackupsRequest{}); err == nil || !strings.Contains(err.Error(), "next_token") {
		t.Errorf("List with a repeated token gave %v, want an error that names next_token", err)
	}
}

func TestBackupHandler_ListRefusesAPageTheWireCannotCarry(t *testing.T) {
	for field, req := range map[string]*service.ListBackupsRequest{
		"offset": {Limit: 2, Offset: 4},
		"limit":  {Limit: math.MaxInt32 + 1},
	} {
		fake := &fakeBackupServer{}
		_, tr := newBackupClient(t, fake)
		_, err := listBackups(t, tr, req)
		if !errors.IsInvalidInput(err) || !strings.Contains(err.Error(), field) {
			t.Errorf("List %+v gave %v, want invalid input that names %s", req, err, field)
		}
		if fake.calls != 0 {
			t.Errorf("a refused %s reached the server %d times", field, fake.calls)
		}
	}
}

// Create's required destination and Restore's source have no field on the
// gRPC wire; the handler refuses them rather than dropping them unseen.
func TestBackupHandler_RefusesFieldsTheWireCannotCarry(t *testing.T) {
	fake := &fakeBackupServer{}
	client, _ := newBackupClient(t, fake)
	ctx := context.Background()

	if _, err := client.Create(ctx, &backup.BackupRequest{Destination: "/backups", Compress: true}); !errors.IsInvalidInput(err) {
		t.Errorf("Create with a destination gave %v, want invalid input", err)
	}
	if _, err := client.Restore(ctx, &backup.RestoreRequest{BackupID: "b-1", Source: "/backups/b-1"}); !errors.IsInvalidInput(err) {
		t.Errorf("Restore with a source gave %v, want invalid input", err)
	}
	if fake.calls != 0 {
		t.Errorf("a refused request reached the server %d times", fake.calls)
	}
}

func TestBackupHandler_MapsServerRefusals(t *testing.T) {
	codesToPredicates := map[codes.Code]func(error) bool{
		codes.InvalidArgument:  errors.IsInvalidInput,
		codes.NotFound:         errors.IsNotFound,
		codes.PermissionDenied: errors.IsForbidden,
	}
	for code, is := range codesToPredicates {
		client, _ := newBackupClient(t, &fakeBackupServer{code: code})
		if _, err := client.Restore(context.Background(), &backup.RestoreRequest{BackupID: "b-1"}); !is(err) {
			t.Errorf("Restore answering %s gave %v", code, err)
		}
		if _, err := client.List(context.Background()); !is(err) {
			t.Errorf("List answering %s gave %v", code, err)
		}
		if _, err := client.Create(context.Background(), &backup.BackupRequest{}); !is(err) {
			t.Errorf("Create answering %s gave %v", code, err)
		}
	}
}

func TestBackupHandler_RefusesUnknownMethodsAndRequestTypes(t *testing.T) {
	fake := &fakeBackupServer{}
	_, tr := newBackupClient(t, fake)
	ctx := context.Background()

	if _, err := tr.Request(ctx, "quicbaas.Backup", "Purge", &backup.RestoreRequest{}); !errors.IsUnimplemented(err) {
		t.Errorf("an unknown backup method gave %v, want unimplemented", err)
	}
	if _, err := tr.Request(ctx, "quicbaas.Backup", "Restore", &backup.BackupRequest{}); !errors.IsInvalidInput(err) {
		t.Errorf("a mistyped Restore request gave %v, want invalid input", err)
	}
	if fake.calls != 0 {
		t.Errorf("a refused request reached the server %d times", fake.calls)
	}
}

func TestBackupHandler_CarriesEveryVerb(t *testing.T) {
	iface := reflect.TypeOf((*backup.Client)(nil)).Elem()
	declared := make(map[string]bool, iface.NumMethod())
	for i := 0; i < iface.NumMethod(); i++ {
		verb := iface.Method(i).Name
		declared[verb] = true
		if _, ok := backupMethodMap[verb]; !ok {
			t.Errorf("the gRPC transport does not route backup.%s", verb)
		}
	}
	for method := range backupMethodMap {
		if !declared[method] {
			t.Errorf("the gRPC transport routes %q, which the SDK interface does not declare", method)
		}
	}
	for _, name := range []string{"quicbaas.Backup", "Backup"} {
		if !isBackupService(name) {
			t.Errorf("isBackupService(%q) = false", name)
		}
	}
	if isBackupService("quicbaas.Cache") {
		t.Error("isBackupService claims the Cache service")
	}
}

func TestBackupHandler_DeleteCarriesTheBackupID(t *testing.T) {
	fake := &fakeBackupServer{}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Delete(context.Background(), &backup.DeleteRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := fake.lastDelete.GetBackupId(); got != "b-42" {
		t.Errorf("DeleteBackup backup_id = %q, want b-42", got)
	}
	if want := (&backup.DeleteResponse{Deleted: true}); !reflect.DeepEqual(resp, want) {
		t.Errorf("Delete = %+v, want %+v", resp, want)
	}
}

func TestBackupHandler_DeleteNotDeletedReachesTheCaller(t *testing.T) {
	fake := &fakeBackupServer{deleteResp: &pb.DeleteBackupResponse{Success: false}}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Delete(context.Background(), &backup.DeleteRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if resp.Deleted {
		t.Errorf("Delete = %+v, want Deleted false", resp)
	}
}

func TestBackupHandler_VerifyCarriesTheBackupID(t *testing.T) {
	fake := &fakeBackupServer{}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Verify(context.Background(), &backup.VerifyRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := fake.lastVerify.GetBackupId(); got != "b-42" {
		t.Errorf("VerifyBackup backup_id = %q, want b-42", got)
	}
	// A valid backup reports no issues, whatever the message says.
	if want := (&backup.VerifyResponse{Valid: true, ChecksumMatch: true}); !reflect.DeepEqual(resp, want) {
		t.Errorf("Verify = %+v, want %+v", resp, want)
	}
}

func TestBackupHandler_VerifyInvalidReachesTheCaller(t *testing.T) {
	fake := &fakeBackupServer{verifyResp: &pb.VerifyBackupResponse{Valid: false, ChecksumValid: false, Message: "checksum mismatch"}}
	client, _ := newBackupClient(t, fake)

	resp, err := client.Verify(context.Background(), &backup.VerifyRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Verify of an invalid backup: %v, want an answer", err)
	}
	want := &backup.VerifyResponse{Valid: false, ChecksumMatch: false, Issues: []string{"checksum mismatch"}}
	if !reflect.DeepEqual(resp, want) {
		t.Errorf("Verify = %+v, want %+v", resp, want)
	}

	fake.verifyResp = &pb.VerifyBackupResponse{Valid: false, ChecksumValid: true}
	resp, err = client.Verify(context.Background(), &backup.VerifyRequest{BackupID: "b-42"})
	if err != nil {
		t.Fatalf("Verify of an invalid backup with no message: %v", err)
	}
	if want := (&backup.VerifyResponse{ChecksumMatch: true}); !reflect.DeepEqual(resp, want) {
		t.Errorf("Verify = %+v, want %+v", resp, want)
	}
}

func TestBackupHandler_DeleteVerifyMapServerRefusals(t *testing.T) {
	codesToPredicates := map[codes.Code]func(error) bool{
		codes.InvalidArgument:  errors.IsInvalidInput,
		codes.NotFound:         errors.IsNotFound,
		codes.PermissionDenied: errors.IsForbidden,
	}
	for code, is := range codesToPredicates {
		client, _ := newBackupClient(t, &fakeBackupServer{code: code})
		if _, err := client.Delete(context.Background(), &backup.DeleteRequest{BackupID: "b-1"}); !is(err) {
			t.Errorf("Delete answering %s gave %v", code, err)
		}
		if _, err := client.Verify(context.Background(), &backup.VerifyRequest{BackupID: "b-1"}); !is(err) {
			t.Errorf("Verify answering %s gave %v", code, err)
		}
	}
}
