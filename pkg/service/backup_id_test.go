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

package service

import (
	"context"
	stderrors "errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestBackupService_InvalidBackupIDIsInvalidInput(t *testing.T) {
	calls := map[string]func(t *testing.T, mgrErr error) error{
		"restore": func(t *testing.T, mgrErr error) error {
			svc := &quicBaaS{logger: createTestLogger(t), backupMgr: &mockBackupManager{
				restoreBackupFn: func(ctx context.Context, backupID string, opts interface{}) error { return mgrErr },
			}}
			_, err := (&backupService{svc: svc}).RestoreBackup(tenantctx.WithSystem(context.Background()), &RestoreBackupRequest{BackupID: ".."})
			return err
		},
		"delete": func(t *testing.T, mgrErr error) error {
			svc := &quicBaaS{logger: createTestLogger(t), backupMgr: &mockBackupManager{
				deleteBackupFn: func(ctx context.Context, backupID string) error { return mgrErr },
			}}
			_, err := (&backupService{svc: svc}).DeleteBackup(tenantctx.WithSystem(context.Background()), &DeleteBackupRequest{BackupID: ".."})
			return err
		},
		"verify": func(t *testing.T, mgrErr error) error {
			svc := &quicBaaS{logger: createTestLogger(t), backupMgr: &mockBackupManager{
				verifyBackupFn: func(ctx context.Context, backupID string) (interface{}, error) { return nil, mgrErr },
			}}
			_, err := (&backupService{svc: svc}).VerifyBackup(tenantctx.WithSystem(context.Background()), &VerifyBackupRequest{BackupID: ".."})
			return err
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call(t, &backup.InvalidBackupIDError{ID: ".."})
			var qbErr *errors.QBError
			require.True(t, stderrors.As(err, &qbErr), "error: %v", err)
			assert.Equal(t, errors.ErrInvalidInput, qbErr.Code)
			var invalidID *backup.InvalidBackupIDError
			assert.True(t, stderrors.As(err, &invalidID), "error: %v", err)

			err = call(t, stderrors.New("boom"))
			qbErr = nil
			require.True(t, stderrors.As(err, &qbErr), "error: %v", err)
			assert.Equal(t, errors.ErrInternal, qbErr.Code)
		})
	}
}

// TestBackupService_IgnoresTheOptionsTheCLIRefuses pins what the service
// does with the options: a create hands its backup manager the type only, so
// a compression or an encryption in the request changes nothing. A restore
// request has no skip-existing field, so no transport can pass one on; the
// gRPC and REST handler tests named *_SkipExistingIsNotCarriedOut send the
// wire field and check the options the backup manager receives.
func TestBackupService_IgnoresTheOptionsTheCLIRefuses(t *testing.T) {
	var created []interface{}
	var restored interface{}
	b := &backupService{svc: &quicBaaS{logger: createTestLogger(t), backupMgr: &mockBackupManager{
		createBackupFn: func(_ context.Context, backupType interface{}) (interface{}, error) {
			created = append(created, backupType)
			return &backup.Backup{ID: "bk-1"}, nil
		},
		restoreBackupFn: func(_ context.Context, _ string, opts interface{}) error {
			restored = opts
			return nil
		},
	}}}
	ctx := tenantctx.WithSystem(context.Background())

	for _, req := range []*CreateBackupRequest{
		{Name: "full"},
		{Name: "full", Compression: "gzip", Encryption: "aes256"},
	} {
		_, err := b.CreateBackup(ctx, req)
		require.NoError(t, err)
	}
	assert.Equal(t, []interface{}{backup.BackupTypeFull, backup.BackupTypeFull}, created)

	_, hasSkipExisting := reflect.TypeOf(RestoreBackupRequest{}).FieldByName("SkipExisting")
	assert.False(t, hasSkipExisting, "a restore request that carries skip-existing needs a test that sets it")

	_, err := b.RestoreBackup(ctx, &RestoreBackupRequest{BackupID: "bk-1", TargetShards: []uint64{2}})
	require.NoError(t, err)
	assert.Equal(t, &backup.RestoreOptions{VerifyChecksum: true, TargetShards: []uint64{2}, SkipExisting: false}, restored)
}
