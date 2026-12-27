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

package server

import (
	"context"
	"errors"
	"fmt"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// errObjectStoreKMSUnavailable is returned when a storage backend must encrypt
// its objects on a node that runs no KMS.
var errObjectStoreKMSUnavailable = errors.New("the storage backend encrypts its objects and the node has no KMS")

// objectStoreKeyManager is the part of the KMS service ensureObjectStoreKey
// uses.
type objectStoreKeyManager interface {
	GetKey(ctx context.Context, keyID string) (interface{}, error)
	GenerateKey(ctx context.Context, attrs *xkmssdk.KeyAttributes) (interface{}, error)
}

// ensureObjectStoreKey makes sure the key that wraps the data keys of a
// backend's objects exists. It is generated only when the KMS reports it
// missing: after any other failure the key may exist, and a second one would
// not open the objects already stored.
func ensureObjectStoreKey(ctx context.Context, keys objectStoreKeyManager, keyID string) error {
	_, err := keys.GetKey(ctx, keyID)
	if err == nil {
		return nil
	}
	if !qberrors.IsNotFound(err) && !errors.Is(err, kms.ErrKeyNotFound) {
		return fmt.Errorf("look up object store key %s: %w", keyID, err)
	}
	if _, err := keys.GenerateKey(ctx, &xkmssdk.KeyAttributes{
		CN:                 keyID,
		KeyType:            xkmssdk.KeyTypeEncryption,
		SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
	}); err != nil {
		return fmt.Errorf("create object store key %s: %w", keyID, err)
	}
	return nil
}

// objectStoreEncryption returns the encryption of a storage backend whose
// objects the KMS key keyID protects, creating the key when it is missing.
func (s *Server) objectStoreEncryption(ctx context.Context, keyID string, log interfaces.Logger) (*catalog.BackendEncryption, error) {
	if s.kmsManager == nil {
		return nil, errObjectStoreKMSUnavailable
	}
	if err := ensureObjectStoreKey(ctx, s.kmsManager, keyID); err != nil {
		return nil, err
	}
	provider, err := newKMSDEKProviderFn(&catalog.KMSDEKProviderConfig{KMSManager: s.kmsManager, Logger: log})
	if err != nil {
		return nil, err
	}
	resolver, err := s.newObjectStoreResolver()
	if err != nil {
		return nil, err
	}
	manager, err := newEncryptionManagerFn(provider, resolver)
	if err != nil {
		return nil, err
	}
	if err := manager.ValidateKey(ctx, keyID); err != nil {
		return nil, err
	}
	return &catalog.BackendEncryption{Manager: manager, KeyID: keyID}, nil
}
