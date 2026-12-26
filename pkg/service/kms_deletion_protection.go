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

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// kmsDeletionProtectionPrefix is the KVStore namespace for the records of
// keys that have deletion protection.
const kmsDeletionProtectionPrefix = "kms:delprotect:"

// kmsDeletionProtectionKey returns the KVStore key of the deletion protection
// record for a tenant-scoped key ID.
func kmsDeletionProtectionKey(scopedKeyID string) string {
	return kmsDeletionProtectionPrefix + scopedKeyID
}

// persistDeletionProtection records that the key has deletion protection.
// The manager's metadata is held in memory only, so the record is what keeps
// the protection across a restart. When kvStore is nil (not configured) only
// the metadata counts.
func (k *kmsServiceImpl) persistDeletionProtection(ctx context.Context, scopedKeyID string) error {
	if k.kvStore == nil {
		return nil
	}
	if err := k.kvStore.Put(ctx, kmsDeletionProtectionKey(scopedKeyID), []byte("1")); err != nil {
		return WrapError(err, errors.ErrStorage, "kms.persistDeletionProtection", "failed to store deletion protection")
	}
	return nil
}

// removeDeletionProtection deletes the key's deletion protection record. A
// record that does not exist is already removed.
func (k *kmsServiceImpl) removeDeletionProtection(ctx context.Context, scopedKeyID string) error {
	if k.kvStore == nil {
		return nil
	}
	if err := k.kvStore.Delete(ctx, kmsDeletionProtectionKey(scopedKeyID)); err != nil && !errors.IsNotFound(err) {
		return WrapError(err, errors.ErrStorage, "kms.removeDeletionProtection", "failed to remove deletion protection")
	}
	return nil
}

// protectCreatedKey stores the deletion protection of a key the calling
// operation op just created. A key whose protection is not stored must not
// exist, so on failure the key is deleted; a cleanup that fails is carried in
// the returned error.
func (k *kmsServiceImpl) protectCreatedKey(ctx context.Context, scopedKeyID, op string) error {
	err := k.persistDeletionProtection(ctx, scopedKeyID)
	if err == nil {
		return nil
	}
	if delErr := k.kmsManager.DeleteKey(ctx, scopedKeyID); delErr != nil {
		err = stderrors.Join(err, delErr)
	}
	return WrapError(err, errors.ErrStorage, op, "failed to store deletion protection")
}

// deletionProtected reports whether the key has deletion protection, by its
// metadata or by its stored record. An error means the question could not be
// answered, and the caller must not delete the key.
func (k *kmsServiceImpl) deletionProtected(ctx context.Context, scopedKeyID string) (bool, error) {
	keyData, err := k.kmsManager.GetKey(ctx, scopedKeyID)
	if err != nil && !stderrors.Is(err, kms.ErrKeyNotFound) {
		return false, kmsLookupError(err, "kms.DeleteKey")
	}
	if err == nil {
		switch meta := keyData.(type) {
		case *kms.KeyMetadata:
			if meta != nil && meta.DeletionProtection {
				return true, nil
			}
		case *KeyMetadata:
			if meta != nil && meta.DeletionProtection {
				return true, nil
			}
		}
	}

	if k.kvStore == nil {
		return false, nil
	}
	record, err := k.kvStore.Get(ctx, kmsDeletionProtectionKey(scopedKeyID))
	if err != nil {
		if errors.IsNotFound(err) {
			return false, nil
		}
		return false, WrapError(err, errors.ErrStorage, "kms.DeleteKey", "failed to read deletion protection")
	}
	return len(record) > 0, nil
}
