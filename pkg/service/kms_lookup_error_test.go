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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// TestKMSService_LookupErrorKeepsItsCode checks that a verb that looks a key up
// first reports a missing key only for a missing key: a lookup the store could
// not complete keeps the store's code.
func TestKMSService_LookupErrorKeepsItsCode(t *testing.T) {
	const keyID = "lookup-key"

	verbs := []struct {
		name string
		call func(ctx context.Context, svc *kmsServiceImpl) error
	}{
		{"RotateKey", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.RotateKey(ctx, &RotateKeyRequest{KeyID: keyID})
			return err
		}},
		{"UpdateKeyMetadata", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.UpdateKeyMetadata(ctx, &UpdateKeyMetadataRequest{KeyID: keyID, Tags: map[string]string{"env": "test"}})
			return err
		}},
		{"SetKeyPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.SetKeyPolicy(ctx, &SetKeyPolicyRequest{KeyID: keyID, Policy: &KeyPolicy{KeyID: keyID}})
			return err
		}},
		{"GetKeyPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.GetKeyPolicy(ctx, &GetKeyPolicyRequest{KeyID: keyID})
			return err
		}},
		{"DeleteKeyPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.DeleteKeyPolicy(ctx, &DeleteKeyPolicyRequest{KeyID: keyID})
			return err
		}},
		{"SetKeyRotationPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.SetKeyRotationPolicy(ctx, &SetKeyRotationPolicyRequest{
				KeyID:  keyID,
				Policy: &RotationPolicy{AutoRotate: true, Interval: time.Hour},
			})
			return err
		}},
		{"GetKeyRotationPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.GetKeyRotationPolicy(ctx, &GetKeyRotationPolicyRequest{KeyID: keyID})
			return err
		}},
		{"DeleteKeyRotationPolicy", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.DeleteKeyRotationPolicy(ctx, &DeleteKeyRotationPolicyRequest{KeyID: keyID})
			return err
		}},
		{"UpdateKeyStatus", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.UpdateKeyStatus(ctx, &UpdateKeyStatusRequest{KeyID: keyID, Status: KeyStatusDisabled})
			return err
		}},
		{"ListKeyVersions", func(ctx context.Context, svc *kmsServiceImpl) error {
			_, err := svc.ListKeyVersions(ctx, &ListKeyVersionsRequest{KeyID: keyID})
			return err
		}},
	}

	lookups := []struct {
		name     string
		err      error
		wantCode quicbaasErrors.ErrorCode
	}{
		{"plain error", stderrors.New("backend unavailable"), quicbaasErrors.ErrInternal},
		{
			"storage error",
			&quicbaasErrors.QBError{Code: quicbaasErrors.ErrStorage, Err: stderrors.New("disk read failed")},
			quicbaasErrors.ErrStorage,
		},
		{
			"missing key",
			&quicbaasErrors.QBError{Code: quicbaasErrors.ErrNotFound, Err: kms.ErrKeyNotFound},
			quicbaasErrors.ErrNotFound,
		},
	}

	for _, verb := range verbs {
		for _, lookup := range lookups {
			t.Run(verb.name+"/"+lookup.name, func(t *testing.T) {
				lookedUp := false
				mgr := newMockKMSManager()
				mgr.getKeyFn = func(context.Context, string) (interface{}, error) {
					lookedUp = true
					return nil, lookup.err
				}
				svc := newKMSService(mgr, newMockLogger())
				svc.SetKVStore(&mockKVStoreForKMS{data: make(map[string][]byte)})

				err := verb.call(systemTenantCtx(), svc)

				require.Error(t, err)
				require.True(t, lookedUp, "the verb must reach the key lookup")
				require.ErrorIs(t, err, lookup.err)
				var qbErr *quicbaasErrors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, lookup.wantCode, qbErr.Code)
				if lookup.wantCode != quicbaasErrors.ErrNotFound {
					assert.NotContains(t, err.Error(), "key not found")
				}
			})
		}
	}
}
