// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package reverseproxy re-exports the reverse-proxy engine, so a host outside
// this repository runs the same engine as the node's own listener. The host
// supplies its checks of a caller, the trust of a backend, its audit record and
// its traffic count through Deps. See docs/reverse-proxy/README.md.
package reverseproxy

import "github.com/jeremyhahn/go-quicbaas/pkg/reverseproxy"

// The values of AuthRequirements.Mode.
const (
	AuthModePublic      = reverseproxy.AuthModePublic
	AuthModeMTLS        = reverseproxy.AuthModeMTLS
	AuthModeToken       = reverseproxy.AuthModeToken
	AuthModeMTLSOrToken = reverseproxy.AuthModeMTLSOrToken
)

// The values of ListenerConfig.Protocols.
const (
	ProtocolH1 = reverseproxy.ProtocolH1
	ProtocolH2 = reverseproxy.ProtocolH2
)

// The values of AuditEvent.Decision.
const (
	DecisionAllow   = reverseproxy.DecisionAllow
	DecisionDeny    = reverseproxy.DecisionDeny
	DecisionError   = reverseproxy.DecisionError
	DecisionNoRoute = reverseproxy.DecisionNoRoute
)

// BalancerRoundRobin is the balancer of a pool that names none.
const BalancerRoundRobin = reverseproxy.BalancerRoundRobin

// WildcardHost matches every host in RouteConfig.Hosts.
const WildcardHost = reverseproxy.WildcardHost

type (
	// AuditEvent is one routing or authentication decision.
	AuditEvent = reverseproxy.AuditEvent
	// AuditSink receives one event per decision.
	AuditSink = reverseproxy.AuditSink
	// AuthChain checks the caller of a route that is not public.
	AuthChain = reverseproxy.AuthChain
	// AuthDecision is the answer of an AuthChain for one request.
	AuthDecision = reverseproxy.AuthDecision
	// AuthDefaults fills auth fields a route leaves unset.
	AuthDefaults = reverseproxy.AuthDefaults
	// AuthRequirements is what the AuthChain enforces for a route.
	AuthRequirements = reverseproxy.AuthRequirements
	// BackendConfig is one backend of a pool.
	BackendConfig = reverseproxy.BackendConfig
	// BackendPoolConfig is a set of backends that share a transport.
	BackendPoolConfig = reverseproxy.BackendPoolConfig
	// BackendTLSConfig is how a pool's transport checks its backends.
	BackendTLSConfig = reverseproxy.BackendTLSConfig
	// Balancer chooses the backend of a request.
	Balancer = reverseproxy.Balancer
	// CapabilityReporter is an AuthChain that says which checks it can make.
	CapabilityReporter = reverseproxy.CapabilityReporter
	// CertificateError names the server name a refused handshake was for.
	CertificateError = reverseproxy.CertificateError
	// CertificateSource supplies the certificate of a host.
	CertificateSource = reverseproxy.CertificateSource
	// ChainCapabilities lists the checks an AuthChain can make.
	ChainCapabilities = reverseproxy.ChainCapabilities
	// ClientIdentity is the caller an AuthChain established.
	ClientIdentity = reverseproxy.ClientIdentity
	// CompiledRoute is the route an AuthChain is asked about.
	CompiledRoute = reverseproxy.CompiledRoute
	// Config is the engine's configuration.
	Config = reverseproxy.Config
	// ConfigError names the listener, route or pool a refusal is about.
	ConfigError = reverseproxy.ConfigError
	// ControlPlaneConfig is the routes, pools and defaults without listeners.
	ControlPlaneConfig = reverseproxy.ControlPlaneConfig
	// Deps is what the host supplies to an Engine.
	Deps = reverseproxy.Deps
	// DialFunc opens a connection to a backend in the network of a tenant.
	DialFunc = reverseproxy.DialFunc
	// Engine is the reverse proxy.
	Engine = reverseproxy.Engine
	// ListenerConfig is one address the engine listens on.
	ListenerConfig = reverseproxy.ListenerConfig
	// ListenerError names the listener that failed.
	ListenerError = reverseproxy.ListenerError
	// ListenerStatus is one listener's configuration and bound address.
	ListenerStatus = reverseproxy.ListenerStatus
	// Meter counts the traffic of each tenant.
	Meter = reverseproxy.Meter
	// MetricsSnapshot is the engine's counters at one moment.
	MetricsSnapshot = reverseproxy.MetricsSnapshot
	// RouteConfig maps hosts and a path prefix to a pool.
	RouteConfig = reverseproxy.RouteConfig
	// RouteMetrics is one route's counters.
	RouteMetrics = reverseproxy.RouteMetrics
	// Status is the engine's state.
	Status = reverseproxy.Status
	// TrustResolveError names the pool whose trust did not resolve.
	TrustResolveError = reverseproxy.TrustResolveError
	// TrustResolver supplies the TLS configuration for a pool's backends.
	TrustResolver = reverseproxy.TrustResolver
)

