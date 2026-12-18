package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strings"
	"unicode"

	qkvstore "github.com/jeremyhahn/go-qrdb/pkg/kvstore"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// storeKeyspace prefixes every policy document key in a tenant's store:
// policy/<kind>/<name>.
const storeKeyspace = "policy/"

var (
	// ErrNotFound is returned by Store.Get when no document is stored.
	ErrNotFound = errors.New("policy: document not found")
	// ErrStaleVersion refuses a Put whose version is lower than the stored
	// one, or that skips past the stored revision plus one.
	ErrStaleVersion = errors.New("policy: version is not the next revision of the stored document")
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
// document that does not verify is refused and nothing is written. The
// version must rise with every change: a lower version, or the stored version
// with different contents, is ErrStaleVersion, while the stored version with
// identical contents is an idempotent retry that writes nothing. The write is
// guarded atomically against the record read (a create only while the key is
// absent, a replacement only while it still holds the bytes read), so two
// concurrent writers cannot commit out of version order: the loser is
// ErrStaleVersion. A store without atomic writes is refused.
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
	atomicKV, ok := kv.(qkvstore.AtomicKVStore)
	if !ok {
		return fmt.Errorf("policy: store for %q: %w", tenant, qkvstore.ErrAtomicWriteUnsupported)
	}
	key := storeKey(d.Kind, d.Name)
	raw, found, err := kvGet(ctx, kv, key)
	if err != nil {
		return fmt.Errorf("policy: read %s/%s: %w", d.Kind, d.Name, err)
	}
	// The verified document is stored, not the caller's value.
	out, err := json.Marshal(SignedDocument{Document: d, KeyID: sd.KeyID, Signature: sd.Signature})
	if err != nil {
		return err
	}
	if !found {
		stored, err := atomicKV.PutIfAbsent(ctx, key, out)
		if err != nil {
			return fmt.Errorf("policy: write %s/%s: %w", d.Kind, d.Name, err)
		}
		if !stored {
			return fmt.Errorf("%w: %s/%s was created by a concurrent write", ErrStaleVersion, d.Kind, d.Name)
		}
		return nil
	}
	// The stored document holds the version floor. One that does not decode
	// or verify is left intact and the write refused: replacing it would
	// drop its version protection (a peer with another key, or a transient
	// verifier failure, could otherwise overwrite a newer policy).
	cur, lerr := s.decode(ctx, tenant, d.Kind, d.Name, raw)
	if lerr != nil {
		if errors.Is(lerr, ErrInvalidSpec) {
			return s.repair(ctx, tenant, atomicKV, key, raw, d, out)
		}
		return fmt.Errorf("policy: stored %s/%s does not verify, so it is kept: %w", d.Kind, d.Name, lerr)
	}
	// A change carries the revision its editor read plus one, so an editor
	// that read an older revision cannot replace a change it never saw by
	// naming a higher number. The same revision with the same contents is a
	// retry, or a re-signing (key rotation): its envelope replaces the stored
	// one under the same compare-and-swap guard.
	switch {
	case d.Version < cur.doc.Version:
		return fmt.Errorf("%w: %s/%s version %d, stored %d", ErrStaleVersion, d.Kind, d.Name, d.Version, cur.doc.Version)
	case d.Version == cur.doc.Version:
		same, err := sameContents(d, cur.doc)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("%w: %s/%s version %d already holds different contents", ErrStaleVersion, d.Kind, d.Name, d.Version)
		}
		if bytes.Equal(out, raw) {
			return nil
		}
	case cur.doc.Version == math.MaxUint64 || d.Version > cur.doc.Version+1:
		return fmt.Errorf("%w: %s/%s version %d does not follow stored %d: a change carries the revision it read plus one",
			ErrStaleVersion, d.Kind, d.Name, d.Version, cur.doc.Version)
	}
	swapped, err := atomicKV.CompareAndSwap(ctx, key, raw, out)
	if err != nil {
		return fmt.Errorf("policy: write %s/%s: %w", d.Kind, d.Name, err)
	}
	if !swapped {
		return fmt.Errorf("%w: %s/%s changed under a concurrent write", ErrStaleVersion, d.Kind, d.Name)
	}
	return nil
}


