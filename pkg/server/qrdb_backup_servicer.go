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
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/api/errclass"
	qrdbgrpc "github.com/jeremyhahn/go-qrdb/pkg/api/grpc"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
)

// qrdbBackupServicerProxy serves the qrdb.v1.QRDBService Backup* RPCs on
// QuicBaaS's own gRPC servers (the Unix socket listener and the sealed-window
// server) from the embedded qrdb node's backup service, the same one the
// node's TCP transports serve.
//
// Registration runs before the node is built and unsealed, so the servicer is
// resolved PER CALL instead of being captured at registration time. While it
// is absent, every call fails closed with go-qrdb's
// ServiceNotConfiguredError: go-qrdb classifies delegate errors, so a typed
// error keeps the answer Unimplemented, exactly as an unregistered backup
// service answers, rather than a raw status coming out as Internal.
//
// CreateBackup goes to the node's durable backup manager (pkg/backup) and is
// refused while the node's backup service is not enabled, because the node's
// qrdb backup service would keep the backup in memory only. ListBackups,
// GetBackup, DeleteBackup, VerifyBackup and RestoreBackup also go to the
// durable manager when one is configured, so a client sees one backup set:
// a backup ID CreateBackup returned is listable, readable, verifiable,
// restorable and deletable through the same client. Without a durable
// manager they go to the node's backup service.
type qrdbBackupServicerProxy struct {
	resolve func() qrdbservice.BackupServicer
	// durable resolves the node's durable backup manager per call. It
	// returns nil when the node's backup service is not enabled, and
	// CreateBackup is then refused.
	durable func() qrdbDurableBackups
	// createGuard, when set, is asked before a durable create and refuses
	// it with its error: a node configured for encrypted backups without a
	// key would otherwise write a plaintext backup.
	createGuard func() error
}

// qrdbBackupEncryptionKeyMissingError refuses a network backup create while
// the node is configured for AES-256-GCM backups but holds no key: the
// manager would fall back to writing the backup in plaintext. Its class is
// FailedPrecondition.
type qrdbBackupEncryptionKeyMissingError struct{}

// Error implements error.
func (*qrdbBackupEncryptionKeyMissingError) Error() string {
	return "backup create: backup.default_encryption is aes-256-gcm but backup.encryption_key is not set; " +
		"refusing to write the backup in plaintext"
}

// ErrorClass maps the refusal to FailedPrecondition.
func (*qrdbBackupEncryptionKeyMissingError) ErrorClass() errclass.Class {
	return errclass.FailedPrecondition
}

// networkBackupCreateRefusal refuses a network backup create while the node
// is configured for encrypted backups without a key.
func (s *Server) networkBackupCreateRefusal() error {
	if s == nil || s.config == nil {
		return nil
	}
	if strings.EqualFold(s.config.Backup.DefaultEncryption, "aes-256-gcm") && s.config.Backup.EncryptionKey == "" {
		return &qrdbBackupEncryptionKeyMissingError{}
	}
	return nil
}

// qrdbDurableBackups is the part of the node's durable backup manager
// (pkg/backup.BackupManager) the proxy uses.
type qrdbDurableBackups interface {
	CreateBackup(ctx context.Context, backupType backup.BackupType) (*backup.Backup, error)
	RestoreBackup(ctx context.Context, backupID string, opts *backup.RestoreOptions) error
	ListBackups(ctx context.Context, limit int) (*backup.BackupList, error)
	GetBackup(ctx context.Context, backupID string) (*backup.Backup, error)
	DeleteBackup(ctx context.Context, backupID string) error
	HasBackupData(ctx context.Context, backupID string) (bool, error)
	VerifyBackup(ctx context.Context, backupID string) (*backup.VerificationResult, error)
	DefaultCompression() backup.CompressionType
}

var (
	_ qrdbservice.BackupServicer = (*qrdbBackupServicerProxy)(nil)
	_ qrdbDurableBackups         = (*backup.BackupManager)(nil)
)

// durableManager returns the node's durable backup manager, or nil when
// none is configured.
func (p *qrdbBackupServicerProxy) durableManager() qrdbDurableBackups {
	if p.durable == nil {
		return nil
	}
	return p.durable()
}

