// Package objectscope carries request markers between the module's own
// integrations and the object storage service. The markers live under an
// unexported context key, so only code inside this module can set them:
// a caller of the public object API cannot claim them.
package objectscope

import (
	"context"
	"strings"
)

// RegistryScope is the owner recorded on objects the OCI registry stores.
// The object service shows such objects only to requests that carry the
// registry marker set by WithRegistryScope.
const RegistryScope = "_oci-registry"

type scopeKey struct{}

// WithRegistryScope marks ctx as a request of the OCI registry's own
// storage client.
func WithRegistryScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, true)
}

// IsRegistryScope reports whether ctx carries the registry marker.
func IsRegistryScope(ctx context.Context) bool {
	v, _ := ctx.Value(scopeKey{}).(bool)
	return v
}

type strictKey struct{}

// WithStrictCatalogReads marks ctx so that a listing fails when a listed
// entry's catalog record cannot be read, instead of skipping it; an entry
// deleted since the listing is skipped either way. Only the registry's
// own storage client sets it: it is no caller-selectable API policy.
func WithStrictCatalogReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, strictKey{}, true)
}

// IsStrictCatalogReads reports whether ctx was marked by
// WithStrictCatalogReads.
func IsStrictCatalogReads(ctx context.Context) bool {
	v, _ := ctx.Value(strictKey{}).(bool)
	return v
}

// RegistryKeyspace prefixes every object key the OCI registry stores: the
// catalog namespace named after the registry's owner. The catalog has
// always refused a namespace that starts with an underscore, and admits
// only this one, so no tenant object can predate it; tenant objects stored
// under the registry's earlier key names ("registry_blob:...",
// "registry_tag:...") stay ordinary keys, readable and deletable by their
// owners.
const RegistryKeyspace = RegistryScope + ":"

// IsRegistryKey reports whether key lies in the registry's keyspace, which
// only the registry scope may address.
func IsRegistryKey(key string) bool {
	return strings.HasPrefix(key, RegistryKeyspace)
}

// StateNamespace is the catalog namespace of OpenTofu states, which the
// state backend (pkg/statebackend) stores. Like RegistryScope it starts with
// an underscore, which no ordinary namespace may, so no tenant object can
// predate it or collide with a state.
const StateNamespace = "_tfstate"

// StateKeyspace prefixes every object key of a state.
const StateKeyspace = StateNamespace + ":"

// tenantNamespacePrefix starts a tenant-qualified namespace,
// tenant/{tenant}/{namespace}; it is the catalog's TenantNamespacePrefix,
// which this package cannot import.
const tenantNamespacePrefix = "tenant/"

// IsStateKey reports whether key lies in the state keyspace, which only a
// request marked by WithStateScope may write. Both forms the catalog
// accepts count: _tfstate:{name}, and the tenant-qualified
// tenant/{tenant}/_tfstate:{name} that a system-scope caller passes through
// unscoped.
func IsStateKey(key string) bool {
	ns, _, ok := strings.Cut(key, ":")
	if !ok {
		return false
	}
	if rest, scoped := strings.CutPrefix(ns, tenantNamespacePrefix); scoped {
		_, inner, found := strings.Cut(rest, "/")
		if !found {
			return false
		}
		ns = inner
	}
	return ns == StateNamespace
}

type stateKey struct{}

// WithStateScope marks ctx as a request of the state backend, the one
// writer of the state keyspace. The tenant's object API still reads a state
// back; it cannot overwrite, delete or otherwise change one.
func WithStateScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, stateKey{}, true)
}

// IsStateScope reports whether ctx carries the state backend's marker.
func IsStateScope(ctx context.Context) bool {
	v, _ := ctx.Value(stateKey{}).(bool)
	return v
}

type commitCheckKey struct{}

// WithCommitCheck attaches check to ctx: the object service runs it at
// commit time, after a PutObject's blob is written and just before its
// catalog entry is stored, and just before a DeleteObject removes its
// catalog entry. A check that fails aborts the commit: the put's blob is
// discarded, nothing in the catalog changes, and the call returns the
// check's error. The state backend fences its writes with it, so a write
// whose write guard was lost while its blob was written does not commit.
func WithCommitCheck(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, commitCheckKey{}, check)
}

// CommitCheck runs the commit check attached to ctx, if any.
func CommitCheck(ctx context.Context) error {
	check, _ := ctx.Value(commitCheckKey{}).(func(context.Context) error)
	if check == nil {
		return nil
	}
	return check(ctx)
}
