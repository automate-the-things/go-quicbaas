package reverseproxy

import (
	"net/url"
	"strings"
	"time"
)

// Auth modes accepted by AuthRequirements.Mode. The engine is fail-closed:
// every route must declare exactly one of these modes.
const (
	// AuthModePublic disables authentication for a route.
	AuthModePublic = "public"
	// AuthModeMTLS requires mutual-TLS client authentication.
	AuthModeMTLS = "mtls"
	// AuthModeToken requires bearer-token authentication.
	AuthModeToken = "token"
	// AuthModeMTLSOrToken accepts either mutual-TLS or bearer-token authentication.
	AuthModeMTLSOrToken = AuthModeMTLS + "-or-" + AuthModeToken
)

// Listener protocols accepted by ListenerConfig.Protocols.
const (
	// ProtocolH1 enables HTTP/1.1 on a listener.
	ProtocolH1 = "h1"
	// ProtocolH2 enables HTTP/2 on a listener (negotiated over TLS).
	ProtocolH2 = "h2"
)

// WildcardHost matches any request host in a route's Hosts list.
const WildcardHost = "*"

// Backend URL schemes accepted by BackendConfig.URL.
var validBackendSchemes = map[string]struct{}{
	"http":  {},
	"https": {},
}

var validAuthModes = map[string]struct{}{
	AuthModePublic:      {},
	AuthModeMTLS:        {},
	AuthModeToken:       {},
	AuthModeMTLSOrToken: {},
}

var validProtocols = map[string]struct{}{
	ProtocolH1: {},
	ProtocolH2: {},
}

// Config is the complete reverse-proxy engine configuration.
type Config struct {
	Listeners []ListenerConfig    `yaml:"listeners" json:"listeners" mapstructure:"listeners"`
	Routes    []RouteConfig       `yaml:"routes,omitempty" json:"routes,omitempty" mapstructure:"routes"`
	Pools     []BackendPoolConfig `yaml:"pools,omitempty" json:"pools,omitempty" mapstructure:"pools"`
	Defaults  AuthDefaults        `yaml:"defaults,omitempty" json:"defaults,omitempty" mapstructure:"defaults"`
}

// ControlPlaneConfig is the part of a configuration that a control plane owns
// and hands to every proxy: the routes, the pools and the auth defaults. It
// has no listeners, since a listener is an address of one machine and belongs
// to that proxy's own configuration.
type ControlPlaneConfig struct {
	Routes   []RouteConfig       `yaml:"routes,omitempty" json:"routes,omitempty" mapstructure:"routes"`
	Pools    []BackendPoolConfig `yaml:"pools,omitempty" json:"pools,omitempty" mapstructure:"pools"`
	Defaults AuthDefaults        `yaml:"defaults,omitempty" json:"defaults,omitempty" mapstructure:"defaults"`
}

// validationListener stands in for the listener a
// ControlPlaneConfig does not carry, so Config.Validate can check routes and
// pools on their own.
var validationListener = ListenerConfig{ID: "control-plane-validation", Address: "127.0.0.1:0"}

// Validate checks the control-plane section with the same rules the engine
// applies to a full configuration; it normalizes route Hosts in place.
func (c *ControlPlaneConfig) Validate() error {
	full := Config{
		Listeners: []ListenerConfig{validationListener},
		Routes:    c.Routes,
		Pools:     c.Pools,
		Defaults:  c.Defaults,
	}
	return full.Validate()
}

// ListenerConfig describes a single TCP listen address.
type ListenerConfig struct {
	ID        string   `yaml:"id" json:"id" mapstructure:"id"`
	Address   string   `yaml:"address" json:"address" mapstructure:"address"`
	Protocols []string `yaml:"protocols,omitempty" json:"protocols,omitempty" mapstructure:"protocols"` // "h1", "h2" (empty enables both); "h3" arrives in a later phase
	// Tenant, when set, names the one tenant whose traffic this listener
	// carries: every connection it accepts is metered (bytes by direction,
	// connections) for that tenant through Deps.Meter. Empty leaves the listener unmetered.
	Tenant string `yaml:"tenant,omitempty" json:"tenant,omitempty" mapstructure:"tenant"`
}

