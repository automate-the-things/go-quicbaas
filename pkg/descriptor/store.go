package descriptor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

// OwnerRef names the object a controller-class object was created for.
type OwnerRef struct {
	Kind     string `json:"kind"`
	FullName string `json:"fullName"`
}

// Writer is the writer-class record every stored object carries (§1.4).
// Owner is set only for class controller.
type Writer struct {
	Class WriterClass `json:"class"`
	Owner *OwnerRef   `json:"owner,omitempty"`
}

// Object is one stored object of a tenant's desired state.
type Object struct {
	Ref    Ref    `json:"ref"`
	Writer Writer `json:"writer"`
	// Document is the validated document in its canonical JSON form.
	Document json.RawMessage `json:"document"`
	// Envelope is the signed envelope the document was applied from; it is
	// nil for an object no descriptor wrote.
	Envelope *provenance.Envelope `json:"envelope,omitempty"`

	// revision is the stored value this object was read as; a write of the
	// object is a compare-and-swap against it. Nil for a new object.
	revision []byte
}

// Store holds tenants' desired state. Every call is scoped to one tenant;
// an implementation never returns or changes another tenant's object.
type Store interface {
	Get(ctx context.Context, tenant string, ref Ref) (*Object, error)
	List(ctx context.Context, tenant string) ([]*Object, error)
	Put(ctx context.Context, tenant string, obj *Object) error
	// Delete removes obj, as read by Get or List.
	Delete(ctx context.Context, tenant string, obj *Object) error
}

// MemoryStore is an in-memory Store. Its zero value is ready.
type MemoryStore struct {
	mu      sync.RWMutex
	tenants map[string]map[string]*Object
}

func cloneObject(o *Object) (*Object, error) {
	b, err := json.Marshal(o)
	if err != nil {
		return nil, fmt.Errorf("%w: copy %s: %v", ErrStore, o.Ref, err)
	}
	var out Object
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%w: copy %s: %v", ErrStore, o.Ref, err)
	}
	return &out, nil
}

// Get implements Store.
func (m *MemoryStore) Get(_ context.Context, tenant string, ref Ref) (*Object, error) {
	if tenant == "" {
		return nil, ErrTenant
	}
	m.mu.RLock()
	o, ok := m.tenants[tenant][ref.Key()]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	return cloneObject(o)
}

// List implements Store, sorted by key.
func (m *MemoryStore) List(_ context.Context, tenant string) ([]*Object, error) {
	if tenant == "" {
		return nil, ErrTenant
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]string, 0, len(m.tenants[tenant]))
	for k := range m.tenants[tenant] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*Object, 0, len(keys))
	for _, k := range keys {
		o, err := cloneObject(m.tenants[tenant][k])
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// Put implements Store.
func (m *MemoryStore) Put(_ context.Context, tenant string, obj *Object) error {
	if tenant == "" {
		return ErrTenant
	}
	o, err := cloneObject(obj)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tenants == nil {
		m.tenants = map[string]map[string]*Object{}
	}
	if m.tenants[tenant] == nil {
		m.tenants[tenant] = map[string]*Object{}
	}
	m.tenants[tenant][o.Ref.Key()] = o
	return nil
}

// Delete implements Store.
func (m *MemoryStore) Delete(_ context.Context, tenant string, obj *Object) error {
	ref := obj.Ref
	if tenant == "" {
		return ErrTenant
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tenants[tenant][ref.Key()]; !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	delete(m.tenants[tenant], ref.Key())
	return nil
}
