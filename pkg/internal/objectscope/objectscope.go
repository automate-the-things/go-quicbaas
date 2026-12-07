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

// registryKeyPrefixes are the object-key prefixes of the registry's entity
// types (pkg/ociregistry pins them to its constants).
var registryKeyPrefixes = []string{
	"registry_blob:",
	"registry_blob_repo:",
	"registry_blob_size:",
	"registry_manifest:",
	"registry_tag:",
	"registry_session:",
}

// IsRegistryKey reports whether key is one of the registry's object keys,
// which only the registry scope may address.
func IsRegistryKey(key string) bool {
	for _, p := range registryKeyPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}