// qrdbBackupInfoFromDurable maps a durable backup to the qrdb backup info
// the qrdb.v1 API answers with. A durable backup is always complete.
func qrdbBackupInfoFromDurable(b *backup.Backup) qrdbservice.BackupInfo {
	return qrdbservice.BackupInfo{
		ID:         b.ID,
		Timestamp:  b.Timestamp,
		Size:       b.Size,
		ShardCount: len(b.Shards),
		Checksum:   b.Checksum,
		Status:     qrdbservice.BackupStatusComplete,
	}
}

// durableBackupByID returns the durable backup with the given ID. An empty
// ID answers BackupEmptyIDError and a missing backup BackupNotFoundError, as
// the node's qrdb backup service answers. A metadata read that fails for any
// other reason is returned as itself, never as not found.
func durableBackupByID(ctx context.Context, mgr qrdbDurableBackups, id string) (*backup.Backup, error) {
	if id == "" {
		return nil, &qrdbservice.BackupEmptyIDError{}
	}
	if err := backup.ValidateBackupID(id); err != nil {
		return nil, &qrdbBackupInvalidIDError{ID: id}
	}
	b, err := mgr.GetBackup(ctx, id)
	if err != nil {
		var nf *backup.BackupNotFoundError
		if errors.As(err, &nf) {
			return nil, &qrdbservice.BackupNotFoundError{ID: id}
		}
		return nil, err
	}
	if b == nil {
		return nil, &qrdbservice.BackupNotFoundError{ID: id}
	}
	return b, nil
}

// qrdbBackupInvalidIDError refuses a backup ID that is not a single path
// component, such as "../x" or "a/b": durable backup IDs name storage keys
// under the manager's prefix, so such an ID would reach keys outside it. Its
// class is InvalidArgument.
type qrdbBackupInvalidIDError struct {
	ID string
}

// Error implements error.
func (e *qrdbBackupInvalidIDError) Error() string {
	return fmt.Sprintf("backup: invalid backup ID %q: a backup ID must be a single path component", e.ID)
}

// ErrorClass maps the refusal to InvalidArgument.
func (*qrdbBackupInvalidIDError) ErrorClass() errclass.Class {
	return errclass.InvalidArgument
}

// durableShardsRestored counts the shards of b a durable restore restored. It
// mirrors the manager's TargetShards filter: every shard of the backup when
// targets is empty, otherwise only the backup's shards listed in targets.
func durableShardsRestored(b *backup.Backup, targets []uint64) int {
	if len(targets) == 0 {
		return len(b.Shards)
	}
	n := 0
	for id := range b.Shards {
		if slices.Contains(targets, id) {
			n++
		}
	}
	return n
}

// durableValidationRefusal is the error a ValidateFirst restore answers for a
// backup that failed verification, as the node's qrdb backup service answers:
// a checksum failure is a checksum mismatch, and any other failure is a restore
// error naming the backup. The manager does not report the computed checksum,
// so the mismatch carries only the expected one.
func durableValidationRefusal(b *backup.Backup, vr *backup.VerificationResult) error {
	// A storage failure (metadata, download or read) is reported as
	// itself, never as a checksum mismatch.
	if vr != nil && vr.StorageError != nil {
		return &qrdbservice.BackupRestoreError{BackupID: b.ID, Err: vr.StorageError}
	}
	if vr != nil && !vr.ChecksumValid {
		return &qrdbservice.BackupChecksumMismatchError{Expected: b.Checksum}
	}
	var errs []string
	if vr != nil {
		errs = vr.Errors
	}
	return &qrdbservice.BackupRestoreError{BackupID: b.ID, Err: &qrdbBackupInvalidError{Errors: errs}}
}

// newQRDBBackupServicerProxy returns a proxy that resolves s's embedded node
// backup service per call. A nil s yields a proxy that always fails closed.
func newQRDBBackupServicerProxy(s *Server) *qrdbBackupServicerProxy {
	p := &qrdbBackupServicerProxy{}
	if s != nil {
		p.resolve = s.GetQRDBBackupServicer
		p.createGuard = s.networkBackupCreateRefusal
		p.durable = func() qrdbDurableBackups {
			mgr := s.GetBackupManager()
			// A manager on an in-memory backend is not a durable sink:
			// its backups would be gone after a restart.
			if mgr == nil || !mgr.Persistent() {
				return nil
			}
			return mgr
		}
	}
	return p
}

