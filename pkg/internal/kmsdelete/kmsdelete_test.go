package kmsdelete

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

type getterFunc func(ctx context.Context, keyID string) (interface{}, error)

func (f getterFunc) GetKey(ctx context.Context, keyID string) (interface{}, error) {
	return f(ctx, keyID)
}

func requireCode(t *testing.T, err error, code errors.ErrorCode) {
	t.Helper()
	var qbErr *errors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, code, qbErr.Code)
}

func TestRefuseWindow(t *testing.T) {
	require.NoError(t, RefuseWindow(0))
	for _, days := range []int{-1, 1, 7, 30, 31} {
		requireCode(t, RefuseWindow(days), errors.ErrNotImplemented)
	}
}

func TestRefuseProtection(t *testing.T) {
	require.NoError(t, RefuseProtection(false))
	requireCode(t, RefuseProtection(true), errors.ErrNotImplemented)
}

func TestRefuseUnrecorded(t *testing.T) {
	errDown := stderrors.New("store down")
	tests := []struct {
		name     string
		data     interface{}
		err      error
		wantCode errors.ErrorCode
		wantErr  bool
		wantIs   error
		wantMsg  string
		force    bool
	}{
		{name: "unprotected, forced", data: &kms.KeyMetadata{}, force: true},
		{name: "unprotected", data: &kms.KeyMetadata{}, wantErr: true, wantCode: errors.ErrForbidden, wantMsg: ErrUnknown().Error()},
		{name: "protected, forced", data: &kms.KeyMetadata{DeletionProtection: true}, force: true, wantErr: true, wantCode: errors.ErrForbidden},
		{name: "missing key, forced", err: kms.ErrKeyNotFound, force: true},
		{name: "lookup failure, forced", err: errDown, force: true, wantErr: true, wantCode: errors.ErrInternal, wantIs: errDown},
		{name: "protected", data: &kms.KeyMetadata{DeletionProtection: true}, wantErr: true, wantCode: errors.ErrForbidden},
		{name: "missing key is left to the delete", err: kms.ErrKeyNotFound},
		{name: "missing key by code", err: errors.New(errors.ErrNotFound, "kms.GetKey", "no key")},
		{name: "unclassified lookup failure", err: errDown, wantErr: true, wantCode: errors.ErrInternal, wantIs: errDown},
		{name: "classified lookup failure", err: errors.Wrap(errDown, errors.ErrStorage, "kms.GetKey"), wantErr: true, wantCode: errors.ErrStorage, wantIs: errDown},
		{name: "no metadata", wantErr: true, wantCode: errors.ErrInternal},
		{name: "nil metadata", data: (*kms.KeyMetadata)(nil), wantErr: true, wantCode: errors.ErrInternal},
		{name: "unknown metadata type", data: "key", wantErr: true, wantCode: errors.ErrInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked string
			err := RefuseUnrecorded(context.Background(), getterFunc(func(_ context.Context, keyID string) (interface{}, error) {
				asked = keyID
				return tt.data, tt.err
			}), "key-1", tt.force)
			assert.Equal(t, "key-1", asked)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			requireCode(t, err, tt.wantCode)
			assert.ErrorContains(t, err, tt.wantMsg)
			if tt.wantIs != nil {
				assert.ErrorIs(t, err, tt.wantIs)
			}
		})
	}
}
