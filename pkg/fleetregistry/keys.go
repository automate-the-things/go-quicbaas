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

package fleetregistry

import (
	"context"
	"errors"
	"strings"
	"sync"
)

const (
	// keySeparator delimits key segments. It is forbidden inside a segment, so
	// segment boundaries are unambiguous and prefixes cannot be forged.
	keySeparator = "/"

	// fleetNodeKeyspace holds FleetNode records:
	// orch/agent/{tenantID}/{nodeID}.
	fleetNodeKeyspace = "orch/agent/"
)

// ErrInvalidKeySegment indicates an identifier cannot be used as a key segment.
var ErrInvalidKeySegment = errors.New("fleet registry: invalid key segment")

// KeySegmentError reports an identifier that cannot safely form a key segment.
type KeySegmentError struct {
	Field   string
	Value   string
	Message string
}

// Error implements the error interface.
func (e *KeySegmentError) Error() string {
	return ErrInvalidKeySegment.Error() + ": " + e.Field + ": " + e.Message
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *KeySegmentError) Unwrap() error { return ErrInvalidKeySegment }

// validateKeySegment rejects an identifier that would break the tenant
// isolation of the key layout: an empty segment collapses two keys into one,
// and one containing the separator could leave its tenant's subtree.
func validateKeySegment(field, value string) error {
	if value == "" {
		return &KeySegmentError{Field: field, Value: value, Message: "must not be empty"}
	}
	if strings.Contains(value, keySeparator) {
		return &KeySegmentError{Field: field, Value: value, Message: "must not contain " + keySeparator}
	}
	return nil
}

// tenantPrefix returns the scan prefix covering every record of keyspace that
// tenantID owns.
func tenantPrefix(keyspace, tenantID string) (string, error) {
	if err := validateKeySegment("tenant_id", tenantID); err != nil {
		return "", err
	}
	return keyspace + tenantID + keySeparator, nil
}

// entityKey returns the key addressing one record inside its tenant's subtree.
func entityKey(keyspace, tenantID, idField, id string) (string, error) {
	prefix, err := tenantPrefix(keyspace, tenantID)
	if err != nil {
		return "", err
	}
	if err := validateKeySegment(idField, id); err != nil {
		return "", err
	}
	return prefix + id, nil
}

// idFromKey returns the trailing identifier of a key produced by entityKey.
func idFromKey(key, prefix string) string { return strings.TrimPrefix(key, prefix) }

// guardedCreator is the store's create-if-absent, decided inside the store so
// that of several nodes creating one key exactly one succeeds.
type guardedCreator interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (stored bool, err error)
}

// guardedDeleter is the store's delete of a key that still holds expected.
type guardedDeleter interface {
	CompareAndDelete(ctx context.Context, key string, expected []byte) (deleted bool, err error)
}

// keyedMutex serializes read-modify-write sequences per key within this
// process. It decides nothing across nodes: a contested create is decided by
// the store (guardedCreator).
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// lock acquires the mutex guarding key and returns its release function.
func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = make(map[string]*sync.Mutex)
	}
	mu, ok := k.locks[key]
	if !ok {
		mu = &sync.Mutex{}
		k.locks[key] = mu
	}
	k.mu.Unlock()

	mu.Lock()
	return mu.Unlock
}