func (p *qrdbBackupServicerProxy) servicer() (qrdbservice.BackupServicer, error) {
	if p.resolve != nil {
		if svc := p.resolve(); svc != nil {
			return svc, nil
		}
	}
	return nil, &qrdbgrpc.ServiceNotConfiguredError{
		Service: "backup",
		Hint:    "embedded qrdb node absent or sealed",
	}
}

// qrdbBackupEncryptionUnsupportedError refuses a backup create that asks for
// encryption, or a restore that carries a decryption key. QuicBaaS does not
// support encrypted backups, so key material never reaches the node through
// this surface, whoever the gRPC caller is. Its class is Unimplemented, so
// go-qrdb answers codes.Unimplemented.
type qrdbBackupEncryptionUnsupportedError struct {
	Op string
}

func (e *qrdbBackupEncryptionUnsupportedError) Error() string {
	return "backup " + e.Op + ": backup encryption is not supported; use a plaintext backup"
}

// ErrorClass classes the refusal as Unimplemented.
func (e *qrdbBackupEncryptionUnsupportedError) ErrorClass() errclass.Class {
	return errclass.Unimplemented
}

// qrdbBackupNotDurableError refuses a backup create while the node's
// backup service has no durable sink: go-qrdb would keep the backup in
// memory only, so it would not survive a restart. Its class is
// Unimplemented, so go-qrdb answers codes.Unimplemented.
type qrdbBackupNotDurableError struct{}

func (*qrdbBackupNotDurableError) Error() string {
	return "backup create: this node's qrdb backup service keeps backups in memory only, " +
		"so the backup would not survive a restart; the node's durable backup service is not enabled"
}

// ErrorClass classes the refusal as Unimplemented.
func (*qrdbBackupNotDurableError) ErrorClass() errclass.Class {
	return errclass.Unimplemented
}

// CreateBackup delegates to the node's backup service. A request for
// encryption is refused before the node is resolved; an absent node answers
// ServiceNotConfiguredError; a create while no durable sink is configured is
// refused and never reaches the node.
func (p *qrdbBackupServicerProxy) CreateBackup(ctx context.Context, opts qrdbservice.BackupOptions) (*qrdbservice.BackupInfo, error) {
	if (opts.Encryption != "" && opts.Encryption != qrdbservice.EncryptionNone) || len(opts.EncryptionKey) > 0 {
		return nil, &qrdbBackupEncryptionUnsupportedError{Op: "create"}
	}
	if field := qrdbBackupUnhonouredOption(opts); field != "" {
		return nil, &qrdbBackupOptionUnsupportedError{Option: field}
	}
	mgr := p.durableManager()
	if mgr == nil {
		// Without a durable manager, report a node with no backup
		// service as not configured, and otherwise refuse: the node's
		// own backup service keeps backups in memory only.
		if _, err := p.servicer(); err != nil {
			return nil, err
		}
		return nil, &qrdbBackupNotDurableError{}
	}
	// The manager writes every backup with its configured compression, so
	// a requested compression is honoured only when it is that one.
	if opts.Compression != "" && string(opts.Compression) != string(mgr.DefaultCompression()) {
		return nil, &qrdbBackupOptionUnsupportedError{Option: "compression"}
	}
	if p.createGuard != nil {
		if err := p.createGuard(); err != nil {
			return nil, err
		}
	}
	b, err := mgr.CreateBackup(ctx, backup.BackupTypeFull)
	if err != nil {
		return nil, err
	}
	info := qrdbBackupInfoFromDurable(b)
	return &info, nil
}

// qrdbBackupUnhonouredOption names the first create option the node's
// durable backup manager cannot honour, or "" when there is none. The
// manager writes every backup of the whole store to its configured
// storage with its configured compression.
func qrdbBackupUnhonouredOption(opts qrdbservice.BackupOptions) string {
	switch {
	case opts.Destination != "":
		return "destination"
	case len(opts.ShardIDs) > 0:
		return "shard IDs"
	case len(opts.Metadata) > 0:
		return "metadata"
	}
	return ""
}