// repair replaces a stored document whose envelope verifies but whose spec
// no longer loads (a signed null spec accepted before the JSON-object rule).
// Its spec is never read, evaluated or returned; only its envelope is
// trusted, and only after its signature, tenant, storage key and revision are
// verified: the replacement d (already loaded) must be the next revision, and
// the write is guarded by compare-and-swap against the bytes read.
func (s *Store) repair(ctx context.Context, tenant string, atomicKV qkvstore.AtomicKVStore, key string, raw []byte, d Document, out []byte) error {
	var old SignedDocument
	if err := json.Unmarshal(raw, &old); err != nil {
		return fmt.Errorf("policy: stored %s/%s does not decode, so it is kept: %w", d.Kind, d.Name, err)
	}
	prev, err := s.engine.verifyEnvelope(ctx, tenant, old)
	if err != nil {
		return fmt.Errorf("policy: stored %s/%s does not verify, so it is kept: %w", d.Kind, d.Name, err)
	}
	if prev.Kind != d.Kind || prev.Name != d.Name {
		return fmt.Errorf("%w: stored %s/%s holds %s/%s, so it is kept", ErrInvalidDoc, d.Kind, d.Name, prev.Kind, prev.Name)
	}
	if prev.Version == math.MaxUint64 || d.Version != prev.Version+1 {
		return fmt.Errorf("%w: %s/%s version %d does not follow stored %d: a repair carries the next revision",
			ErrStaleVersion, d.Kind, d.Name, d.Version, prev.Version)
	}
	swapped, err := atomicKV.CompareAndSwap(ctx, key, raw, out)
	if err != nil {
		return fmt.Errorf("policy: write %s/%s: %w", d.Kind, d.Name, err)
	}
	if !swapped {
		return fmt.Errorf("%w: %s/%s changed under a concurrent write", ErrStaleVersion, d.Kind, d.Name)
	}
	return nil
}

// sameContents reports whether two verified documents carry the same
// contents, comparing their canonical JSON (the signature is excluded: a
// re-signed identical document is the same decision).
func sameContents(a, b Document) (bool, error) {
	if a.Kind != b.Kind || a.Name != b.Name || a.Tenant != b.Tenant || a.Version != b.Version {
		return false, nil
	}
	ca, err := canonicalSpec(a.Spec)
	if err != nil {
		return false, err
	}
	cb, err := canonicalSpec(b.Spec)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(ca, cb), nil
}

// canonicalSpec decodes a spec for comparison: object member order and
// whitespace do not count, and every number stays the literal it was written
// as (json.Number), so no two distinct integers compare equal by rounding. A
// spec read back through a transport that re-encodes objects (MCP's maps sort
// their keys) is the same contents as the bytes that were signed.
// canonicalSpec decodes a spec for comparison: object member order and
// whitespace do not count, and every number stays the literal it was written
// as (json.Number), so no two distinct integers compare equal by rounding. A
// spec read back through a transport that re-encodes objects (MCP's maps sort
// their keys) is the same contents as the bytes that were signed.
//
// A spec whose object repeats a member name, exactly or under case folding,
// is refused: an evaluator decodes into a Go struct, which matches names
// case-insensitively and keeps the last match, so reordering such members
// changes the decision while the decoded maps can still compare equal.
func canonicalSpec(spec json.RawMessage) (any, error) {
	if err := checkUnambiguousNames(spec); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSpec, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data after the spec", ErrInvalidSpec)
	}
	return v, nil
}

// checkUnambiguousNames refuses a JSON value holding an object, at any depth,
// whose member names repeat exactly or under case folding (ErrInvalidSpec).
func checkUnambiguousNames(spec json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	if err := walkNames(dec); err != nil {
		if errors.Is(err, ErrInvalidSpec) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrInvalidSpec, err)
	}
	return nil
}

// walkNames consumes one JSON value from dec, checking every object in it.
func walkNames(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]string{}
		for dec.More() {
			nt, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := nt.(string)
			folded := foldName(name)
			if prev, dup := seen[folded]; dup {
				return fmt.Errorf("%w: member names %q and %q are ambiguous", ErrInvalidSpec, prev, name)
			}
			seen[folded] = name
			if err := walkNames(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := walkNames(dec); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token() // the closing delimiter
	return err
}


// foldName maps name to a key equal for every name strings.EqualFold (and so
// encoding/json's field matching) treats as the same: each rune becomes the
// smallest rune of its simple case-folding orbit.
func foldName(name string) string {
	var b strings.Builder
	for _, r := range name {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < least {
				least = f
			}
		}
		b.WriteRune(least)
	}
	return b.String()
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

// Present reports whether tenant's store holds a document kind/name, without
// verifying it. It serves a node that cannot verify documents (no key
// manager): absence there is still decided by the store, and a present
// document the node cannot verify must refuse, never read as absent.
func Present(ctx context.Context, resolver qrdbsdk.TenantStoreResolver, tenant string, kind Kind, name string) (bool, error) {
	if resolver == nil {
		return false, ErrNoResolver
	}
	if tenant == "" {
		return false, ErrTenantRequired
	}
	if err := checkName(kind, name); err != nil {
		return false, err
	}
	kv, err := resolver.Resolve(ctx, tenant)
	if err != nil {
		return false, fmt.Errorf("policy: resolve store for %q: %w", tenant, err)
	}
	_, found, err := kvGet(ctx, kv, storeKey(kind, name))
	if err != nil {
		return false, fmt.Errorf("policy: read %s/%s: %w", kind, name, err)
	}
	return found, nil
}
