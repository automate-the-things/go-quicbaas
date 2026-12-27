package descriptor

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// WriterClass is the class of writer that manages a stored object (§1.4).
type WriterClass = writerclass.Class

// The writer classes.
const (
	ClassSeed       = writerclass.ClassSeed
	ClassAPI        = writerclass.ClassAPI
	ClassDescriptor = writerclass.ClassDescriptor
	ClassController = writerclass.ClassController
)

// Kind serves one kind of descriptor. A built-in kind and a registered kind
// implement the same interface and take the same path through the engine.
type Kind interface {
	// APIVersion is the kind's `<group>/<version>`.
	APIVersion() string
	// Name is the kind's name, as the document's `kind` field.
	Name() string
	// Class is the writer class of the kind's objects: descriptor or api.
	Class() WriterClass
	// Validate validates the document's spec, refusing an unknown field.
	// It returns an orchestration.InputValidationError.
	Validate(spec json.RawMessage) error
}

// Registry is the kind registry of §2. Its zero value is empty and ready.
type Registry struct {
	mu    sync.RWMutex
	kinds map[string]Kind // apiVersion + "/" + kind
}

// NewRegistry returns a registry holding kinds.
func NewRegistry(kinds ...Kind) (*Registry, error) {
	r := &Registry{}
	for _, k := range kinds {
		if err := r.Register(k); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func kindKey(apiVersion, kind string) string { return apiVersion + "/" + kind }

// Register adds k. A kind already registered under the same apiVersion, a
// malformed apiVersion or name, and a writer class other than descriptor or
// api are refused.
func (r *Registry) Register(k Kind) error {
	if k == nil {
		return fmt.Errorf("%w: a kind is required", ErrRegistry)
	}
	av, name := k.APIVersion(), k.Name()
	if g, v, ok := strings.Cut(av, "/"); !ok || g == "" || v == "" || strings.Contains(v, "/") {
		return fmt.Errorf("%w: apiVersion %q is not <group>/<version>", ErrRegistry, av)
	}
	if name == "" || strings.ContainsAny(name, "/ ") {
		return fmt.Errorf("%w: kind name %q is malformed", ErrRegistry, name)
	}
	if c := k.Class(); c != ClassDescriptor && c != ClassAPI {
		return fmt.Errorf("%w: kind %q declares writer class %q; a kind's class is descriptor or api", ErrRegistry, name, c)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kinds == nil {
		r.kinds = map[string]Kind{}
	}
	key := kindKey(av, name)
	if _, dup := r.kinds[key]; dup {
		return fmt.Errorf("%w: kind %q of %q is already registered", ErrRegistry, name, av)
	}
	r.kinds[key] = k
	return nil
}

// Unregister removes the kind, as when the plugin that registered it is
// disabled. It reports whether the kind was registered.
func (r *Registry) Unregister(apiVersion, kind string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := kindKey(apiVersion, kind)
	_, ok := r.kinds[key]
	delete(r.kinds, key)
	return ok
}

// Lookup returns the kind of a document. A kind registered under no
// apiVersion is an UnregisteredKindError; a kind registered only under
// other versions is refused with ErrAPIVersion.
func (r *Registry) Lookup(apiVersion, kind string) (Kind, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if k, ok := r.kinds[kindKey(apiVersion, kind)]; ok {
		return k, nil
	}
	for _, k := range r.kinds {
		if k.Name() == kind {
			return nil, fmt.Errorf("%w: %w", ErrAPIVersion, invalid("apiVersion", "kind %q is not served at %q (served: %s)", kind, apiVersion, strings.Join(r.versionsLocked(kind), ", ")))
		}
	}
	return nil, &UnregisteredKindError{APIVersion: apiVersion, Kind: kind}
}

func (r *Registry) versionsLocked(kind string) []string {
	var out []string
	for _, k := range r.kinds {
		if k.Name() == kind {
			out = append(out, k.APIVersion())
		}
	}
	sort.Strings(out)
	return out
}

// Served lists the served `<apiVersion>/<kind>` pairs, sorted.
func (r *Registry) Served() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.kinds))
	for key := range r.kinds {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// Parse decodes raw, resolves its kind through the registry and validates
// it. Validation fails the whole document on the first violation.
func (r *Registry) Parse(raw []byte) (*Document, Kind, error) {
	doc, err := decodeEnvelope(raw)
	if err != nil {
		return nil, nil, err
	}
	k, err := r.Lookup(doc.APIVersion, doc.Kind)
	if err != nil {
		return nil, nil, err
	}
	if err := k.Validate(doc.Spec); err != nil {
		return nil, nil, err
	}
	return doc, k, nil
}

// TypedKind is a Kind whose spec is the Go type T, decoded strictly, then
// checked by Check when it is set.
type TypedKind[T any] struct {
	Version     string // `<group>/<version>`
	KindName    string
	WriterClass WriterClass
	Check       func(spec *T) error
}

// APIVersion implements Kind.
func (k *TypedKind[T]) APIVersion() string { return k.Version }

// Name implements Kind.
func (k *TypedKind[T]) Name() string { return k.KindName }

// Class implements Kind.
func (k *TypedKind[T]) Class() WriterClass { return k.WriterClass }

// Validate implements Kind.
func (k *TypedKind[T]) Validate(spec json.RawMessage) error {
	var v T
	tree, err := parseJSON("spec", spec)
	if err != nil {
		return err
	}
	if err := decodeTree("spec", tree, &v); err != nil {
		return err
	}
	if k.Check != nil {
		return k.Check(&v)
	}
	return nil
}
