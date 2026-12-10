package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// storeKeyspace prefixes every policy document key in a tenant's store:
// policy/<kind>/<name>.
const storeKeyspace = "policy/"

var (
	// ErrNotFound is returned by Store.Get when no document is stored.
	ErrNotFound = errors.New("policy: document not found")
	// ErrStaleVersion refuses a Put whose version is lower than the stored one.
	ErrStaleVersion = errors.New("policy: version is older than the stored document")
	// ErrNoResolver refuses a store without a tenant store resolver.
	ErrNoResolver = errors.New("policy: no tenant store resolver")
	// ErrNoEngine refuses a store without an engine.
	ErrNoEngine = errors.New("policy: no engine")
)

// Store keeps signed policy documents in the tenant's go-qrdb store. A
// document is verified through the engine before it is written and again on
// every read: bytes in the store are never trusted, so a document that no
// longer verifies is refused, never returned.
type Store struct {
	resolver qrdbsdk.TenantStoreResolver
	engine   *Engine
}

// NewStore returns a Store over the tenant store resolver, verifying with e.
func NewStore(resolver qrdbsdk.TenantStoreResolver, e *Engine) (*Store, error) {
	if resolver == nil {
		return nil, ErrNoResolver
	}
	if e == nil {
		return nil, ErrNoEngine
	}
	return &Store{resolver: resolver, engine: e}, nil
}

// Put verifies sd for tenant and stores it under policy/<kind>/<name>. A
// document that does not verify, or whose version is lower than the stored
// document's, is refused and nothing is written.
func (s *Store) Put(ctx context.Context, tenant string, sd SignedDocument) error {
	l, err := s.engine.Load(ctx, tenant, sd)
	if err != nil {
		return err
	}
	d := l.doc
	if err := checkName(d.Kind, d.Name); err != nil {
		return err
	}
	kv, err := s.resolver.Resolve(ctx, tenant)
	if err != nil {
		return fmt.Errorf("policy: resolve store for %q: %w", tenant, err)
	}
	key := storeKey(d.Kind, d.Name)
	raw, found, err := kvGet(ctx, kv, key)
	if err != nil {
		return fmt.Errorf("policy: read %s/%s: %w", d.Kind, d.Name, err)
	}
	if found {
		// Only a stored document that still verifies holds the version
		// floor; one that does not is replaced by the verified document.
		if cur, lerr := s.decode(ctx, tenant, d.Kind, d.Name, raw); lerr == nil && d.Version < cur.doc.Version {
			return fmt.Errorf("%w: %s/%s version %d, stored %d", ErrStaleVersion, d.Kind, d.Name, d.Version, cur.doc.Version)
		}
	}
	// The verified document is stored, not the caller's value.
	out, err := json.Marshal(SignedDocument{Document: d, KeyID: sd.KeyID, Signature: sd.Signature})
	if err != nil {
		return err
	}
	if err := kv.Put(ctx, key, out); err != nil {
		return fmt.Errorf("policy: write %s/%s: %w", d.Kind, d.Name, err)
	}
	return nil
}

// Get reads, verifies and returns tenant's document kind/name. An absent
// document is ErrNotFound; a stored document that does not verify is refused.
func (s *Store) Get(ctx context.Context, tenant string, kind Kind, name string) (*Loaded, error) {
	if err := s.checkRead(tenant, kind); err != nil {
		return nil, err
	}
	if err := checkName(kind, name); err != nil {
		return nil, err
	}
	kv, err := s.resolver.Resolve(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("policy: resolve store for %q: %w", tenant, err)
	}
	raw, found, err := kvGet(ctx, kv, storeKey(kind, name))
	if err != nil {
		return nil, fmt.Errorf("policy: read %s/%s: %w", kind, name, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: %s/%s", ErrNotFound, kind, name)
	}
	return s.decode(ctx, tenant, kind, name, raw)
}

// Evaluate loads tenant's document kind/name, verifying it as Get does, and
// decides input with the engine's evaluator for its kind. An absent document
// is ErrNotFound; one that does not verify is refused, never evaluated.
func (s *Store) Evaluate(ctx context.Context, tenant string, kind Kind, name string, input any) (Decision, error) {
	loaded, err := s.Get(ctx, tenant, kind, name)
	if err != nil {
		return Decision{}, err
	}
	return s.engine.Evaluate(ctx, loaded, input)
}

// List reads and verifies every document of kind in tenant's store. It fails
// closed: the first document that does not verify fails the whole List.
func (s *Store) List(ctx context.Context, tenant string, kind Kind) ([]*Loaded, error) {
	if err := s.checkRead(tenant, kind); err != nil {
		return nil, err
	}
	kv, err := s.resolver.Resolve(ctx, tenant)
	if err != nil {
		return nil, fmt.Errorf("policy: resolve store for %q: %w", tenant, err)
	}
	prefix := storeKeyspace + string(kind) + "/"
	var out []*Loaded
	err = kv.Scan(ctx, prefix, func(key string, value []byte) error {
		name, ok := strings.CutPrefix(key, prefix)
		if !ok {
			return fmt.Errorf("%w: key %q outside %q", ErrInvalidDoc, key, prefix)
		}
		l, err := s.decode(ctx, tenant, kind, name, value)
		if err != nil {
			return err
		}
		out = append(out, l)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// checkRead refuses a read for no tenant, an IAM kind or a kind the engine
// has no evaluator for, before any store call.
func (s *Store) checkRead(tenant string, kind Kind) error {
	if tenant == "" {
		return ErrTenantRequired
	}
	_, err := s.engine.evaluator(kind)
	return err
}

// decode verifies stored bytes for tenant and checks the verified document
// is the one the key names, so a valid document copied under another key is
// refused.
func (s *Store) decode(ctx context.Context, tenant string, kind Kind, name string, raw []byte) (*Loaded, error) {
	var sd SignedDocument
	if err := json.Unmarshal(raw, &sd); err != nil {
		return nil, fmt.Errorf("%w: stored %s/%s: %w", ErrInvalidDoc, kind, name, err)
	}
	l, err := s.engine.Load(ctx, tenant, sd)
	if err != nil {
		return nil, err
	}
	if l.doc.Kind != kind || l.doc.Name != name {
		return nil, fmt.Errorf("%w: stored %s/%s holds %s/%s", ErrInvalidDoc, kind, name, l.doc.Kind, l.doc.Name)
	}
	return l, nil
}

// checkName refuses a name that would leave the document's key: a slash
// would put it under another key's prefix.
func checkName(kind Kind, name string) error {
	if name == "" || strings.Contains(name, "/") {
		return fmt.Errorf("%w: %s name %q", ErrInvalidDoc, kind, name)
	}
	return nil
}

// kvGet reads key, reporting whether it is present. A store answers an
// absent key either with a NotFound error or with nil bytes; both are absent.
func kvGet(ctx context.Context, kv qrdbsdk.KVStore, key string) ([]byte, bool, error) {
	raw, err := kv.Get(ctx, key)
	if err != nil {
		if qerrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return raw, raw != nil, nil
}

func storeKey(kind Kind, name string) string {
	return storeKeyspace + string(kind) + "/" + name
}
