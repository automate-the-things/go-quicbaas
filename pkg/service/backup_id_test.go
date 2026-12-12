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
