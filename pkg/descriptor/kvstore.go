package descriptor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// The go-qrdb keyspaces of tenants' desired state, on the platform shard.
const (
	keyPrefix = "__sys:descriptor/objects/"
	setPrefix = "__sys:descriptor/sets/"
)

// Guard writes every key of next only while every key of held still holds
// what the writer read, all in one transaction: the compare-and-swap writer
// of the shard (cas.Writer). An empty held value means the key was absent.
type Guard interface {
	Commit(ctx context.Context, held, next map[string][]byte) (bool, error)
}

// Reader reads the shard's key-value store (serviceplane.QRDBReader).
type Reader interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error
}

// ErrConflict is returned when another writer changed the set or one of its
// objects between the read and the write. Nothing was stored; the caller
// applies again on a fresh read.
var ErrConflict = fmt.Errorf("%w: the descriptor set changed under the write", ErrStore)

// KVStore holds tenants' desired state in go-qrdb: one key for each object and
// one for each set. Every call is scoped to one tenant.
type KVStore struct {
	guard Guard
	kv    Reader
}

// NewKVStore returns a store over guard and kv.
func NewKVStore(guard Guard, kv Reader) (*KVStore, error) {
	if guard == nil || kv == nil {
		return nil, fmt.Errorf("%w: a store needs a guard and a reader", ErrStore)
	}
	return &KVStore{guard: guard, kv: kv}, nil
}

func checkTenant(tenant string) error {
	if strings.TrimSpace(tenant) == "" || strings.Contains(tenant, "/") {
		return fmt.Errorf("%w: %q", ErrTenant, tenant)
	}
	return nil
}

func objectKey(tenant string, ref Ref) (string, error) {
	if err := checkTenant(tenant); err != nil {
		return "", err
	}
	return keyPrefix + tenant + "/" + ref.Key(), nil
}

func setKey(tenant, name string) (string, error) {
	if err := checkTenant(tenant); err != nil {
		return "", err
	}
	return setPrefix + tenant + "/" + name, nil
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
	key, err := objectKey(tenant, ref)
	if err != nil {
		return nil, err
	}
	raw, err := s.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) || (err == nil && raw == nil) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrStore, key, err)
	}
	return decodeObject(key, raw)
}

// List returns the tenant's objects of every set, in key order.
func (s *KVStore) List(ctx context.Context, tenant string) ([]*Object, error) {
	if err := checkTenant(tenant); err != nil {
		return nil, err
	}
	prefix := keyPrefix + tenant + "/"
	var out []*Object
	err := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		o, err := decodeObject(key, value)
		if err != nil {
			return err
		}
		out = append(out, o)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: scan %s: %w", ErrStore, prefix, err)
	}
	return out, nil
}

// readSet returns the record of the tenant's set name; a set never applied
// has generation 0.
func (s *KVStore) readSet(ctx context.Context, tenant, name string) (*setRecord, error) {
	key, err := setKey(tenant, name)
	if err != nil {
		return nil, err
	}
	raw, err := s.kv.Get(ctx, key)
	if qberrors.IsNotFound(err) || (err == nil && raw == nil) {
		return &setRecord{Name: name}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrStore, key, err)
	}
	rec := &setRecord{revision: raw}
	if err := json.Unmarshal(raw, rec); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %w", ErrStore, key, err)
	}
	return rec, nil
}

// commit writes objs and raises the generation of set in one transaction,
// which holds only while the set and every object are as they were read.
func (s *KVStore) commit(ctx context.Context, tenant string, set *setRecord, objs []*Object) error {
	key, err := setKey(tenant, set.Name)
	if err != nil {
		return err
	}
	generation := set.Generation + 1
	raw, err := json.Marshal(setRecord{Name: set.Name, Generation: generation})
	if err != nil {
		return fmt.Errorf("%w: encode %s: %w", ErrStore, key, err)
	}
	held, next := map[string][]byte{key: set.revision}, map[string][]byte{key: raw}
	for _, o := range objs {
		k, err := objectKey(tenant, o.Ref)
		if err != nil {
			return err
		}
		o.Generation = generation
		if next[k], err = json.Marshal(o); err != nil {
			return fmt.Errorf("%w: encode %s: %w", ErrStore, k, err)
		}
		held[k] = o.revision
	}
	ok, err := s.guard.Commit(ctx, held, next)
	if err != nil {
		return fmt.Errorf("%w: write set %q of tenant %q: %w", ErrStore, set.Name, tenant, err)
	}
	if !ok {
		return fmt.Errorf("%w: set %q of tenant %q", ErrConflict, set.Name, tenant)
	}
	return nil
}
