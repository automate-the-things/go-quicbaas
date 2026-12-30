package descriptor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	qrdbkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// The go-qrdb keyspaces of a tenant's desired state, in the store of the
// tenant that declares it. The tenant is not part of a key: its store is.
const (
	keyPrefix = "descriptor/objects/"
	setPrefix = "descriptor/sets/"
)

// ErrConflict is returned when another writer changed the set or one of its
// objects between the read and the write. Nothing was stored; the caller
// applies again on a fresh read.
var ErrConflict = fmt.Errorf("%w: the descriptor set changed under the write", ErrStore)

// KVStore holds tenants' desired state in go-qrdb: one key for each object and
// one for each set, in the store of the tenant that declares them. Every call
// is scoped to one tenant.
type KVStore struct {
	resolver qrdbsdk.TenantStoreResolver
}

// NewKVStore returns a store over the tenant stores resolver answers.
//
// The store keeps no tenant store: every call asks resolver anew, because the
// node replaces its service graph, and a store resolved from an earlier graph
// reads storage that may be closed.
func NewKVStore(resolver qrdbsdk.TenantStoreResolver) (*KVStore, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: a store needs a tenant store resolver", ErrStore)
	}
	return &KVStore{resolver: resolver}, nil
}

func checkTenant(tenant string) error {
	if strings.TrimSpace(tenant) == "" || strings.Contains(tenant, "/") {
		return fmt.Errorf("%w: %q", ErrTenant, tenant)
	}
	return nil
}

// tenantStore checks tenant and resolves its store. A store that cannot be
// resolved, a sealed tenant's above all, is an error and never a tenant that
// declares nothing.
func (s *KVStore) tenantStore(ctx context.Context, tenant string) (qrdbsdk.KVStore, error) {
	if err := checkTenant(tenant); err != nil {
		return nil, err
	}
	kv, err := s.resolver.Resolve(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve the store of tenant %q: %w", ErrStore, tenant, err)
	}
	if kv == nil {
		return nil, fmt.Errorf("%w: tenant %q resolved to no store", ErrStore, tenant)
	}
	return kv, nil
}

func objectKey(ref Ref) string { return keyPrefix + ref.Key() }

func setKey(name string) string { return setPrefix + name }

// read returns the value of key, or nil when it is absent: go-qrdb answers a
// missing key with nil and no error, or with a not-found error.
func read(ctx context.Context, kv qrdbsdk.KVStore, key string) ([]byte, error) {
	raw, err := kv.Get(ctx, key)
	if qberrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrStore, key, err)
	}
	return raw, nil
}

func decodeObject(key string, raw []byte) (*Object, error) {
	var o Object
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrStore, key, err)
	}
	o.revision = raw
	return &o, nil
}

// Get returns the object ref names, or ErrNotFound.
func (s *KVStore) Get(ctx context.Context, tenant string, ref Ref) (*Object, error) {
	kv, err := s.tenantStore(ctx, tenant)
	if err != nil {
		return nil, err
	}
	key := objectKey(ref)
	raw, err := read(ctx, kv, key)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	return decodeObject(key, raw)
}

// List returns the tenant's objects of every set, in key order.
func (s *KVStore) List(ctx context.Context, tenant string) ([]*Object, error) {
	kv, err := s.tenantStore(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var out []*Object
	err = kv.Scan(ctx, keyPrefix, func(key string, value []byte) error {
		o, err := decodeObject(key, value)
		if err != nil {
			return err
		}
		out = append(out, o)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: scan %s of tenant %q: %w", ErrStore, keyPrefix, tenant, err)
	}
	// A tenant store does not promise to scan in key order.
	slices.SortFunc(out, func(a, b *Object) int { return strings.Compare(a.Ref.Key(), b.Ref.Key()) })
	return out, nil
}

// readSet returns the record of the tenant's set name; a set never applied
// has generation 0.
func (s *KVStore) readSet(ctx context.Context, tenant, name string) (*setRecord, error) {
	kv, err := s.tenantStore(ctx, tenant)
	if err != nil {
		return nil, err
	}
	key := setKey(name)
	raw, err := read(ctx, kv, key)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return &setRecord{Name: name}, nil
	}
	rec := &setRecord{revision: raw}
	if err := json.Unmarshal(raw, rec); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrStore, key, err)
	}
	return rec, nil
}

// guard is the condition of one key read for the commit: nil when the key was
// absent, which go-qrdb reads as "must be absent", and the value read
// otherwise. A stored record is JSON, so it is never empty.
func guard(key string, revision []byte) qrdbkvstore.Guard {
	if len(revision) == 0 {
		return qrdbkvstore.Guard{Key: key}
	}
	return qrdbkvstore.Guard{Key: key, Value: revision}
}

// commit writes objs and raises the generation of set in one go-qrdb guarded
// batch in the tenant's store, which holds only while the set and every
// object are as they were read.
func (s *KVStore) commit(ctx context.Context, tenant string, set *setRecord, objs []*Object) error {
	kv, err := s.tenantStore(ctx, tenant)
	if err != nil {
		return err
	}
	batch, ok := kv.(qrdbkvstore.MultiGuardedBatchKVStore)
	if !ok {
		return fmt.Errorf("%w: the store of tenant %q has no guarded batch", ErrNotAtomic, tenant)
	}
	key := setKey(set.Name)
	generation := set.Generation + 1
	raw, err := json.Marshal(setRecord{Name: set.Name, Generation: generation})
	if err != nil {
		return fmt.Errorf("%w: encode %s: %w", ErrStore, key, err)
	}
	held, next := map[string][]byte{key: set.revision}, map[string][]byte{key: raw}
	for _, o := range objs {
		k := objectKey(o.Ref)
		o.Generation = generation
		if next[k], err = json.Marshal(o); err != nil {
			return fmt.Errorf("%w: encode %s: %w", ErrStore, k, err)
		}
		held[k] = o.revision
	}
	guards := make([]qrdbkvstore.Guard, 0, len(held))
	for _, k := range slices.Sorted(maps.Keys(held)) {
		guards = append(guards, guard(k, held[k]))
	}
	writes := make([]qrdbkvstore.KV, 0, len(next))
	for _, k := range slices.Sorted(maps.Keys(next)) {
		writes = append(writes, qrdbkvstore.KV{Key: k, Value: next[k]})
	}
	applied, err := batch.PutAllIfAllUnchanged(ctx, guards, writes)
	if err != nil {
		var unsupported *qrdbkvstore.GuardedBatchUnsupportedError
		if errors.As(err, &unsupported) {
			// The node refused the batch as a capability it lacks: the
			// proposal changed nothing, and single writes would not be one
			// transaction.
			return fmt.Errorf("%w: the store of tenant %q: %w", ErrNotAtomic, tenant, err)
		}
		// The outcome is unknown: the batch may or may not have landed. The
		// caller reads again before it applies again.
		return fmt.Errorf("%w: write set %q of tenant %q: %w", ErrStore, set.Name, tenant, err)
	}
	if !applied {
		return fmt.Errorf("%w: set %q of tenant %q", ErrConflict, set.Name, tenant)
	}
	return nil
}
