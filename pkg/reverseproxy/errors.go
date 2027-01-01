package reverseproxy

import (
	"errors"
	"fmt"
)

// Sentinel errors returned (usually wrapped in a ConfigError) by Validate,
// New, Reload, Start, and Stop. Callers match them with errors.Is.
var (
	// ErrNoListeners is returned when the configuration declares no listeners.
	ErrNoListeners = errors.New("reverseproxy: at least one listener is required")

	// ErrListenerIDRequired is returned when a listener has an empty ID.
	ErrListenerIDRequired = errors.New("reverseproxy: listener id is required")

	// ErrListenerAddressRequired is returned when a listener has an empty address.
	ErrListenerAddressRequired = errors.New("reverseproxy: listener address is required")

	// ErrDuplicateListenerID is returned when two listeners share an ID.
	ErrDuplicateListenerID = errors.New("reverseproxy: duplicate listener id")

	// ErrListenerTenantInvalid is returned for a listener tenant that is
	// blank or carries leading or trailing spaces.
	ErrListenerTenantInvalid = errors.New("reverseproxy: listener tenant is invalid")

	// ErrMeterRequired is returned when a listener or a route names a tenant
	// and no traffic meter is wired: its traffic could not be charged to the
	// tenant.
	ErrMeterRequired = errors.New("reverseproxy: a tenant is named but no traffic meter is configured")

	// ErrMeterRefusedConn refuses a handshake for a host of a tenant when the
	// meter returned an error, which is wrapped beside it.
	ErrMeterRefusedConn = errors.New("reverseproxy: traffic meter refused the connection")

	// ErrMeterNoConn refuses a handshake for a host of a tenant when the meter
	// returned neither a connection nor an error.
	ErrMeterNoConn = errors.New("reverseproxy: traffic meter returned no connection")

	// ErrMeterNoListener is returned by Start when the meter returns neither a
	// listener nor an error. It counts as a refusal.
	ErrMeterNoListener = errors.New("reverseproxy: traffic meter returned no listener")

	// ErrUnknownProtocol is returned for a listener protocol other than "h1" or "h2".
	ErrUnknownProtocol = errors.New("reverseproxy: unknown listener protocol")

	// ErrRouteIDRequired is returned when a route has an empty ID.
	ErrRouteIDRequired = errors.New("reverseproxy: route id is required")

	// ErrDuplicateRouteID is returned when two routes share an ID.
	ErrDuplicateRouteID = errors.New("reverseproxy: duplicate route id")

	// ErrInvalidPathPrefix is returned when a route path prefix does not start with "/".
	ErrInvalidPathPrefix = errors.New("reverseproxy: route path prefix must start with \"/\"")

	// ErrTCPPassthroughUnsupported is returned when a route sets PassthroughTCP,
	// which is not supported by the engine yet.
	ErrTCPPassthroughUnsupported = errors.New("reverseproxy: tcp passthrough is not supported")

	// ErrRouteAuthModeRequired is returned when a route omits Auth.Mode. The
	// engine is fail-closed: every route must declare an explicit auth mode.
	ErrRouteAuthModeRequired = errors.New("reverseproxy: route auth mode is required")

	// ErrInvalidAuthMode is returned when a route declares an unknown auth mode.
	ErrInvalidAuthMode = errors.New("reverseproxy: invalid route auth mode")

	// ErrRoutePoolRequired is returned when a route omits its backend pool ID.
	ErrRoutePoolRequired = errors.New("reverseproxy: route pool id is required")

	// ErrUnknownPoolID is returned when a route references a pool that does not exist.
	ErrUnknownPoolID = errors.New("reverseproxy: route references unknown pool")

	// ErrPoolIDRequired is returned when a backend pool has an empty ID.
	ErrPoolIDRequired = errors.New("reverseproxy: pool id is required")

	// ErrDuplicatePoolID is returned when two backend pools share an ID.
	ErrDuplicatePoolID = errors.New("reverseproxy: duplicate pool id")

	// ErrNoBackends is returned when a backend pool declares no backends.
	ErrNoBackends = errors.New("reverseproxy: pool requires at least one backend")

	// ErrInvalidBackendURL is returned when a backend URL does not parse or has no host.
	ErrInvalidBackendURL = errors.New("reverseproxy: invalid backend url")

	// ErrInvalidBackendScheme is returned when a backend URL scheme is not http or https.
	ErrInvalidBackendScheme = errors.New("reverseproxy: backend url scheme must be http or https")

	// ErrInvalidBackendWeight is returned when a backend declares a negative weight.
	ErrInvalidBackendWeight = errors.New("reverseproxy: backend weight must not be negative")

	// ErrUnknownBalancer is returned when a pool declares an unregistered balancer.
	ErrUnknownBalancer = errors.New("reverseproxy: unknown balancer")

	// ErrAuthChainRequired is returned by New or Reload when any route requires
	// authentication but no AuthChain was injected. Fail-closed composition.
	ErrAuthChainRequired = errors.New("reverseproxy: auth chain required for non-public routes")

	// ErrTrustResolverRequired is returned by New or Reload when any pool sets a
	// TLS trust class but no TrustResolver was injected.
	ErrTrustResolverRequired = errors.New("reverseproxy: trust resolver required for pools with a trust class")

	// ErrTrustNotResolved is returned, in a TrustResolveError, when the
	// TrustResolver returns neither a TLS configuration nor an error. The
	// default trust never stands in for a trust class.
	ErrTrustNotResolved = errors.New("reverseproxy: trust resolver returned no tls configuration")

	// ErrTLSRequiredForAuth is returned by New or Reload when any route requires
	// authentication but no server TLS configuration was injected. Plain
	// listeners are permitted only when every route is public.
	ErrTLSRequiredForAuth = errors.New("reverseproxy: server tls required for non-public routes")

	// ErrTLSVersionTooLow is returned by New when the highest version of the
	// server TLS configuration is below TLS 1.3, the lowest one a listener
	// serves. A configuration chosen for one client is refused in the handshake.
	ErrTLSVersionTooLow = errors.New("reverseproxy: server tls must allow tls 1.3")

	// ErrServerTLSChoosesCertificate is returned by New when a certificate
	// source is set and the server TLS configuration carries certificates,
	// GetCertificate or GetConfigForClient: one choice would hide the other.
	ErrServerTLSChoosesCertificate = errors.New("reverseproxy: server tls must not choose a certificate beside the certificate source")

	// ErrCertificateSourceRequired is returned by SetCertificates for a nil source.
	ErrCertificateSourceRequired = errors.New("reverseproxy: certificate source is required")

	// ErrCertificateSourceNotConfigured is returned by SetCertificates when the
	// engine was built without a certificate source.
	ErrCertificateSourceNotConfigured = errors.New("reverseproxy: engine was built without a certificate source")

	// ErrEngineStarted is returned by Start when the engine is already running.
	ErrEngineStarted = errors.New("reverseproxy: engine already started")
)

