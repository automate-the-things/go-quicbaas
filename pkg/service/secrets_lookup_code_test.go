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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

func TestSecretLookupCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want quicbaasErrors.ErrorCode
	}{
		{"backend absent", secrets.ErrSecretNotFound, quicbaasErrors.ErrNotFound},
		{"backend deleted", secrets.ErrSecretDeleted, quicbaasErrors.ErrNotFound},
		{"backend version absent", secrets.ErrVersionNotFound, quicbaasErrors.ErrNotFound},
		{"manager absent", &quicbaasErrors.QBError{Code: quicbaasErrors.ErrNotFound, Err: secrets.ErrSecretNotFound}, quicbaasErrors.ErrNotFound},
		{"manager storage failure keeps its code", &quicbaasErrors.QBError{Code: quicbaasErrors.ErrInternal, Err: stderrors.New("barrier sealed")}, quicbaasErrors.ErrInternal},
		{"store refusal for want of a caller", &quicbaasErrors.QBError{Code: quicbaasErrors.ErrInternal, Err: noCallerError()}, quicbaasErrors.ErrUnauthorized},
		{"uncoded failure is unavailable", stderrors.New("disk gone"), quicbaasErrors.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, secretLookupCode(tt.err))
		})
	}
}

// A sealed store must not read as a missing secret: the reference checks on
// save rely on GetSecret telling the two apart.
func TestSecretsService_GetSecret_StoreFailureIsNotNotFound(t *testing.T) {
	mockManager := newMockSecretsManager()
	mockManager.getFn = func(context.Context, string) (map[string][]byte, map[string]string, error) {
		return nil, nil, &quicbaasErrors.QBError{Code: quicbaasErrors.ErrInternal, Err: stderrors.New("barrier sealed")}
	}
	svc := newSecretsService(mockManager, newMockLogger())

	_, err := svc.GetSecret(tenantctx.WithSystem(context.Background()), &GetSecretRequest{SecretID: "forge-token"})

	require.Error(t, err)
	assert.False(t, quicbaasErrors.IsNotFound(err))
	assert.Equal(t, quicbaasErrors.ErrInternal, quicbaasErrors.Code(err))
}

// noCallerError is the refusal of a store whose call carries no caller.
func noCallerError() error {
	return &quicbaasErrors.QBError{Code: quicbaasErrors.ErrUnauthorized, Op: "secrets.get", Err: stderrors.New("no caller")}
}

// The manager reports its store's error under a code of its own. A store that
// refuses a call without a caller is unauthorized on every verb all the same,
// and any other fault of the store stays internal.
func TestSecretsService_StoreErrorCode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  quicbaasErrors.ErrorCode
	}{
		{"no caller", noCallerError(), quicbaasErrors.ErrUnauthorized},
		{"no caller, wrapped", fmt.Errorf("read current: %w", noCallerError()), quicbaasErrors.ErrUnauthorized},
		{"disk fault", stderrors.New("disk gone"), quicbaasErrors.ErrInternal},
		{"store unavailable", &quicbaasErrors.QBError{Code: quicbaasErrors.ErrUnavailable, Err: stderrors.New("sealed")}, quicbaasErrors.ErrInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failed := &quicbaasErrors.QBError{Code: quicbaasErrors.ErrInternal, Op: "Manager", Err: tc.cause}
			mockManager := newMockSecretsManager()
			mockManager.storeErr = failed
			mockManager.getFn = func(context.Context, string) (map[string][]byte, map[string]string, error) {
				return nil, nil, failed
			}
			mockManager.listFn = func(context.Context, string) ([]string, error) { return nil, failed }
			mockManager.deleteFn = func(context.Context, string) error { return failed }
			mockManager.destroyFn = func(context.Context, string) error { return failed }
			mockManager.listVersionsFn = func(context.Context, string) ([]*interfaces.SecretVersionMetadata, error) {
				return nil, failed
			}
			svc := newSecretsService(mockManager, newMockLogger())
			ctx := tenantctx.WithSystem(context.Background())

			errs := map[string]error{}
			_, errs["store"] = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/db", Name: "app/db", Data: []byte("v")})
			_, errs["get"] = svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/db"})
			_, errs["list"] = svc.ListSecrets(ctx, &ListSecretsRequest{Limit: 10})
			_, errs["versions"] = svc.ListSecretVersions(ctx, &ListSecretVersionsRequest{SecretID: "app/db", Limit: 10})
			_, errs["rotate"] = svc.RotateSecret(ctx, &RotateSecretRequest{SecretID: "app/db", NewData: []byte("w")})
			_, errs["delete"] = svc.DeleteSecret(ctx, &DeleteSecretRequest{SecretID: "app/db"})
			for verb, err := range errs {
				require.ErrorIs(t, err, tc.cause, verb)
				assert.Equal(t, tc.want, quicbaasErrors.Code(err), verb)
			}
		})
	}
}