// RouteConfig maps inbound host/path pairs to a backend pool with per-route
// authentication requirements.
type RouteConfig struct {
	ID             string           `yaml:"id" json:"id" mapstructure:"id"`
	Hosts          []string         `yaml:"hosts,omitempty" json:"hosts,omitempty" mapstructure:"hosts"` // exact hosts or "*"; empty means wildcard
	PathPrefix     string           `yaml:"path-prefix" json:"path_prefix" mapstructure:"path-prefix"`
	PoolID         string           `yaml:"pool" json:"pool" mapstructure:"pool"`
	Auth           AuthRequirements `yaml:"auth" json:"auth" mapstructure:"auth"`
	StripPrefix    bool             `yaml:"strip-prefix,omitempty" json:"strip_prefix,omitempty" mapstructure:"strip-prefix"`
	PreserveHost   bool             `yaml:"preserve-host,omitempty" json:"preserve_host,omitempty" mapstructure:"preserve-host"`
	PassthroughTCP bool             `yaml:"passthrough-tcp,omitempty" json:"passthrough_tcp,omitempty" mapstructure:"passthrough-tcp"` // must be false; validated with ErrTCPPassthroughUnsupported
	// Tenant, when set, names the tenant the route belongs to. Its pool names
	// the same one, and its hosts are exact and serve no other tenant. Its
	// connections are counted through Deps.Meter.
	Tenant string `yaml:"tenant,omitempty" json:"tenant,omitempty" mapstructure:"tenant"`
	// ClientRanges lists the address ranges the route is open to, such as
	// "192.0.2.0/24". A route with a tenant that lists none admits nobody. A
	// route without a tenant that lists none is open to every address.
	ClientRanges []string `yaml:"client-ranges,omitempty" json:"client_ranges,omitempty" mapstructure:"client-ranges"`
}

// AuthRequirements declares what the auth chain must enforce for a
// route. The engine only interprets Mode; the remaining fields are carried to
// the injected AuthChain. A route's permission is RequiredScopes; it carries
// no role requirement, and a config still naming required-roles fails the
// strict load of its proxy section.
type AuthRequirements struct {
	Mode               string        `yaml:"mode" json:"mode" mapstructure:"mode"` // "mtls" | "token" | "mtls-or-token" | "public"
	RequireIDevID      bool          `yaml:"require-idevid,omitempty" json:"require_idevid,omitempty" mapstructure:"require-idevid"`
	AllowedZones       []string      `yaml:"allowed-zones,omitempty" json:"allowed_zones,omitempty" mapstructure:"allowed-zones"`
	BackendZone        string        `yaml:"backend-zone,omitempty" json:"backend_zone,omitempty" mapstructure:"backend-zone"`
	RequireAttestation bool          `yaml:"require-attestation,omitempty" json:"require_attestation,omitempty" mapstructure:"require-attestation"`
	AttestationMaxAge  time.Duration `yaml:"attestation-max-age,omitempty" json:"attestation_max_age,omitempty" mapstructure:"attestation-max-age"`
	RequiredScopes     []string      `yaml:"required-scopes,omitempty" json:"required_scopes,omitempty" mapstructure:"required-scopes"`
	OPAPolicy          string        `yaml:"opa-policy,omitempty" json:"opa_policy,omitempty" mapstructure:"opa-policy"`

	// TokenZone is the operator-assigned platform network zone for
	// token-authenticated principals on this route. Token clients carry no
	// certificate and therefore no OIDTPNetworkZone extension, so a route
	// that enforces AllowedZones or a BackendZone matrix path cannot derive
	// their zone; the operator assigns one explicitly here and the chain
	// enforces it through the same AllowedZones and zone-matrix checks a
	// certificate zone passes. Without it, zone-enforcing routes deny token
	// principals with "zone_requires_mtls". Unknown zones fail closed: the
	// compiled zone matrix denies any (from, to) pair it does not contain.
	TokenZone string `yaml:"token-zone,omitempty" json:"token_zone,omitempty" mapstructure:"token-zone"`
}

// AuthDefaults supplies fallback values merged into route AuthRequirements at
// compile time when the route leaves the corresponding field unset.
type AuthDefaults struct {
	// AttestationMaxAge applies when a route sets RequireAttestation but no
	// AttestationMaxAge of its own.
	AttestationMaxAge time.Duration `yaml:"attestation-max-age,omitempty" json:"attestation_max_age,omitempty" mapstructure:"attestation-max-age"`
	// BackendZone applies when a route leaves BackendZone empty.
	BackendZone string `yaml:"backend-zone,omitempty" json:"backend_zone,omitempty" mapstructure:"backend-zone"`
}

