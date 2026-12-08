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

	"github.com/jeremyhahn/go-xkms/pkg/validation"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// newValidatingNamespaceKMS is newNamespaceKMS with go-xkms's key ID rule:
// the manager refuses a CN go-xkms would refuse, as the real backend does.
func newValidatingNamespaceKMS(t *testing.T) (*kmsServiceImpl, *[]*xkmssdk.KeyAttributes) {
	t.Helper()
	svc, mgr, generated := newNamespaceKMS(t)
	recordAndStore := mgr.generateKeyFn
	mgr.generateKeyFn = func(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error) {
		if err := validation.ValidateKeyID(attrs.CN); err != nil {
			return nil, WrapError(api.NewInvalidInputCauseError("invalid key name "+attrs.CN, err),
				errors.ErrInternal, "kms.manager", "generate failed")
		}
		return recordAndStore(ctx, attrs)
	}
	return svc, generated
}

func TestKMSHierarchicalName_GenerateGetDelete(t *testing.T) {
	const name = "a/b/c"
	svc, generated := newValidatingNamespaceKMS(t)
	ctx := tenantctx.WithTenant(context.Background(), namespaceOwnerTenant)

	resp, err := svc.GenerateKey(ctx, &GenerateKeyRequest{
		Name:  name,
		Usage: []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
		KeyAttributes: &xkmssdk.KeyAttributes{
			SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
		},
	})
	require.NoError(t, err, "a hierarchical name must be accepted")
	require.Len(t, *generated, 1)
	cn := (*generated)[0].CN
	require.Equal(t, xkmsKeyID(name), cn)
	require.NoError(t, validation.ValidateKeyID(cn), "the stored key ID must be one go-xkms accepts")
	require.Equal(t, namespaceOwnerTenant, (*generated)[0].TenantID, "tenant scoping is kept")

	// The hierarchical name and the returned KeyID both reach the key.
	for _, ref := range []string{name, resp.Key.KeyID} {
		got, err := svc.GetKey(ctx, &GetKeyRequest{KeyID: ref})
		require.NoError(t, err, "GetKey(%q)", ref)
		require.Equal(t, cn, got.Key.KeyID)
	}

	// Another tenant cannot reach it under the same name.
	other := tenantctx.WithTenant(context.Background(), namespaceOtherTenant)
	_, err = svc.GetKey(other, &GetKeyRequest{KeyID: name})
	require.Error(t, err)

	_, err = svc.DeleteKey(ctx, &DeleteKeyRequest{KeyID: name, Force: true})
	require.NoError(t, err)
	_, err = svc.GetKey(ctx, &GetKeyRequest{KeyID: resp.Key.KeyID})
	require.Error(t, err, "the key is gone after delete")
}

func TestKMSHierarchicalName_KeyIDMapping(t *testing.T) {
	require.Equal(t, "plain-key_1.v2", xkmsKeyID("plain-key_1.v2"), "a name without / is its own key ID")
	require.Equal(t, "a_-b_-c", xkmsKeyID("a/b/c"))
	require.Equal(t, xkmsKeyID("a/b/c"), xkmsKeyID(xkmsKeyID("a/b/c")), "the mapping is idempotent")
	require.NotEqual(t, xkmsKeyID("a/b_c"), xkmsKeyID("a_b/c"))
	require.Equal(t, kmsTenantKeyPrefix+"x/y", xkmsKeyID(kmsTenantKeyPrefix+"x/y"),
		"a name in the reserved tenant namespace reaches the reserved-namespace check unchanged")
}

func TestKMSHierarchicalName_InvalidNameIsInvalidInput(t *testing.T) {
	wrapped := WrapError(api.NewInvalidInputCauseError("invalid key name x/y", stderrors.New("bad")),
		errors.ErrInternal, "kms.manager", "generate failed")
	require.Equal(t, errors.ErrInvalidInput, managerErrorCode(wrapped, errors.ErrInternal),
		"an invalid_input under the manager's own error is invalid input")
	require.Equal(t, errors.ErrInternal, managerErrorCode(stderrors.New("boom"), errors.ErrInternal))

	svc, _ := newValidatingNamespaceKMS(t)
	ctx := tenantctx.WithTenant(context.Background(), namespaceOwnerTenant)

	_, err := svc.GenerateKey(ctx, &GenerateKeyRequest{
		Name:  "bad name!",
		Usage: []KeyUsage{KeyUsageEncrypt, KeyUsageDecrypt},
		KeyAttributes: &xkmssdk.KeyAttributes{
			SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
		},
	})
	require.Error(t, err)
	var qbErr *errors.QBError
	require.True(t, stderrors.As(err, &qbErr))
	require.Equal(t, errors.ErrInvalidInput, qbErr.Code, "a go-xkms validation error is invalid input, not internal")
}
