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

package service

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// listVersionsFailingManager fails every version list with err.
type listVersionsFailingManager struct {
	interfaces.SecretsManager
	err error
}

func (m listVersionsFailingManager) ListVersions(context.Context, string) ([]*interfaces.SecretVersionMetadata, error) {
	return nil, m.err
}

// requireListVersionsError asserts err carries code as its outermost code and
// keeps the failed operation and its cause.
func requireListVersionsError(t *testing.T, err error, code qberrors.ErrorCode, cause error) {
	t.Helper()
	require.Error(t, err)
	var qb *qberrors.QBError
	require.True(t, stderrors.As(err, &qb), "outermost error is not a QBError: %T", err)
	assert.Equal(t, code, qb.Code, "error: %v", err)
	assert.Equal(t, "secrets.ListSecretVersions", qb.Op)
	var failed *api.OperationFailedError
	require.True(t, stderrors.As(err, &failed), "no failed operation in %v", err)
	assert.Equal(t, "list secret versions", failed.Operation)
	require.ErrorIs(t, err, cause)
}

// TestSecretsService_ListSecretVersionsOfAMissingSecretIsNotFound: a secret
// that was never stored, and one only another tenant holds, are not-found.
func TestSecretsService_ListSecretVersionsOfAMissingSecretIsNotFound(t *testing.T) {
	mgr, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	svc := newSecretsService(mgr, newMockLogger())
	acme := tenantctx.WithTenant(context.Background(), "acme")
	_, err = svc.StoreSecret(acme, &StoreSecretRequest{SecretID: "db-password", Name: "db-password", Data: []byte("v")})
	require.NoError(t, err)

	tests := []struct {
		name string
		ctx  context.Context
		id   string
	}{
		{"never stored", acme, "no-such-secret"},
		{"held by another tenant", tenantctx.WithTenant(context.Background(), "other"), "db-password"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := svc.ListSecretVersions(tc.ctx, &ListSecretVersionsRequest{SecretID: tc.id})
			require.Nil(t, resp)
			requireListVersionsError(t, err, qberrors.ErrNotFound, secrets.ErrSecretNotFound)
		})
	}

	resp, err := svc.ListSecretVersions(acme, &ListSecretVersionsRequest{SecretID: "db-password"})
	require.NoError(t, err)
	require.Len(t, resp.Versions, 1)
}

// TestSecretsService_ListSecretVersionsKeepsTheFailureCode: a failure that is
// not an absence keeps its own code, and is unavailable when it carries none.
func TestSecretsService_ListSecretVersionsKeepsTheFailureCode(t *testing.T) {
	storeDown := stderrors.New("the store is not available")
	tests := []struct {
		name  string
		err   error
		cause error
		want  qberrors.ErrorCode
	}{
		{"no code", storeDown, storeDown, qberrors.ErrUnavailable},
		{
			"seal refusal",
			&qberrors.QBError{Code: qberrors.ErrPreconditionFailed, Op: "Manager", Err: secrets.ErrAtRestEncryptionRequired},
			secrets.ErrAtRestEncryptionRequired,
			qberrors.ErrPreconditionFailed,
		},
		{
			"timeout",
			&qberrors.QBError{Code: qberrors.ErrTimeout, Op: "Manager.ListVersions", Err: context.DeadlineExceeded},
			context.DeadlineExceeded,
			qberrors.ErrTimeout,
		},
		{
			"internal",
			&qberrors.QBError{Code: qberrors.ErrInternal, Op: "Manager.ListVersions", Err: storeDown},
			storeDown,
			qberrors.ErrInternal,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSecretsService(listVersionsFailingManager{SecretsManager: newMockSecretsManager(), err: tc.err}, newMockLogger())
			ctx := tenantctx.WithTenant(context.Background(), "acme")

			resp, err := svc.ListSecretVersions(ctx, &ListSecretVersionsRequest{SecretID: "db-password"})

			require.Nil(t, resp)
			requireListVersionsError(t, err, tc.want, tc.cause)
		})
	}
}
