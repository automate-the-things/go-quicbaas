// Package idp is the host side of the identity provider contract (SPEC row
// identity-provider, docs/identity-provider/README.md, plan docs/plans/3808.md).
//
// The contract itself is the protobuf service IdentityProvider in
// api/proto/idp/idp.proto. A provider implements its generated
// IdentityProviderServer and is reached only through it; this package holds
// the registry of providers by kind. The host keeps the routes, the tenant
// binding, the secrets and the audit record; a provider returns claims only
// and never writes a role.
package idp

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// Registry holds the identity providers of one host by kind ("okta", for
// example). It is safe for concurrent use.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]idpv1.IdentityProviderServer
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{providers: map[string]idpv1.IdentityProviderServer{}}
}

// Register adds provider under kind. It refuses an invalid kind with
// *InvalidKindError, a nil provider with *NilProviderError and a kind that is
// already registered with *DuplicateKindError; a refused call changes
// nothing.
func (r *Registry) Register(kind string, provider idpv1.IdentityProviderServer) error {
	if err := validateKind(kind); err != nil {
		return err
	}
	if isNil(provider) {
		return &NilProviderError{Kind: kind}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.providers[kind]; ok {
		return &DuplicateKindError{Kind: kind}
	}
	r.providers[kind] = provider
	return nil
}

// Lookup returns the provider registered under kind, or *UnknownKindError
// when none is.
func (r *Registry) Lookup(kind string) (idpv1.IdentityProviderServer, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[kind]
	if !ok {
		return nil, &UnknownKindError{Kind: kind}
	}
	return p, nil
}

// Kinds returns the registered kinds, sorted.
func (r *Registry) Kinds() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.providers))
	for k := range r.providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validateKind accepts a kind of lower-case ASCII letters, digits and
// hyphens that starts with a letter, at most 63 bytes long.
func validateKind(kind string) error {
	switch {
	case kind == "":
		return &InvalidKindError{Kind: kind, Reason: "empty"}
	case len(kind) > 63:
		return &InvalidKindError{Kind: kind, Reason: "longer than 63 bytes"}
	case kind[0] < 'a' || kind[0] > 'z':
		return &InvalidKindError{Kind: kind, Reason: "does not start with a lower-case letter"}
	}
	if i := strings.IndexFunc(kind, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	}); i >= 0 {
		return &InvalidKindError{Kind: kind, Reason: fmt.Sprintf("byte %d is not a lower-case letter, digit or hyphen", i)}
	}
	return nil
}

// isNil reports whether p is nil or an interface holding a nil pointer.
func isNil(p idpv1.IdentityProviderServer) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Interface, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// DuplicateKindError refuses a second provider under a kind already
// registered.
type DuplicateKindError struct {
	Kind string
}

func (e *DuplicateKindError) Error() string {
	return fmt.Sprintf("idp: provider kind %q is already registered", e.Kind)
}

// UnknownKindError reports a lookup of a kind no provider is registered
// under.
type UnknownKindError struct {
	Kind string
}

func (e *UnknownKindError) Error() string {
	return fmt.Sprintf("idp: no provider is registered under kind %q", e.Kind)
}

// InvalidKindError refuses a kind that is not a valid provider kind.
type InvalidKindError struct {
	Kind   string
	Reason string
}

func (e *InvalidKindError) Error() string {
	return fmt.Sprintf("idp: invalid provider kind %q: %s", e.Kind, e.Reason)
}

// NilProviderError refuses registering a nil provider.
type NilProviderError struct {
	Kind string
}

func (e *NilProviderError) Error() string {
	return fmt.Sprintf("idp: provider for kind %q is nil", e.Kind)
}