// qrdbBackupOptionUnsupportedError refuses a create option the node's
// durable backup manager cannot honour.
type qrdbBackupOptionUnsupportedError struct {
	Option string
}

// Error implements error.
func (e *qrdbBackupOptionUnsupportedError) Error() string {
	return "backup create: the " + e.Option + " option is not supported; " +
		"the node writes backups of the whole store to its configured backup storage with its configured compression"
}

// ErrorClass maps the refusal to InvalidArgument.
func (*qrdbBackupOptionUnsupportedError) ErrorClass() errclass.Class {
	return errclass.InvalidArgument
}

// qrdbBackupRestoreTargetError refuses a durable restore that targets shard
// IDs the backup does not hold: the manager would skip them and restore
// nothing for them while reporting success.
type qrdbBackupRestoreTargetError struct {
	BackupID string
	Missing  []uint64
	Have     []uint64
}

// Error implements error.
func (e *qrdbBackupRestoreTargetError) Error() string {
	return fmt.Sprintf("backup restore: target shards %v are not in backup %s, which holds shards %v",
		e.Missing, e.BackupID, e.Have)
}

// ErrorClass maps the refusal to InvalidArgument.
func (*qrdbBackupRestoreTargetError) ErrorClass() errclass.Class {
	return errclass.InvalidArgument
}

// qrdbBackupInvalidError reports a durable backup that failed verification
// before a ValidateFirst restore, with the verification errors. It has no
// error class of its own: the restore error that wraps it classifies it as
// the node service's restore error does.
type qrdbBackupInvalidError struct {
	Errors []string
}

func (e *qrdbBackupInvalidError) Error() string {
	if len(e.Errors) == 0 {
		return "backup failed verification"
	}
	return "backup failed verification: " + strings.Join(e.Errors, "; ")
}

// qrdbBackupListIncompleteError refuses a durable list in which some
// backups' metadata could not be read: a partial list would look complete.
// Its class is Unavailable, so a client may retry.
type qrdbBackupListIncompleteError struct {
	Listed, Total int
}

// Error implements error.
func (e *qrdbBackupListIncompleteError) Error() string {
	return fmt.Sprintf("backup list: the metadata of %d of %d backups could not be read; the list is incomplete",
		e.Total-e.Listed, e.Total)
}

// ErrorClass maps the refusal to Unavailable.
func (*qrdbBackupListIncompleteError) ErrorClass() errclass.Class {
	return errclass.Unavailable
}

// ListBackups lists the node's durable backups when a durable manager is
// configured, and otherwise delegates to the node's backup service.
func (p *qrdbBackupServicerProxy) ListBackups(ctx context.Context) ([]qrdbservice.BackupInfo, error) {
	if mgr := p.durableManager(); mgr != nil {
		list, err := mgr.ListBackups(ctx, 0)
		if err != nil {
			return nil, err
		}
		// The manager skips backups whose metadata it cannot read but
		// counts them in TotalCount: answer an error rather than a
		// partial list a client would take as complete.
		if list != nil && list.TotalCount > len(list.Backups) {
			return nil, &qrdbBackupListIncompleteError{Listed: len(list.Backups), Total: list.TotalCount}
		}
		infos := []qrdbservice.BackupInfo{}
		if list != nil {
			for _, b := range list.Backups {
				if b != nil {
					infos = append(infos, qrdbBackupInfoFromDurable(b))
				}
			}
		}
		return infos, nil
	}
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.ListBackups(ctx)
}

// GetBackup reads a durable backup when a durable manager is configured,
// and otherwise delegates to the node's backup service.
func (p *qrdbBackupServicerProxy) GetBackup(ctx context.Context, id string) (*qrdbservice.BackupInfo, error) {
	if mgr := p.durableManager(); mgr != nil {
		b, err := durableBackupByID(ctx, mgr, id)
		if err != nil {
			return nil, err
		}
		info := qrdbBackupInfoFromDurable(b)
		return &info, nil
	}
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.GetBackup(ctx, id)
}

