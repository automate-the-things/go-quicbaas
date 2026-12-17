package descriptor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// keyPrefix is the go-qrdb keyspace of tenants' desired state.
const keyPrefix = "__sys:descriptor/objects/"

// Guard writes a key only while it holds what the writer read: the
// compare-and-swap writer of the shard (pkg/cas), as the service plane uses.
type Guard interface {
	Create(ctx context.Context, key string, value []byte) (bool, error)
	Swap(ctx context.Context, key string, held, next []byte) (bool, error)
	Delete(ctx context.Context, key string, held []byte) (bool, error)
}

// Reader reads the shard's key-value store (serviceplane.QRDBReader).
type Reader interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error
}

// ErrConflict is returned when another writer changed an object between
// the read and the write.
var ErrConflict = fmt.Errorf("%w: the object changed under the write", ErrStore)

// KVStore is the go-qrdb Store: each object is one key under its tenant's
// prefix, written by compare-and-swap against the value apply read, so a
// write that raced another writer is refused, never lost.
type KVStore struct {
	guard Guard
	kv    Reader
}

// NewKVStore returns a Store over guard and kv.
func NewKVStore(guard Guard, kv Reader) (*KVStore, error) {
	if guard == nil || kv == nil {
		return nil, fmt.Errorf("%w: a store needs a guard and a reader", ErrStore)
	}
	return &KVStore{guard: guard, kv: kv}, nil
}

func tenantPrefix(tenant string) (string, error) {
	if strings.TrimSpace(tenant) == "" || strings.Contains(tenant, "/") {
		return "", fmt.Errorf("%w: %q", ErrTenant, tenant)
	}
	return keyPrefix + tenant + "/", nil
}

func objectKey(tenant string, ref Ref) (string, error) {
	p, err := tenantPrefix(tenant)
	if err != nil {
		return "", err
	}
	return p + ref.Key(), nil
}

func decodeObject(key string, raw []byte) (*Object, error) {
	var o Object
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("%w: decode %s: %v", ErrStore, key, err)
	}
	o.revision = raw
	return &o, nil
}

// Get implements Store.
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

// List implements Store, in key order.
func (s *KVStore) List(ctx context.Context, tenant string) ([]*Object, error) {
	prefix, err := tenantPrefix(tenant)
	if err != nil {
		return nil, err
	}
	var out []*Object
	err = s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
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

// Put implements Store. An object read from the store is swapped against
// what was read; a new one is created only while its key is absent.
func (s *KVStore) Put(ctx context.Context, tenant string, obj *Object) error {
	key, err := objectKey(tenant, obj.Ref)
	if err != nil {
		return err
	}
	next, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("%w: encode %s: %v", ErrStore, key, err)
	}
	var ok bool
	if obj.revision == nil {
		ok, err = s.guard.Create(ctx, key, next)
	} else {
		ok, err = s.guard.Swap(ctx, key, obj.revision, next)
	}
	if err != nil {
		return fmt.Errorf("%w: write %s: %w", ErrStore, key, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrConflict, obj.Ref)
	}
	return nil
}

// Delete implements Store, against the value obj was read with.
func (s *KVStore) Delete(ctx context.Context, tenant string, obj *Object) error {
	key, err := objectKey(tenant, obj.Ref)
	if err != nil {
		return err
	}
	if obj.revision == nil {
		return fmt.Errorf("%w: %s was not read from the store", ErrConflict, obj.Ref)
	}
	ok, err := s.guard.Delete(ctx, key, obj.revision)
	if err != nil {
		return fmt.Errorf("%w: delete %s: %w", ErrStore, key, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrConflict, obj.Ref)
	}
	return nil
}