// Sentinel errors of the tenant and the client ranges of a route or a pool.
var (
	// ErrTenantInvalid is returned for a tenant of a route or a pool that is
	// blank or carries leading or trailing spaces.
	ErrTenantInvalid = errors.New("reverseproxy: tenant is invalid")

	// ErrTenantMismatch is returned when a route and its pool do not name the
	// same tenant.
	ErrTenantMismatch = errors.New("reverseproxy: route and pool name different tenants")

	// ErrTenantHostRequired is returned when a route with a tenant lists no
	// host, an empty one or the wildcard.
	ErrTenantHostRequired = errors.New("reverseproxy: a route with a tenant must list exact hosts")

	// ErrHostOfTwoTenants is returned when two routes share a host and do not
	// name the same tenant.
	ErrHostOfTwoTenants = errors.New("reverseproxy: routes of one host name different tenants")

	// ErrInvalidClientRange is returned for a client range that is not an
	// address prefix, or is an IPv4-mapped IPv6 one.
	ErrInvalidClientRange = errors.New("reverseproxy: invalid client range")

	// ErrClientRangesEmpty is returned when a route without a tenant has a list
	// of client ranges with nothing in it. It could be read as open or as shut.
	ErrClientRangesEmpty = errors.New("reverseproxy: list of client ranges is empty")

	// ErrDialRequired is returned by New or Reload when a pool names a tenant
	// and no dial function is set: the engine cannot tell two tenants' networks
	// apart.
	ErrDialRequired = errors.New("reverseproxy: pool names a tenant but no dial function is configured")

	// ErrDialNoConnection fails a request whose dial function returned neither
	// a connection nor an error.
	ErrDialNoConnection = errors.New("reverseproxy: dial function returned no connection")

	// ErrTenantCertificatesRequired is returned by New or Reload when a route
	// names a tenant and no certificate source is set: a connection would not
	// be bound to a host, and so not to a tenant.
	ErrTenantCertificatesRequired = errors.New("reverseproxy: route names a tenant but no certificate source is configured")
)

// ConfigError wraps a sentinel validation error with the kind ("listener",
// "route", "pool") and ID of the offending configuration element.
type ConfigError struct {
	Kind string
	ID   string
	Err  error
}

// Error implements the error interface.
func (e *ConfigError) Error() string {
	return fmt.Sprintf("reverseproxy: %s %q: %v", e.Kind, e.ID, e.Err)
}

// Unwrap returns the wrapped sentinel error.
func (e *ConfigError) Unwrap() error { return e.Err }

// ListenerError wraps a runtime listener failure with the listener ID.
type ListenerError struct {
	ID  string
	Err error
}

