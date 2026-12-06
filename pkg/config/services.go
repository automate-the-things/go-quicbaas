package config

// ServicesConfig turns on the node's service plane (#1687). The zero value
// leaves it off: every Services RPC then answers that the service plane is
// not configured.
type ServicesConfig struct {
	// Enabled builds the service-plane runtime when the node starts.
	Enabled bool `mapstructure:"enabled"`
	// ManifestKeys maps a manifest signing key ID to the file holding its
	// PEM-encoded PKIX public key. A service manifest is accepted only when
	// it is signed by one of these keys. Enabled with no key verifies
	// nothing, so the node refuses to start.
	ManifestKeys map[string]string `mapstructure:"manifest_keys"`
	// Domain is the zone registered names and certificates live under
	// (<name>.<tenant>.<Domain>). Empty means the operator SPIFFE trust
	// domain.
	Domain string `mapstructure:"domain"`
}