// The engine's refusals, matched with errors.Is.
var (
	ErrNoListeners                    = reverseproxy.ErrNoListeners
	ErrListenerIDRequired             = reverseproxy.ErrListenerIDRequired
	ErrListenerAddressRequired        = reverseproxy.ErrListenerAddressRequired
	ErrDuplicateListenerID            = reverseproxy.ErrDuplicateListenerID
	ErrListenerTenantInvalid          = reverseproxy.ErrListenerTenantInvalid
	ErrMeterRequired                  = reverseproxy.ErrMeterRequired
	ErrMeterNoListener                = reverseproxy.ErrMeterNoListener
	ErrUnknownProtocol                = reverseproxy.ErrUnknownProtocol
	ErrRouteIDRequired                = reverseproxy.ErrRouteIDRequired
	ErrDuplicateRouteID               = reverseproxy.ErrDuplicateRouteID
	ErrInvalidPathPrefix              = reverseproxy.ErrInvalidPathPrefix
	ErrTCPPassthroughUnsupported      = reverseproxy.ErrTCPPassthroughUnsupported
	ErrRouteAuthModeRequired          = reverseproxy.ErrRouteAuthModeRequired
	ErrInvalidAuthMode                = reverseproxy.ErrInvalidAuthMode
	ErrRoutePoolRequired              = reverseproxy.ErrRoutePoolRequired
	ErrUnknownPoolID                  = reverseproxy.ErrUnknownPoolID
	ErrPoolIDRequired                 = reverseproxy.ErrPoolIDRequired
	ErrDuplicatePoolID                = reverseproxy.ErrDuplicatePoolID
	ErrNoBackends                     = reverseproxy.ErrNoBackends
	ErrInvalidBackendURL              = reverseproxy.ErrInvalidBackendURL
	ErrInvalidBackendScheme           = reverseproxy.ErrInvalidBackendScheme
	ErrInvalidBackendWeight           = reverseproxy.ErrInvalidBackendWeight
	ErrUnknownBalancer                = reverseproxy.ErrUnknownBalancer
	ErrAuthChainRequired              = reverseproxy.ErrAuthChainRequired
	ErrTrustResolverRequired          = reverseproxy.ErrTrustResolverRequired
	ErrTrustNotResolved               = reverseproxy.ErrTrustNotResolved
	ErrTLSRequiredForAuth             = reverseproxy.ErrTLSRequiredForAuth
	ErrTLSVersionTooLow               = reverseproxy.ErrTLSVersionTooLow
	ErrServerTLSChoosesCertificate    = reverseproxy.ErrServerTLSChoosesCertificate
	ErrCertificateSourceRequired      = reverseproxy.ErrCertificateSourceRequired
	ErrCertificateSourceNotConfigured = reverseproxy.ErrCertificateSourceNotConfigured
	ErrServerNameRequired             = reverseproxy.ErrServerNameRequired
	ErrServerNameNotServed            = reverseproxy.ErrServerNameNotServed
	ErrNoCertificate                  = reverseproxy.ErrNoCertificate
	ErrCertificateNoSigner            = reverseproxy.ErrCertificateNoSigner
	ErrEngineStarted                  = reverseproxy.ErrEngineStarted
	ErrMTLSAuthNotConfigured          = reverseproxy.ErrMTLSAuthNotConfigured
	ErrTokenAuthNotConfigured         = reverseproxy.ErrTokenAuthNotConfigured
	ErrAttestationGateNotConfigured   = reverseproxy.ErrAttestationGateNotConfigured
	ErrOPANotConfigured               = reverseproxy.ErrOPANotConfigured
	ErrZoneEnforcementNotConfigured   = reverseproxy.ErrZoneEnforcementNotConfigured
	ErrTokenModeRequired              = reverseproxy.ErrTokenModeRequired
	ErrPublicRouteChecks              = reverseproxy.ErrPublicRouteChecks
	ErrIDevIDRequiresMTLS             = reverseproxy.ErrIDevIDRequiresMTLS
	ErrTenantInvalid                  = reverseproxy.ErrTenantInvalid
	ErrTenantMismatch                 = reverseproxy.ErrTenantMismatch
	ErrTenantHostRequired             = reverseproxy.ErrTenantHostRequired
	ErrHostOfTwoTenants               = reverseproxy.ErrHostOfTwoTenants
	ErrInvalidClientRange             = reverseproxy.ErrInvalidClientRange
	ErrClientRangesEmpty              = reverseproxy.ErrClientRangesEmpty
	ErrDialRequired                   = reverseproxy.ErrDialRequired
	ErrDialNoConnection               = reverseproxy.ErrDialNoConnection
	ErrTenantCertificatesRequired     = reverseproxy.ErrTenantCertificatesRequired
	ErrMeterRefusedConn               = reverseproxy.ErrMeterRefusedConn
	ErrMeterNoConn                    = reverseproxy.ErrMeterNoConn
)

// New validates the configuration and returns an Engine that is ready to start.
func New(cfg Config, deps Deps) (*Engine, error) { return reverseproxy.New(cfg, deps) }