// Error implements the error interface.
func (e *ListenerError) Error() string {
	return fmt.Sprintf("reverseproxy: listener %q: %v", e.ID, e.Err)
}

// Unwrap returns the wrapped error.
func (e *ListenerError) Unwrap() error { return e.Err }

// TrustResolveError wraps a TrustResolver failure with the pool and trust
// class that triggered the resolution.
type TrustResolveError struct {
	PoolID     string
	TrustClass string
	Err        error
}

// Error implements the error interface.
func (e *TrustResolveError) Error() string {
	return fmt.Sprintf("reverseproxy: pool %q trust class %q: %v", e.PoolID, e.TrustClass, e.Err)
}

// Unwrap returns the wrapped error.
func (e *TrustResolveError) Unwrap() error { return e.Err }

// Sentinel errors of a handshake whose certificate is refused, wrapped in a
// CertificateError.
var (
	// ErrServerNameRequired refuses a handshake that names no server.
	ErrServerNameRequired = errors.New("reverseproxy: handshake names no server")

	// ErrServerNameNotServed refuses a server name no route serves.
	ErrServerNameNotServed = errors.New("reverseproxy: no route serves the server name")

	// ErrNoCertificate refuses a handshake for which the certificate source
	// returned neither a certificate nor an error.
	ErrNoCertificate = errors.New("reverseproxy: certificate source returned no certificate")

	// ErrCertificateNoSigner refuses a certificate whose private key cannot sign.
	ErrCertificateNoSigner = errors.New("reverseproxy: certificate has no signer")
)

// CertificateError wraps the refusal of a handshake with the server name it was
// for. The name is empty when the client sent none.
type CertificateError struct {
	ServerName string
	Err        error
}

// Error implements the error interface.
func (e *CertificateError) Error() string {
	return fmt.Sprintf("reverseproxy: certificate for %q: %v", e.ServerName, e.Err)
}

// Unwrap returns the wrapped error.
func (e *CertificateError) Unwrap() error { return e.Err }

// Sentinel errors of a route that asks for a check the injected AuthChain does
// not report.
var (
	// ErrMTLSAuthNotConfigured is returned by New or Reload when a route
	// requires mTLS authentication but the injected chain reports no mTLS
	// capability.
	ErrMTLSAuthNotConfigured = errors.New("reverseproxy: route requires mtls but chain has no mtls capability")

	// ErrTokenAuthNotConfigured is returned by New or Reload when a route
	// declares a token auth mode but the injected chain reports no token
	// capability (no TokenAuthenticator configured). The configuration is
	// rejected at composition time so the demand cannot silently deny.
	ErrTokenAuthNotConfigured = errors.New("reverseproxy: route requires token auth but chain has no token capability")

	// ErrAttestationGateNotConfigured is returned by New or Reload when a
	// route sets RequireAttestation but the injected chain reports no
	// attestation capability.
	ErrAttestationGateNotConfigured = errors.New("reverseproxy: route requires attestation but chain has no attestation capability")

	// ErrOPANotConfigured is returned by New or Reload when a route sets
	// OPAPolicy but the injected chain reports no OPA capability.
	ErrOPANotConfigured = errors.New("reverseproxy: route sets opa policy but chain has no opa capability")

	// ErrZoneEnforcementNotConfigured is returned by New or Reload when a
	// route sets AllowedZones or BackendZone but the injected chain reports
	// no zone capability (zone extractor plus matrix provider).
	ErrZoneEnforcementNotConfigured = errors.New("reverseproxy: route requires zone enforcement but chain has no zone capability")
)

// Sentinel errors of auth fields that do not fit the route's auth mode.
var (
	// ErrTokenModeRequired is returned by Validate when a route sets a
	// token-path-only field (TokenZone or RequiredScopes) but declares an auth
	// mode without a token path. Scopes and the operator-assigned token zone
	// are meaningless for pure-mTLS or public routes; rejecting the
	// configuration keeps them from silently never being enforced.
	ErrTokenModeRequired = errors.New("reverseproxy: token-zone and required-scopes need a token auth mode")

	// ErrPublicRouteChecks is returned by Validate when a public route sets
	// RequireIDevID, RequireAttestation, AllowedZones or OPAPolicy. The caller
	// of a public route is not checked, so none of them would be enforced.
	ErrPublicRouteChecks = errors.New("reverseproxy: a public route cannot ask for a check of its caller")

	// ErrIDevIDRequiresMTLS is returned by Validate when a pure token-mode
	// route sets RequireIDevID. An IDevID is carried in the client
	// certificate, which a token-only route never presents, so the route
	// could never admit a request.
	ErrIDevIDRequiresMTLS = errors.New("reverseproxy: require-idevid needs an mtls auth mode")
)