// BackendPoolConfig describes a set of backends sharing one pooled transport.
type BackendPoolConfig struct {
	ID                  string           `yaml:"id" json:"id" mapstructure:"id"`
	Backends            []BackendConfig  `yaml:"backends" json:"backends" mapstructure:"backends"`
	Balancer            string           `yaml:"balancer,omitempty" json:"balancer,omitempty" mapstructure:"balancer"` // "round-robin"; empty defaults to round-robin
	TLS                 BackendTLSConfig `yaml:"tls,omitempty" json:"tls,omitempty" mapstructure:"tls"`
	MaxIdleConnsPerHost int              `yaml:"max-idle-conns-per-host,omitempty" json:"max_idle_conns_per_host,omitempty" mapstructure:"max-idle-conns-per-host"`
	IdleConnTimeout     time.Duration    `yaml:"idle-conn-timeout,omitempty" json:"idle_conn_timeout,omitempty" mapstructure:"idle-conn-timeout"`
	// Tenant, when set, names the tenant whose network holds the backends. It
	// is given to Deps.Dial for each connection to them.
	Tenant string `yaml:"tenant,omitempty" json:"tenant,omitempty" mapstructure:"tenant"`
}

// BackendConfig describes a single backend endpoint.
type BackendConfig struct {
	URL    string `yaml:"url" json:"url" mapstructure:"url"`
	Weight int    `yaml:"weight,omitempty" json:"weight,omitempty" mapstructure:"weight"`
}

// BackendTLSConfig describes how the pool transport authenticates backends.
type BackendTLSConfig struct {
	// TrustClass selects what the backend's certificate is verified
	// against, through the injected TrustResolver: "platform" for a backend
	// the platform CA issued, "bmc" for a baseboard management controller.
	// Empty leaves the transport with default TLS trust.
	TrustClass string `yaml:"trust-class,omitempty" json:"trust_class,omitempty" mapstructure:"trust-class"`
	// MTLSClientCert requests a client certificate in the resolved TLS
	// configuration. Interpreted by the TrustResolver implementation.
	MTLSClientCert bool `yaml:"mtls-client-cert,omitempty" json:"mtls_client_cert,omitempty" mapstructure:"mtls-client-cert"`
}

// Validate checks the configuration and normalizes route Hosts entries to
// lowercase in place. It is fail-closed: every route must declare a known
// auth mode and reference a declared pool. All errors wrap typed sentinels.
func (c *Config) Validate() error {
	if len(c.Listeners) == 0 {
		return ErrNoListeners
	}
	if err := validateListeners(c.Listeners); err != nil {
		return err
	}
	poolTenants, err := validatePools(c.Pools)
	if err != nil {
		return err
	}
	if err := validateRoutes(c.Routes, poolTenants); err != nil {
		return err
	}
	return validateTenants(c.Routes, poolTenants)
}

func validateListeners(listeners []ListenerConfig) error {
	seen := make(map[string]struct{}, len(listeners))
	for i := range listeners {
		l := &listeners[i]
		if l.ID == "" {
			return &ConfigError{Kind: "listener", ID: l.Address, Err: ErrListenerIDRequired}
		}
		if _, dup := seen[l.ID]; dup {
			return &ConfigError{Kind: "listener", ID: l.ID, Err: ErrDuplicateListenerID}
		}
		seen[l.ID] = struct{}{}
		if l.Address == "" {
			return &ConfigError{Kind: "listener", ID: l.ID, Err: ErrListenerAddressRequired}
		}
		if l.Tenant != strings.TrimSpace(l.Tenant) {
			return &ConfigError{Kind: "listener", ID: l.ID, Err: ErrListenerTenantInvalid}
		}
		for _, p := range l.Protocols {
			if _, ok := validProtocols[p]; !ok {
				return &ConfigError{Kind: "listener", ID: l.ID, Err: ErrUnknownProtocol}
			}
		}
	}
	return nil
}