// DeleteBackup deletes a durable backup when a durable manager is
// configured, and otherwise delegates to the node's backup service. An
// unknown durable backup answers BackupNotFoundError. The manager deletes a
// backup's metadata before its data, so a delete whose data delete failed
// leaves data with no metadata: a retry of that delete removes the data a
// failed earlier delete left behind instead of answering not found. A
// failure to check for that data is returned as itself, never as not found.
func (p *qrdbBackupServicerProxy) DeleteBackup(ctx context.Context, id string) error {
	if mgr := p.durableManager(); mgr != nil {
		if _, err := durableBackupByID(ctx, mgr, id); err != nil {
			var notFound *qrdbservice.BackupNotFoundError
			if !errors.As(err, &notFound) {
				return err
			}
			hasData, dataErr := mgr.HasBackupData(ctx, id)
			if dataErr != nil {
				return dataErr
			}
			if !hasData {
				return err
			}
		}
		return mgr.DeleteBackup(ctx, id)
	}
	svc, err := p.servicer()
	if err != nil {
		return err
	}
	return svc.DeleteBackup(ctx, id)
}

// RestoreBackup restores a durable backup when a durable manager is
// configured, and otherwise delegates to the node's backup service. A
// request carrying a decryption key is refused before the node is resolved;
// an unknown durable backup answers BackupNotFoundError. With ValidateFirst,
// the durable backup is verified whole before anything is written, and a
// backup that fails verification is refused.
func (p *qrdbBackupServicerProxy) RestoreBackup(ctx context.Context, opts qrdbservice.RestoreOptions) (*qrdbservice.RestoreResult, error) {
	if len(opts.DecryptionKey) > 0 {
		return nil, &qrdbBackupEncryptionUnsupportedError{Op: "restore"}
	}
	// With a durable manager, restore from the durable backup storage, so a
	// backup ID CreateBackup returned is restorable through the same client.
	if mgr := p.durableManager(); mgr != nil {
		b, err := durableBackupByID(ctx, mgr, opts.BackupID)
		if err != nil {
			return nil, err
		}
		if len(opts.TargetShards) > 0 {
			var missing []uint64
			for _, id := range opts.TargetShards {
				if _, ok := b.Shards[id]; !ok {
					missing = append(missing, id)
				}
			}
			if len(missing) > 0 {
				return nil, &qrdbBackupRestoreTargetError{
					BackupID: opts.BackupID,
					Missing:  missing,
					Have:     slices.Sorted(maps.Keys(b.Shards)),
				}
			}
		}
		if opts.ValidateFirst {
			vr, err := mgr.VerifyBackup(ctx, opts.BackupID)
			if err != nil {
				return nil, &qrdbservice.BackupRestoreError{BackupID: opts.BackupID, Err: err}
			}
			if vr == nil || !vr.Valid {
				return nil, durableValidationRefusal(b, vr)
			}
		}
		start := time.Now()
		if err := mgr.RestoreBackup(ctx, opts.BackupID, &backup.RestoreOptions{
			VerifyChecksum: true,
			TargetShards:   opts.TargetShards,
		}); err != nil {
			return nil, err
		}
		return &qrdbservice.RestoreResult{
			BackupID:       opts.BackupID,
			ShardsRestored: durableShardsRestored(b, opts.TargetShards),
			Duration:       time.Since(start),
		}, nil
	}
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.RestoreBackup(ctx, opts)
}

// VerifyBackup verifies a durable backup when a durable manager is
// configured, and otherwise delegates to the node's backup service. An
// unknown durable backup answers BackupNotFoundError rather than an invalid
// result.
func (p *qrdbBackupServicerProxy) VerifyBackup(ctx context.Context, id string) (*qrdbservice.VerifyResult, error) {
	if mgr := p.durableManager(); mgr != nil {
		b, err := durableBackupByID(ctx, mgr, id)
		if err != nil {
			return nil, err
		}
		r, err := mgr.VerifyBackup(ctx, id)
		if err != nil {
			return nil, err
		}
		actual := ""
		if r.ChecksumValid {
			actual = b.Checksum
		}
		return &qrdbservice.VerifyResult{
			Valid:            r.Valid,
			ChecksumMatch:    r.ChecksumValid,
			ExpectedChecksum: b.Checksum,
			ActualChecksum:   actual,
			Errors:           r.Errors,
		}, nil
	}
	svc, err := p.servicer()
	if err != nil {
		return nil, err
	}
	return svc.VerifyBackup(ctx, id)
}
