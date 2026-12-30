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
	"strconv"
	"strings"

	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// isBackupService reports whether the service name is the Backup service.
func isBackupService(name string) bool {
	svc := name
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		svc = name[idx+1:]
	}
	return svc == "Backup"
}

type backupHandlerFunc func(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error)

// backupMethodMap dispatches Backup methods onto the quicbaas.QuicBaaS
// backup RPCs: Create -> CreateBackup, List -> ListBackups,
// Restore -> RestoreBackup, Delete -> DeleteBackup and
// Verify -> VerifyBackup.
var backupMethodMap = map[string]backupHandlerFunc{
	"Create":  handleBackupCreate,
	"List":    handleBackupList,
	"Restore": handleBackupRestore,
	"Delete":  handleBackupDelete,
	"Verify":  handleBackupVerify,
}

// handleBackupRequest routes one Backup method over conn.
func handleBackupRequest(ctx context.Context, conn *grpc.ClientConn, method string, req interface{}) (interface{}, error) {
	handler, ok := backupMethodMap[method]
	if !ok {
		return nil, errors.NewUnimplemented("grpc.backup."+method, "method not exposed by the QuicBaaS backup RPCs")
	}
	return handler(ctx, pb.NewQuicBaaSClient(conn), req)
}

// handleBackupCreate takes the service's create request the backup client
// sends (a backup to the node's configured storage) and answers the
// service's create response. CreateBackup answers once the backup is
// written, so a successful call reports it completed.
func handleBackupCreate(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	const op = "grpc.backup.Create"
	if _, err := sdkRequest[service.CreateBackupRequest](op, req); err != nil {
		return nil, err
	}
	resp, err := client.CreateBackup(ctx, &pb.CreateBackupRequest{})
	if err != nil {
		return nil, convertGRPCError(err, op)
	}
	size := resp.GetSize()
	if size < 0 {
		size = 0
	}
	return &service.CreateBackupResponse{
		BackupID:  resp.GetBackupId(),
		Size:      uint64(size),
		Timestamp: resp.GetTimestamp(),
		Status:    backupCreateCompleted,
	}, nil
}

// handleBackupList takes the service's list request the backup client sends
// and answers the service's list response. The wire BackupInfo carries no
// name, description or status, so those stay empty, and the wire carries no
// total, so TotalCount is the number of backups returned.
//
// The wire continues a list from a token, not from an offset, so an offset is
// refused. The service's list response has no field for the token, so the
// pages it announces are read here, up to the request's limit.
func handleBackupList(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	const op = "grpc.backup.List"
	r, err := sdkRequest[service.ListBackupsRequest](op, req)
	if err != nil {
		return nil, err
	}
	if r.Offset != 0 {
		return nil, errors.NewInvalidInput(op, "offset is not supported over gRPC, got "+strconv.FormatUint(r.Offset, 10))
	}
	if r.Limit > math.MaxInt32 {
		return nil, errors.NewInvalidInput(op, "limit must be at most "+strconv.Itoa(math.MaxInt32)+", got "+strconv.FormatUint(r.Limit, 10))
	}

	limit := int(r.Limit)
	out := &service.ListBackupsResponse{Backups: []*service.BackupMetadata{}}
	page := &pb.ListBackupsRequest{Limit: int32(limit)}
	for {
		resp, err := client.ListBackups(ctx, page)
		if err != nil {
			return nil, convertGRPCError(err, op)
		}
		for _, info := range resp.GetBackups() {
			out.Backups = append(out.Backups, &service.BackupMetadata{
				BackupID:  info.GetBackupId(),
				Size:      uint64(max(info.GetSize(), 0)),
				Timestamp: info.GetTimestamp(),
			})
		}
		next := resp.GetNextToken()
		if next == "" || (limit > 0 && len(out.Backups) >= limit) {
			break
		}
		if next == page.GetContinuationToken() {
			return nil, errors.NewInternal(op, "the server repeated next_token "+strconv.Quote(next))
		}
		page = &pb.ListBackupsRequest{ContinuationToken: next}
		if limit > 0 {
			page.Limit = int32(limit - len(out.Backups))
		}
	}
	out.TotalCount = uint64(len(out.Backups))
	return out, nil
}

// handleBackupRestore takes the service's restore request the backup client
// sends and answers the service's restore response.
func handleBackupRestore(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	const op = "grpc.backup.Restore"
	r, err := sdkRequest[service.RestoreBackupRequest](op, req)
	if err != nil {
		return nil, err
	}
	if _, err := client.RestoreBackup(ctx, &pb.RestoreBackupRequest{BackupId: r.BackupID, TargetShards: r.TargetShards}); err != nil {
		return nil, convertGRPCError(err, op)
	}
	// RestoreBackup answers once the restore has finished.
	return &service.RestoreBackupResponse{Status: backupRestoreCompleted, Progress: 100}, nil
}

// handleBackupDelete takes the service's delete request the backup client
// sends and answers the service's delete response. The wire response
// carries no message.
func handleBackupDelete(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	const op = "grpc.backup.Delete"
	r, err := sdkRequest[service.DeleteBackupRequest](op, req)
	if err != nil {
		return nil, err
	}
	resp, err := client.DeleteBackup(ctx, &pb.DeleteBackupRequest{BackupId: r.BackupID})
	if err != nil {
		return nil, convertGRPCError(err, op)
	}
	return &service.DeleteBackupResponse{Success: resp.GetSuccess()}, nil
}

// handleBackupVerify takes the service's verify request the backup client
// sends and answers the service's verify response. An invalid backup is an
// answer: its message, when there is one, is the one issue reported.
func handleBackupVerify(ctx context.Context, client pb.QuicBaaSClient, req interface{}) (interface{}, error) {
	const op = "grpc.backup.Verify"
	r, err := sdkRequest[service.VerifyBackupRequest](op, req)
	if err != nil {
		return nil, err
	}
	resp, err := client.VerifyBackup(ctx, &pb.VerifyBackupRequest{BackupId: r.BackupID})
	if err != nil {
		return nil, convertGRPCError(err, op)
	}
	out := &service.VerifyBackupResponse{Valid: resp.GetValid(), ChecksumMatch: resp.GetChecksumValid()}
	if !out.Valid && resp.GetMessage() != "" {
		out.Issues = []string{resp.GetMessage()}
	}
	return out, nil
}

// backupRestoreCompleted is the service status of a finished restore.
const backupRestoreCompleted = "completed"

// backupCreateCompleted is the service status of a written backup.
const backupCreateCompleted = "completed"
