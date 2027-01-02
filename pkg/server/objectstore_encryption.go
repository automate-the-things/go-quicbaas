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
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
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

// objectStoreKeyRecordPrefix prefixes the catalog KV record that says a storage
// backend's encryption key was created; the backend's name follows.
const objectStoreKeyRecordPrefix = "objectstore-key/"

// ObjectStoreKeyMissingError reports a storage backend that was used before
// and whose encryption key the KMS no longer holds, as after a restore that
// left the KMS out. A new key would not open the objects already stored.
type ObjectStoreKeyMissingError struct {
	Backend string
	KeyID   string
}

func (e *ObjectStoreKeyMissingError) Error() string {
	return fmt.Sprintf("storage backend %q was used before and the KMS does not hold its encryption key %q: "+
		"restore the node's KMS keys from the backup its objects belong to", e.Backend, e.KeyID)
}

// objectStoreKeyHistory answers whether a storage backend was used before, so
// that its key is generated for a new one only.
type objectStoreKeyHistory interface {
	// used reports whether the backend's key was created before or the
	// backend holds an object.
	used(ctx context.Context) (bool, error)
	// record stores durably that the backend's key was created.
	record(ctx context.Context) error
}

// backendKeyHistory is the objectStoreKeyHistory of one configured backend. A
// record in the catalog's KV and the backend's own objects each count, so a
// restore that brings back only one of them is still recognized.
type backendKeyHistory struct {
	kv      catalog.KV
	name    string
	keyID   string
	backend *config.StorageBackendConfig
}

func (h *backendKeyHistory) records() (*catalog.KVRecordStore, error) {
	return catalog.NewKVRecordStore(h.kv)
}

func (h *backendKeyHistory) used(ctx context.Context) (used bool, err error) {
	records, err := h.records()
	if err != nil {
		return false, err
	}
	_, err = records.Get(ctx, objectStoreKeyRecordPrefix+h.name)
	if err == nil {
		return true, nil
	}
	var missing *catalog.KVKeyNotFoundError
	if !errors.As(err, &missing) {
		return false, err
	}

	// The names alone are read, so the backend is opened without encryption
	// and closed again.
	backends, err := newBackendMgr(catalog.DefaultBackendManagerConfig())
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, backends.Close()) }()
	if err := backends.RegisterBackend(h.name, &catalog.BackendConfig{
		Type: h.backend.Type, Enabled: true, Settings: h.backend.Config,
	}); err != nil {
		return false, err
	}
	store, err := backends.GetBackend(h.name)
	if err != nil {
		return false, err
	}
	names, err := store.ListWithContext(ctx, "")
	if err != nil {
		return false, err
	}
	return len(names) > 0, nil
}

func (h *backendKeyHistory) record(ctx context.Context) error {
	records, err := h.records()
	if err != nil {
		return err
	}
	_, err = records.PutIfAbsent(ctx, objectStoreKeyRecordPrefix+h.name, []byte(h.keyID))
	return err
}

// ensureObjectStoreKey makes sure the key that wraps the data keys of a
// backend's objects exists. It is generated only when the KMS reports it
// missing and the backend is new: after any other failure the key may exist,
// and a second one would not open the objects already stored. The record is
// written once the key exists and before any object is, so a start that stops
// in between leaves a backend the next start completes.
func ensureObjectStoreKey(ctx context.Context, keys objectStoreKeyManager, backend, keyID string, history objectStoreKeyHistory) error {
	_, err := keys.GetKey(ctx, keyID)
	if err != nil {
		if !qberrors.IsNotFound(err) && !errors.Is(err, kms.ErrKeyNotFound) {
			return fmt.Errorf("look up object store key %s: %w", keyID, err)
		}
		used, err := history.used(ctx)
		if err != nil {
			return fmt.Errorf("look up whether storage backend %s was used before: %w", backend, err)
		}
		if used {
			return &ObjectStoreKeyMissingError{Backend: backend, KeyID: keyID}
		}
		if _, err := keys.GenerateKey(ctx, &xkmssdk.KeyAttributes{
			CN:                 keyID,
			KeyType:            xkmssdk.KeyTypeEncryption,
			SymmetricAlgorithm: xkmssdk.SymmetricAES256GCM,
		}); err != nil {
			return fmt.Errorf("create object store key %s: %w", keyID, err)
		}
	}
	if err := history.record(ctx); err != nil {
		return fmt.Errorf("record object store key %s: %w", keyID, err)
	}
	return nil
}

// objectStoreEncryption returns the encryption of the configured storage
// backend name, whose objects the KMS key it names protects. The key is
// created for a backend that was never used; kv is the catalog's, which keeps
// that record.
func (s *Server) objectStoreEncryption(ctx context.Context, kv catalog.KV, name string, backend *config.StorageBackendConfig, log interfaces.Logger) (*catalog.BackendEncryption, error) {
	if s.kmsManager == nil {
		return nil, errObjectStoreKMSUnavailable
	}
	keyID := backend.EncryptionKey()
	history := &backendKeyHistory{kv: kv, name: name, keyID: keyID, backend: backend}
	if err := ensureObjectStoreKey(ctx, s.kmsManager, name, keyID, history); err != nil {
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
