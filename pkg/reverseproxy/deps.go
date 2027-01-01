package reverseproxy

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
)

// AuthDecision is the result of an AuthChain evaluation for one request.
type AuthDecision struct {
	Allowed  bool
	Reason   string
	Identity *ClientIdentity
}

// ClientIdentity describes the authenticated caller as established by the
// auth chain.
type ClientIdentity struct {
	ID              string
	DeviceID        string
	Zone            string
	AuthMethod      string
	CertFingerprint string
	Attested        bool
	Roles           []string

	// SubjectDN and URISAN are the subject and the first URI name of the
	// client certificate, for the X-Forwarded-Client-Cert header. An
	// AuthChain sets them only from a certificate it has validated.
	SubjectDN string
	URISAN    string
}

// AuthChain authenticates a request against a route's auth requirements.
// The engine treats a returned error as a fail-closed deny.
type AuthChain interface {
	Authenticate(ctx context.Context, r *http.Request, route *CompiledRoute) (*AuthDecision, error)
}

// ChainCapabilities declares which auth mechanisms an AuthChain can enforce.
// New and Reload reject configurations whose routes demand a capability the
// injected chain does not report, so misconfiguration is impossible rather
// than runtime-denied.
type ChainCapabilities struct {
	// MTLS reports mutual-TLS client authentication support.
	MTLS bool
	// Token reports bearer-token validation support (a TokenAuthenticator
	// is configured on the chain).
	Token bool
	// Attestation reports attestation-freshness gating support (an
	// AttestationGate is configured on the chain).
	Attestation bool
	// OPA reports OPA policy evaluation support (a PolicyEvaluator is
	// configured on the chain).
	OPA bool
	// Zones reports zone extraction plus zone-matrix enforcement support.
	Zones bool
}

// CapabilityReporter is implemented by auth chains that can report their
// capabilities. Chains that do not implement it are assumed fully capable;
// the injector vouches for them.
type CapabilityReporter interface {
	Capabilities() ChainCapabilities
}

// chainCapabilities resolves the capabilities of an injected chain, assuming
// full capability for chains that do not report.
func chainCapabilities(a AuthChain) ChainCapabilities {
	if r, ok := a.(CapabilityReporter); ok {
		return r.Capabilities()
	}
	return ChainCapabilities{MTLS: true, Token: true, Attestation: true, OPA: true, Zones: true}
}

// TrustResolver resolves a client TLS configuration for a backend trust
// class.
type TrustResolver interface {
	ClientTLSConfig(ctx context.Context, trustClass, endpoint string) (*tls.Config, error)
}

// AuditSink receives one audit event per routing/authentication decision.
type AuditSink interface {
	Record(ctx context.Context, ev AuditEvent)
}

// Meter counts the traffic of a tenant: of each listener that names it, and of
// each connection to one of its hosts on a listener that names none. No
// connection is given to both methods.
type Meter interface {
	// Listener returns ln with every connection it accepts counted for tenant
	// at the listener named listenerID. An error keeps the engine from
	// starting: a tenant's traffic is never served uncounted.
	Listener(ln net.Listener, tenant, listenerID string) (net.Listener, error)
	// Conn returns conn with its traffic counted for tenant, accepted at the
	// listener named listenerID. The engine asks once the handshake has named
	// a host of the tenant. What the client sent until then is read from conn
	// again, so it is counted; what the engine sent until then, at most a
	// request for another client hello, is not. The engine closes what Conn
	// returns once, and that closes conn. An error refuses the handshake.
	Conn(conn net.Conn, tenant, listenerID string) (net.Conn, error)
}

// DialFunc opens a connection to address in the network of tenant, which is
// empty for a pool without one. ctx carries the deadline of the dial.
type DialFunc func(ctx context.Context, tenant, network, address string) (net.Conn, error)

// Deps carries the injected collaborators for an Engine. Auth is required
// whenever any route is non-public; Trust is required whenever any pool sets
// a TLS trust class; ServerTLS or Certificates is required whenever any route is
// non-public.
// A nil Audit is replaced with a no-op sink and a nil Logger with
// slog.Default().
type Deps struct {
	Auth      AuthChain
	Trust     TrustResolver
	Audit     AuditSink
	ServerTLS *tls.Config
	Logger    *slog.Logger
	// Certificates supplies the certificate of each handshake by its server
	// name. ServerTLS then carries none of its own, and may be nil when it has
	// nothing else to say; its client authentication settings stay in force.
	Certificates CertificateSource
	// Meter counts the traffic of every listener and every route that names a
	// tenant. Required when any does.
	Meter Meter
	// Dial opens every connection to a backend. Without it the engine dials
	// from its own network. Required when any pool names a tenant.
	Dial DialFunc
}

