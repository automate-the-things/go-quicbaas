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

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// A key lookup that fails keeps its own error code in key safety, export and
// unwrap: only a key the manager reports missing reads as not found, and an
// unwrap stops when it cannot tell whether its target key exists.
func TestKMSService_SafetyExportUnwrap_LookupErrorKeepsItsCode(t *testing.T) {
	const (
		sourceKey = "source-key"
		targetKey = "new-key"
		wrapKey   = "wrapper-key"
	)
	errLookup := stderrors.New("raft: no leader")

	setSafety := func(svc *kmsServiceImpl) error {
		_, err := svc.SetKeySafety(systemTenantCtx(), &SetKeySafetyRequest{KeyID: sourceKey})
		return err
	}
	clearSafety := func(svc *kmsServiceImpl) error {
		_, err := svc.ClearKeySafety(systemTenantCtx(), &ClearKeySafetyRequest{KeyID: sourceKey})
		return err
	}
	export := func(svc *kmsServiceImpl) error {
		_, err := svc.ExportKey(systemTenantCtx(), &ExportKeyRequest{
			KeyID:             sourceKey,
			WrappingKeyID:     wrapKey,
			WrappingAlgorithm: "AES-KW",
		})
		return err
	}
	unwrap := func(svc *kmsServiceImpl) error {
		_, err := svc.UnwrapKey(systemTenantCtx(), &UnwrapKeyRequest{
			KeyID:             targetKey,
			WrappedKey:        []byte("encrypted-data"),
			WrappingKeyID:     wrapKey,
			WrappingAlgorithm: "AES-KW",
			Algorithm:         "AES-256-GCM",
		})
		return err
	}

	lookups := []struct {
		name string
		// failKey is the key whose lookup fails.
		failKey string
		call    func(*kmsServiceImpl) error
		// notFound is the text of the not-found error; it is empty where a
		// missing key is the good case.
		notFound string
	}{
		{"SetKeySafety", sourceKey, setSafety, "key not found: " + sourceKey},
		{"ClearKeySafety", sourceKey, clearSafety, "key not found: " + sourceKey},
		{"ExportKey source key", sourceKey, export, "source key not found: " + sourceKey},
		{"ExportKey wrapping key", wrapKey, export, "wrapping key not found: " + wrapKey},
		{"UnwrapKey target key", targetKey, unwrap, ""},
		{"UnwrapKey wrapping key", wrapKey, unwrap, "wrapping key not found: " + wrapKey},
	}
	failures := []struct {
		name  string
		err   error
		cause error
		code  errors.ErrorCode
	}{
		{"plain error", errLookup, errLookup, errors.ErrInternal},
		{"storage error", &errors.QBError{Code: errors.ErrStorage, Err: errLookup}, errLookup, errors.ErrStorage},
		{"missing key", &errors.QBError{Code: errors.ErrNotFound, Err: kms.ErrKeyNotFound}, nil, errors.ErrNotFound},
	}

	for _, lookup := range lookups {
		for _, failure := range failures {
			missing := failure.code == errors.ErrNotFound
			if missing && lookup.notFound == "" {
				continue
			}
			t.Run(lookup.name+"/"+failure.name, func(t *testing.T) {
				mockMgr := newMockKMSManager()
				svc := newKMSService(mockMgr, newMockLogger())
				mockMgr.getKeyFn = func(_ context.Context, keyID string) (interface{}, error) {
					switch keyID {
					case lookup.failKey:
						return nil, failure.err
					case targetKey:
						return nil, &errors.QBError{Code: errors.ErrNotFound, Err: kms.ErrKeyNotFound}
					default:
						return &KeyMetadata{
							KeyID:      keyID,
							Algorithm:  KeyAlgAES256GCM,
							Version:    1,
							Exportable: true,
							Status:     KeyStatusEnabled,
						}, nil
					}
				}
				var decrypted, imported bool
				mockMgr.decryptFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
					decrypted = true
					return make([]byte, 32), nil
				}
				mockMgr.importKeyFn = func(_ context.Context, keyID string, _ []byte, _ string) (interface{}, error) {
					imported = true
					return &KeyMetadata{KeyID: keyID}, nil
				}

				err := lookup.call(svc)

				assert.False(t, decrypted, "a failed lookup must stop before the decrypt")
				assert.False(t, imported, "a failed lookup must stop before the import")
				require.Error(t, err)
				var qbErr *errors.QBError
				require.ErrorAs(t, err, &qbErr)
				assert.Equal(t, failure.code, qbErr.Code)
				if missing {
					assert.Contains(t, err.Error(), lookup.notFound)
					return
				}
				assert.True(t, stderrors.Is(err, failure.cause), "the cause must be kept")
				assert.NotContains(t, err.Error(), "not found")
			})
		}
	}
}
