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

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// kmsDefaultKeyPrefix is the KVStore namespace for each tenant's default key.
const kmsDefaultKeyPrefix = "kms:default-key:"

// kmsDefaultKeyKey returns the KVStore key of tenantID's default key record.
func kmsDefaultKeyKey(tenantID string) string {
	return kmsDefaultKeyPrefix + tenantListPrefix(tenantID)
}

// swapDefaultKey stores name as tenantID's default key and returns the name it
// replaces, or "" when there was none. The record is in the replicated KVStore,
// so it survives a restart and every node reads the same one. Without a
// KVStore it returns ErrUnavailable: a default that cannot be stored must not
// be silently dropped.
func (k *kmsServiceImpl) swapDefaultKey(ctx context.Context, tenantID, name string) (string, error) {
	const op = "kms.SetDefaultKey"
	if k.kvStore == nil {
		return "", NewError(errors.ErrUnavailable, op, "default key store is not configured")
	}

	k.defaultKeyMu.Lock()
	defer k.defaultKeyMu.Unlock()

	storeKey := kmsDefaultKeyKey(tenantID)
	previous, err := k.kvStore.Get(ctx, storeKey)
	if err != nil && !errors.IsNotFound(err) {
		return "", WrapError(err, errors.ErrStorage, op, "failed to read the default key")
	}
	if err := k.kvStore.Put(ctx, storeKey, []byte(name)); err != nil {
		return "", WrapError(err, errors.ErrStorage, op, "failed to store the default key")
	}
	return string(previous), nil
}
