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

package volume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// The two keyspaces of the package in a tenant's store.
const (
	recordPrefix     = "volumes/record/"
	attachmentPrefix = "volumes/attachment/"
)

// writerKind is the kind a writer-class refusal names.
const writerKind = "volume"

// Store keeps volumes and their attachments in the store of the tenant that
// owns them. Every method takes the tenant from the verified identity in the
// context and refuses a context without one; none takes a tenant argument.
type Store struct {
	resolver qrdbsdk.TenantStoreResolver
}

// NewStore returns a Store over the tenants' stores resolver gives.
func NewStore(resolver qrdbsdk.TenantStoreResolver) (*Store, error) {
	if resolver == nil {
		return nil, ErrNoResolver
	}
	return &Store{resolver: resolver}, nil
}

// Create records a new volume of the caller's tenant, managed by the writer
// class in the context. A name the tenant already uses is refused with
// ErrExists.
func (s *Store) Create(ctx context.Context, spec Spec) (*Volume, error) {
	const op = "volume.Create"
	kv, tenant, err := s.guardedKV(ctx, op, spec.Name)
	if err != nil {
		return nil, err
	}
	if err := spec.validate(); err != nil {
		return nil, &Error{Op: op, Volume: spec.Name, Err: err}
	}
	writer, _ := writerclass.WriterFrom(ctx)
	if err := writerclass.Check(writerclass.Record{}, writer, writerclass.OpCreate); err != nil {
		var refused *writerclass.RefusedError
		if errors.As(err, &refused) {
			refused.Kind, refused.Name = writerKind, spec.Name
		}
		return nil, &Error{Op: op, Volume: spec.Name, Err: err}
	}
	record := &Volume{Spec: spec, Tenant: tenant, Writer: writer}
	created, err := putNew(ctx, kv, recordPrefix+spec.Name, record)
	if err != nil {
		return nil, storeFailed(op, spec.Name, err)
	}
	if !created {
		return nil, &Error{Op: op, Volume: spec.Name, Err: ErrExists}
	}
	return record, nil
}

// Get returns the named volume of the caller's tenant, or ErrNotFound.
func (s *Store) Get(ctx context.Context, name string) (*Volume, error) {
	const op = "volume.Get"
	kv, _, err := s.tenantKV(ctx, op, name)
	if err != nil {
		return nil, err
	}
	return getVolume(ctx, kv, op, name)
}

// List returns the volumes of the caller's tenant, ordered by name.
func (s *Store) List(ctx context.Context) ([]*Volume, error) {
	const op = "volume.List"
	kv, _, err := s.tenantKV(ctx, op, "")
	if err != nil {
		return nil, err
	}
	var volumes []*Volume
	err = kv.Scan(ctx, recordPrefix, func(_ string, raw []byte) error {
		record := new(Volume)
		if err := json.Unmarshal(raw, record); err != nil {
			return err
		}
		volumes = append(volumes, record)
		return nil
	})
	if err != nil {
		return nil, storeFailed(op, "", err)
	}
	slices.SortFunc(volumes, func(a, b *Volume) int { return strings.Compare(a.Name, b.Name) })
	return volumes, nil
}

// Attach records that holder has the named volume on node. The store decides
// between writers: exactly one gets the attachment and every other one is
// refused with ErrAttached.
func (s *Store) Attach(ctx context.Context, name, node, holder string) (*Attachment, error) {
	const op = "volume.Attach"
	kv, _, err := s.guardedKV(ctx, op, name)
	if err != nil {
		return nil, err
	}
	if node == "" || holder == "" {
		return nil, &Error{Op: op, Volume: name, Err: fmt.Errorf("%w: a node and a holder are required", ErrInvalid)}
	}
	if _, err := getVolume(ctx, kv, op, name); err != nil {
		return nil, err
	}
	attachment := &Attachment{Volume: name, Node: node, Holder: holder}
	attached, err := putNew(ctx, kv, attachmentPrefix+name, attachment)
	if err != nil {
		return nil, storeFailed(op, name, err)
	}
	if !attached {
		return nil, &Error{Op: op, Volume: name, Err: ErrAttached}
	}
	return attachment, nil
}

// GetAttachment returns the attachment of the named volume. It answers
// ErrNotFound for a volume the tenant does not have and ErrNotAttached for
// one that is not attached.
func (s *Store) GetAttachment(ctx context.Context, name string) (*Attachment, error) {
	const op = "volume.GetAttachment"
	kv, _, err := s.tenantKV(ctx, op, name)
	if err != nil {
		return nil, err
	}
	if _, err := getVolume(ctx, kv, op, name); err != nil {
		return nil, err
	}
	attachment, err := load[Attachment](ctx, kv, attachmentPrefix+name)
	if err != nil {
		return nil, storeFailed(op, name, err)
	}
	if attachment == nil {
		return nil, &Error{Op: op, Volume: name, Err: ErrNotAttached}
	}
	return attachment, nil
}

// tenantKV returns the store of the caller's tenant, and the tenant.
func (s *Store) tenantKV(ctx context.Context, op, name string) (qrdbsdk.KVStore, string, error) {
	tenant, err := tenantctx.FromContext(ctx, op)
	if err != nil {
		return nil, "", &Error{Op: op, Volume: name, Err: fmt.Errorf("%w: %w", ErrNoTenant, err)}
	}
	kv, err := s.resolver.Resolve(ctx, tenant)
	if err != nil {
		return nil, "", storeFailed(op, name, err)
	}
	return kv, tenant, nil
}

// guardedKV is tenantKV for a write: it refuses a store that cannot decide a
// contested one.
func (s *Store) guardedKV(ctx context.Context, op, name string) (qrdbsdk.AtomicKVStore, string, error) {
	kv, tenant, err := s.tenantKV(ctx, op, name)
	if err != nil {
		return nil, "", err
	}
	atomic, ok := kv.(qrdbsdk.AtomicKVStore)
	if !ok {
		return nil, "", storeFailed(op, name, ErrGuardedWriteUnsupported)
	}
	return atomic, tenant, nil
}

// getVolume reads a volume from its tenant's store.
func getVolume(ctx context.Context, kv qrdbsdk.KVStore, op, name string) (*Volume, error) {
	record, err := load[Volume](ctx, kv, recordPrefix+name)
	if err != nil {
		return nil, storeFailed(op, name, err)
	}
	if record == nil {
		return nil, &Error{Op: op, Volume: name, Err: ErrNotFound}
	}
	return record, nil
}

// load reads the record under key; an absent one is (nil, nil).
func load[E any](ctx context.Context, kv qrdbsdk.KVStore, key string) (*E, error) {
	raw, err := kv.Get(ctx, key)
	if err != nil || raw == nil {
		return nil, err
	}
	record := new(E)
	if err := json.Unmarshal(raw, record); err != nil {
		return nil, err
	}
	return record, nil
}

// putNew writes record under key only if the key is free, and reports whether
// it did.
func putNew(ctx context.Context, kv qrdbsdk.AtomicKVStore, key string, record any) (bool, error) {
	raw, err := json.Marshal(record)
	if err != nil {
		return false, err
	}
	return kv.PutIfAbsent(ctx, key, raw)
}