// validatePools returns the tenant of each pool by the pool's ID.
func validatePools(pools []BackendPoolConfig) (map[string]string, error) {
	tenants := make(map[string]string, len(pools))
	for i := range pools {
		p := &pools[i]
		if p.ID == "" {
			return nil, &ConfigError{Kind: "pool", Err: ErrPoolIDRequired}
		}
		if _, dup := tenants[p.ID]; dup {
			return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrDuplicatePoolID}
		}
		tenants[p.ID] = p.Tenant
		if p.Tenant != strings.TrimSpace(p.Tenant) {
			return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrTenantInvalid}
		}
		if len(p.Backends) == 0 {
			return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrNoBackends}
		}
		for _, b := range p.Backends {
			u, err := url.Parse(b.URL)
			if err != nil || u.Host == "" {
				return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrInvalidBackendURL}
			}
			if _, ok := validBackendSchemes[u.Scheme]; !ok {
				return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrInvalidBackendScheme}
			}
			if b.Weight < 0 {
				return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: ErrInvalidBackendWeight}
			}
		}
		if _, err := newBalancer(p.Balancer); err != nil {
			return nil, &ConfigError{Kind: "pool", ID: p.ID, Err: err}
		}
	}
	return tenants, nil
}

// validateTenants checks that no route mixes two tenants, and the client
// ranges of each. poolTenants holds the tenant of each pool by its ID.
func validateTenants(routes []RouteConfig, poolTenants map[string]string) error {
	hosts := make(map[string]string)
	for i := range routes {
		r := &routes[i]
		refuse := func(err error) error { return &ConfigError{Kind: "route", ID: r.ID, Err: err} }
		if r.Tenant != strings.TrimSpace(r.Tenant) {
			return refuse(ErrTenantInvalid)
		}
		if r.Tenant != poolTenants[r.PoolID] {
			return refuse(ErrTenantMismatch)
		}
		if r.Tenant != "" && len(r.Hosts) == 0 {
			return refuse(ErrTenantHostRequired)
		}
		for _, h := range r.Hosts {
			h = routeHost(h)
			if r.Tenant != "" && (h == "" || h == WildcardHost) {
				return refuse(ErrTenantHostRequired)
			}
			if tenant, shared := hosts[h]; shared && tenant != r.Tenant {
				return refuse(ErrHostOfTwoTenants)
			}
			hosts[h] = r.Tenant
		}
		if r.Tenant == "" && r.ClientRanges != nil && len(r.ClientRanges) == 0 {
			return refuse(ErrClientRangesEmpty)
		}
		if _, err := parseClientRanges(r.ClientRanges); err != nil {
			return refuse(err)
		}
	}
	return nil
}

func validateRoutes(routes []RouteConfig, poolTenants map[string]string) error {
	seen := make(map[string]struct{}, len(routes))
	for i := range routes {
		r := &routes[i]
		if r.ID == "" {
			return &ConfigError{Kind: "route", Err: ErrRouteIDRequired}
		}
		if _, dup := seen[r.ID]; dup {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrDuplicateRouteID}
		}
		seen[r.ID] = struct{}{}
		if r.PassthroughTCP {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrTCPPassthroughUnsupported}
		}
		if !strings.HasPrefix(r.PathPrefix, "/") {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrInvalidPathPrefix}
		}
		if r.Auth.Mode == "" {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrRouteAuthModeRequired}
		}
		if _, ok := validAuthModes[r.Auth.Mode]; !ok {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrInvalidAuthMode}
		}
		if r.PoolID == "" {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrRoutePoolRequired}
		}
		if _, ok := poolTenants[r.PoolID]; !ok {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrUnknownPoolID}
		}
		hasTokenPath := r.Auth.Mode == AuthModeToken || r.Auth.Mode == AuthModeMTLSOrToken
		if !hasTokenPath && (r.Auth.TokenZone != "" || len(r.Auth.RequiredScopes) > 0) {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrTokenModeRequired}
		}
		if r.Auth.Mode == AuthModePublic && (r.Auth.RequireIDevID || r.Auth.RequireAttestation || len(r.Auth.AllowedZones) > 0 || r.Auth.OPAPolicy != "") {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrPublicRouteChecks}
		}
		if r.Auth.Mode == AuthModeToken && r.Auth.RequireIDevID {
			return &ConfigError{Kind: "route", ID: r.ID, Err: ErrIDevIDRequiresMTLS}
		}
		for j, h := range r.Hosts {
			r.Hosts[j] = strings.ToLower(h)
		}
	}
	return nil
}
