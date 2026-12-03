// Package objectscope carries request markers between the module's own
// integrations and the object storage service. The markers live under an
// unexported context key, so only code inside this module can set them:
// a caller of the public object API cannot claim them.
package objectscope

import "context"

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
