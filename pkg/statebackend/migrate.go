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

package statebackend

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// legacyStateNamespace is the ordinary namespace the handler kept states in
// before they moved to the reserved one (objectscope.StateNamespace).
const legacyStateNamespace = "tfstate"

// errStateExists reports a migration whose target state is already stored
// with other bytes.
var errStateExists = errors.New("statebackend: state already exists in the reserved namespace")

// MigrateLegacyStates moves each named state of tenant from the namespace
// the earlier handler wrote (tfstate:{name}) to the one the handler serves
// ({objectscope.StateNamespace}:{name}), and returns the names it moved.
//
// Only the names given are touched: an ordinary object can carry the old
// prefix, so the operator names the states. Each move runs under the
// state's write guard and is refused while an apply holds the state's lock
// (423), so no handler write runs beside it. A name with no legacy object
// is skipped; a name whose reserved state already holds other bytes is
// refused and its legacy object kept. The legacy object is deleted only
// after the reserved copy is stored, so a failed move loses nothing and can
// be run again.
func MigrateLegacyStates(ctx context.Context, cfg Config, tenant string, names []string) ([]string, error) {
	if cfg.Objects == nil {
		return nil, errors.New("statebackend: migrate: no object storage service")
	}
	if cfg.CatalogKV == nil {
		return nil, errors.New("statebackend: migrate: no catalog KV")
	}
	locks, err := NewCatalogLockStore(cfg.CatalogKV)
	if err != nil {
		return nil, fmt.Errorf("statebackend: migrate: lock store: %w", err)
	}
	return migrateLegacyStates(ctx, cfg.Objects, newLocker(locks), tenant, names)
}

// migrateLegacyStates moves names of tenant over objects, serialized by l.
func migrateLegacyStates(ctx context.Context, objects service.ObjectStorageService, l *locker, tenant string, names []string) ([]string, error) {
	if tenant == "" {
		return nil, errors.New("statebackend: migrate: no tenant")
	}
	for _, name := range names {
		if !validName.MatchString(name) {
			return nil, fmt.Errorf("%w: migrate %q", errInvalidName, name)
		}
	}
	var moved []string
	for _, name := range names {
		var did bool
		err := l.serialize(ctx, tenant, name, func(ctx context.Context) error {
			var err error
			did, err = migrateLegacyState(ctx, objects, l, tenant, name)
			return err
		})
		if err != nil {
			return moved, fmt.Errorf("statebackend: migrate state %q of tenant %q: %w", name, tenant, err)
		}
		if did {
			moved = append(moved, name)
		}
	}
	return moved, nil
}

// migrateLegacyState moves one state; ctx holds its write guard.
func migrateLegacyState(ctx context.Context, objects service.ObjectStorageService, l *locker, tenant, name string) (bool, error) {
	if err := l.admits(ctx, tenant, name, ""); err != nil {
		return false, err
	}
	legacyKey := legacyStateNamespace + ":" + name
	legacy, err := objects.GetObject(ctx, &service.GetObjectRequest{Key: legacyKey, TenantID: tenant})
	if err != nil {
		if service.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read %s: %w", legacyKey, err)
	}
	current, err := objects.GetObject(ctx, &service.GetObjectRequest{Key: objectKey(name), TenantID: tenant})
	switch {
	case err == nil && !bytes.Equal(current.Value, legacy.Value):
		return false, errStateExists
	case err == nil:
		// A move that stored the copy but stopped before the delete.
	case service.IsNotFound(err):
		if _, err := objects.PutObject(objectscope.WithCommitCheck(objectscope.WithStateScope(ctx), l.fence), &service.PutObjectRequest{
			Key:         objectKey(name),
			Value:       legacy.Value,
			ContentType: stateContentType,
			TenantID:    tenant,
		}); err != nil {
			return false, fmt.Errorf("write %s: %w", objectKey(name), err)
		}
	default:
		return false, fmt.Errorf("read %s: %w", objectKey(name), err)
	}
	if _, err := objects.DeleteObject(objectscope.WithCommitCheck(ctx, l.fence), &service.DeleteObjectRequest{Key: legacyKey, TenantID: tenant}); err != nil && !service.IsNotFound(err) {
		return false, fmt.Errorf("delete %s: %w", legacyKey, err)
	}
	return true, nil
}