// withDefaults fills the optional collaborators that have safe defaults.
func (d Deps) withDefaults() Deps {
	if d.Audit == nil {
		d.Audit = noopSink{}
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Certificates != nil && d.ServerTLS == nil {
		d.ServerTLS = &tls.Config{MinVersion: tls.VersionTLS13}
	}
	return d
}

// checkServerTLS refuses a server TLS configuration no listener could serve,
// and one that chooses a certificate beside the certificate source.
func checkServerTLS(deps Deps) error {
	c := deps.ServerTLS
	if c == nil {
		return nil
	}
	if deps.Certificates != nil &&
		(len(c.Certificates) > 0 || c.GetCertificate != nil || c.GetConfigForClient != nil) {
		return ErrServerTLSChoosesCertificate
	}
	return checkTLSVersion(c)
}

// checkFailClosed enforces the fail-closed composition rules of New and
// Reload against an already validated configuration.

func checkFailClosed(cfg *Config, deps Deps) error {
	needsAuth := false
	for i := range cfg.Routes {
		if cfg.Routes[i].Auth.Mode != AuthModePublic {
			needsAuth = true
			break
		}
	}
	if needsAuth && deps.Auth == nil {
		return ErrAuthChainRequired
	}
	if needsAuth && deps.ServerTLS == nil {
		return ErrTLSRequiredForAuth
	}
	if needsAuth {
		if err := checkRouteCapabilities(cfg, deps); err != nil {
			return err
		}
	}
	for i := range cfg.Listeners {
		if cfg.Listeners[i].Tenant != "" && deps.Meter == nil {
			return &ConfigError{Kind: "listener", ID: cfg.Listeners[i].ID, Err: ErrMeterRequired}
		}
	}
	for i := range cfg.Routes {
		if cfg.Routes[i].Tenant == "" {
			continue
		}
		if deps.Meter == nil {
			return &ConfigError{Kind: "route", ID: cfg.Routes[i].ID, Err: ErrMeterRequired}
		}
		if deps.Certificates == nil {
			return &ConfigError{Kind: "route", ID: cfg.Routes[i].ID, Err: ErrTenantCertificatesRequired}
		}
	}
	for i := range cfg.Pools {
		if cfg.Pools[i].Tenant != "" && deps.Dial == nil {
			return &ConfigError{Kind: "pool", ID: cfg.Pools[i].ID, Err: ErrDialRequired}
		}
		if cfg.Pools[i].TLS.TrustClass != "" && deps.Trust == nil {
			return ErrTrustResolverRequired
		}
	}
	return nil
}

// checkRouteCapabilities rejects routes whose effective (defaults-merged)
// auth requirements demand a capability the injected chain does not report.
// All errors wrap typed sentinels in a route ConfigError.
func checkRouteCapabilities(cfg *Config, deps Deps) error {
	caps := chainCapabilities(deps.Auth)
	for i := range cfg.Routes {
		rc := &cfg.Routes[i]
		if rc.Auth.Mode == AuthModePublic {
			continue
		}
		a := rc.Auth
		mergeAuthDefaults(&a, cfg.Defaults)
		wantsMTLS := a.Mode == AuthModeMTLS || a.Mode == AuthModeMTLSOrToken
		wantsToken := a.Mode == AuthModeToken || a.Mode == AuthModeMTLSOrToken
		switch {
		case wantsMTLS && !caps.MTLS:
			return &ConfigError{Kind: "route", ID: rc.ID, Err: ErrMTLSAuthNotConfigured}
		case wantsToken && !caps.Token:
			return &ConfigError{Kind: "route", ID: rc.ID, Err: ErrTokenAuthNotConfigured}
		case a.RequireAttestation && !caps.Attestation:
			return &ConfigError{Kind: "route", ID: rc.ID, Err: ErrAttestationGateNotConfigured}
		case a.OPAPolicy != "" && !caps.OPA:
			return &ConfigError{Kind: "route", ID: rc.ID, Err: ErrOPANotConfigured}
		case (len(a.AllowedZones) > 0 || a.BackendZone != "") && !caps.Zones:
			return &ConfigError{Kind: "route", ID: rc.ID, Err: ErrZoneEnforcementNotConfigured}
		}
	}
	return nil
}
