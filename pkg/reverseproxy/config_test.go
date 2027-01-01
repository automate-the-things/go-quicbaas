package reverseproxy

import (
	"context"
	"errors"
	"net"
	"testing"
)

// validConfig returns a fully valid multi-element configuration for mutation
// in table tests.
func validConfig() Config {
	return Config{
		Listeners: []ListenerConfig{
			{ID: "main", Address: "127.0.0.1:0", Protocols: []string{ProtocolH1, ProtocolH2}},
			{ID: "alt", Address: "127.0.0.1:0"},
		},
		Routes: []RouteConfig{
			{ID: "api", Hosts: []string{"API.Example.COM"}, PathPrefix: "/api", PoolID: "pool-a", Auth: AuthRequirements{Mode: AuthModeMTLS}},
			{ID: "web", Hosts: []string{"*"}, PathPrefix: "/", PoolID: "pool-b", Auth: AuthRequirements{Mode: AuthModePublic}},
		},
		Pools: []BackendPoolConfig{
			{ID: "pool-a", Backends: []BackendConfig{{URL: "https://192.0.2.1:8443", Weight: 1}}},
			{ID: "pool-b", Backends: []BackendConfig{{URL: "http://192.0.2.2:8080"}}, Balancer: BalancerRoundRobin},
		},
	}
}

// tenantConfig returns a configuration in which the host a.example.com belongs
// to tenant-a and every other host to none.
func tenantConfig() Config {
	return Config{
		Listeners: []ListenerConfig{{ID: "main", Address: "127.0.0.1:0"}},
		Routes: []RouteConfig{
			{
				ID: "a", Hosts: []string{"a.example.com"}, PathPrefix: "/", PoolID: "pool-a", Tenant: "tenant-a",
				ClientRanges: []string{"127.0.0.0/8", "::1/128"}, Auth: AuthRequirements{Mode: AuthModePublic},
			},
			{ID: "rest", PathPrefix: "/", PoolID: "pool", Auth: AuthRequirements{Mode: AuthModePublic}},
		},
		Pools: []BackendPoolConfig{
			{ID: "pool-a", Tenant: "tenant-a", Backends: []BackendConfig{{URL: "http://192.0.2.1:8080"}}},
			{ID: "pool", Backends: []BackendConfig{{URL: "http://192.0.2.1:8080"}}},
		},
	}
}

// tenantDeps returns collaborators that satisfy tenantConfig.
func tenantDeps() Deps {
	return Deps{
		Logger: testLogger(), Meter: &fakeMeter{}, Certificates: &fakeSource{},
		Dial: func(ctx context.Context, _, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}
}

// TestTenant_Refusals checks that New and Reload refuse each configuration in
// which a tenant is not separate from the others.
func TestTenant_Refusals(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(*Config, *Deps)
		kind, id string
		want     error
	}{
		{"valid", func(*Config, *Deps) {}, "", "", nil},
		{"no ranges on a route with a tenant", func(c *Config, _ *Deps) { c.Routes[0].ClientRanges = nil }, "", "", nil},
		{"empty list on a route with a tenant", func(c *Config, _ *Deps) { c.Routes[0].ClientRanges = []string{} }, "", "", nil},
		{"ranges without a tenant", func(c *Config, _ *Deps) { c.Routes[1].ClientRanges = []string{"2001:db8::/32"} }, "", "", nil},
		{"two routes of one tenant and host", func(c *Config, _ *Deps) {
			r := c.Routes[0]
			r.ID, r.PathPrefix = "a2", "/api"
			c.Routes = append(c.Routes, r)
		}, "", "", nil},
		{"route tenant blank", func(c *Config, _ *Deps) { c.Routes[0].Tenant = " " }, "route", "a", ErrTenantInvalid},
		{"route tenant with a space", func(c *Config, _ *Deps) { c.Routes[0].Tenant = "tenant-a " }, "route", "a", ErrTenantInvalid},
		{"pool tenant with a space", func(c *Config, _ *Deps) { c.Pools[0].Tenant = " tenant-a" }, "pool", "pool-a", ErrTenantInvalid},
		{"pool of another tenant", func(c *Config, _ *Deps) { c.Pools[0].Tenant = "tenant-b" }, "route", "a", ErrTenantMismatch},
		{"pool without the route's tenant", func(c *Config, _ *Deps) { c.Pools[0].Tenant = "" }, "route", "a", ErrTenantMismatch},
		{"route without the pool's tenant", func(c *Config, _ *Deps) { c.Routes[1].PoolID = "pool-a" }, "route", "rest", ErrTenantMismatch},
		{"no host", func(c *Config, _ *Deps) { c.Routes[0].Hosts = nil }, "route", "a", ErrTenantHostRequired},
		{"wildcard host", func(c *Config, _ *Deps) { c.Routes[0].Hosts = []string{"a.example.com", "*"} }, "route", "a", ErrTenantHostRequired},
		{"wildcard host with a final dot", func(c *Config, _ *Deps) { c.Routes[0].Hosts = []string{"*."} }, "route", "a", ErrTenantHostRequired},
		{"empty host", func(c *Config, _ *Deps) { c.Routes[0].Hosts = []string{""} }, "route", "a", ErrTenantHostRequired},
		{"host shared with a route without a tenant", func(c *Config, _ *Deps) {
			c.Routes[1].Hosts = []string{"A.Example.com."}
		}, "route", "rest", ErrHostOfTwoTenants},
		{"host shared with another tenant", func(c *Config, _ *Deps) {
			c.Routes[1].Hosts, c.Routes[1].Tenant, c.Pools[1].Tenant = []string{"b.example.com", "a.example.com"}, "tenant-b", "tenant-b"
		}, "route", "rest", ErrHostOfTwoTenants},
		{"range that is an address", func(c *Config, _ *Deps) { c.Routes[0].ClientRanges = []string{"192.0.2.1"} }, "route", "a", ErrInvalidClientRange},
		{"range that is no prefix", func(c *Config, _ *Deps) {
			c.Routes[1].ClientRanges = []string{"192.0.2.0/24", "192.0.2.0/33"}
		}, "route", "rest", ErrInvalidClientRange},
		{"mapped range", func(c *Config, _ *Deps) { c.Routes[0].ClientRanges = []string{"::ffff:192.0.2.0/120"} }, "route", "a", ErrInvalidClientRange},
		{"empty list without a tenant", func(c *Config, _ *Deps) { c.Routes[1].ClientRanges = []string{} }, "route", "rest", ErrClientRangesEmpty},
		{"no dial function", func(_ *Config, d *Deps) { d.Dial = nil }, "pool", "pool-a", ErrDialRequired},
		{"no meter", func(_ *Config, d *Deps) { d.Meter = nil }, "route", "a", ErrMeterRequired},
		{"no certificate source", func(_ *Config, d *Deps) { d.Certificates = nil }, "route", "a", ErrTenantCertificatesRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := func(call string, err error) {
				t.Helper()
				if tt.want == nil {
					if err != nil {
						t.Errorf("%s = %v, want nil", call, err)
					}
					return
				}
				var refused *ConfigError
				if !errors.As(err, &refused) || !errors.Is(err, tt.want) || refused.Kind != tt.kind || refused.ID != tt.id {
					t.Errorf("%s = %v, want %v of %s %q", call, err, tt.want, tt.kind, tt.id)
				}
			}
			cfg, deps := tenantConfig(), tenantDeps()
			tt.mutate(&cfg, &deps)
			_, err := New(cfg, deps)
			check("New", err)

			running, err := New(publicConfig("http://192.0.2.1:8080"), deps)
			if err != nil {
				t.Fatalf("New without a tenant: %v", err)
			}
			check("Reload", running.Reload(cfg))
		})
	}
}

// TestTenant_HostNotServedByAWildcardRoute checks that a path no route of a
// tenant's host serves is not handed to a route of no tenant.
func TestTenant_HostNotServedByAWildcardRoute(t *testing.T) {
	cfg := tenantConfig()
	cfg.Routes[0].PathPrefix = "/api"
	e, err := New(cfg, tenantDeps())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, tt := range []struct{ host, path, want string }{
		{"a.example.com", "/api/v1", "a"},
		{"a.example.com", "/other", ""},
		{"A.Example.com.:443", "/other", ""},
		{"b.example.com", "/other", "rest"},
	} {
		got := ""
		if cr := e.state.Load().table.match(tt.host, tt.path); cr != nil {
			got = cr.cfg.ID
		}
		if got != tt.want {
			t.Errorf("match(%q, %q) = route %q, want %q", tt.host, tt.path, got, tt.want)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr error
	}{
		{"valid", func(c *Config) {}, nil},
		{"no listeners", func(c *Config) { c.Listeners = nil }, ErrNoListeners},
		{"listener id required", func(c *Config) { c.Listeners[0].ID = "" }, ErrListenerIDRequired},
		{"duplicate listener id", func(c *Config) { c.Listeners[1].ID = "main" }, ErrDuplicateListenerID},
		{"listener address required", func(c *Config) { c.Listeners[0].Address = "" }, ErrListenerAddressRequired},
		{"unknown protocol h3", func(c *Config) { c.Listeners[0].Protocols = []string{"h3"} }, ErrUnknownProtocol},
		{"unknown protocol junk", func(c *Config) { c.Listeners[1].Protocols = []string{"spdy"} }, ErrUnknownProtocol},
		{"route id required", func(c *Config) { c.Routes[0].ID = "" }, ErrRouteIDRequired},
		{"duplicate route id", func(c *Config) { c.Routes[1].ID = "api" }, ErrDuplicateRouteID},
		{"tcp passthrough unsupported", func(c *Config) { c.Routes[0].PassthroughTCP = true }, ErrTCPPassthroughUnsupported},
		{"empty path prefix", func(c *Config) { c.Routes[0].PathPrefix = "" }, ErrInvalidPathPrefix},
		{"relative path prefix", func(c *Config) { c.Routes[0].PathPrefix = "api" }, ErrInvalidPathPrefix},
		{"auth mode required", func(c *Config) { c.Routes[0].Auth.Mode = "" }, ErrRouteAuthModeRequired},
		{"invalid auth mode", func(c *Config) { c.Routes[0].Auth.Mode = "anonymous" }, ErrInvalidAuthMode},
		{"route pool required", func(c *Config) { c.Routes[0].PoolID = "" }, ErrRoutePoolRequired},
		{"unknown pool id", func(c *Config) { c.Routes[0].PoolID = "missing" }, ErrUnknownPoolID},
		{"pool id required", func(c *Config) { c.Pools[0].ID = ""; c.Routes[0].PoolID = "pool-b" }, ErrPoolIDRequired},
		{"duplicate pool id", func(c *Config) { c.Pools[1].ID = "pool-a" }, ErrDuplicatePoolID},
		{"no backends", func(c *Config) { c.Pools[0].Backends = nil }, ErrNoBackends},
		{"backend url unparsable", func(c *Config) { c.Pools[0].Backends[0].URL = "://bad" }, ErrInvalidBackendURL},
		{"backend url no host", func(c *Config) { c.Pools[0].Backends[0].URL = "http://" }, ErrInvalidBackendURL},
		{"backend scheme ftp", func(c *Config) { c.Pools[0].Backends[0].URL = "ftp://192.0.2.1" }, ErrInvalidBackendScheme},
		{"backend scheme unix", func(c *Config) { c.Pools[0].Backends[0].URL = "unix:///run/x.sock" }, ErrInvalidBackendURL},
		{"negative backend weight", func(c *Config) { c.Pools[0].Backends[0].Weight = -1 }, ErrInvalidBackendWeight},
		{"unknown balancer", func(c *Config) { c.Pools[0].Balancer = "least-conn" }, ErrUnknownBalancer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Validate() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// TestConfigValidateRefusesChecksOnAPublicRoute verifies that a public route
// which also asks for a check of the caller is refused: nothing would make it.
func TestConfigValidateRefusesChecksOnAPublicRoute(t *testing.T) {
	for name, mutate := range map[string]func(*AuthRequirements){
		"idevid":        func(a *AuthRequirements) { a.RequireIDevID = true },
		"attestation":   func(a *AuthRequirements) { a.RequireAttestation = true },
		"allowed zones": func(a *AuthRequirements) { a.AllowedZones = []string{"control-plane"} },
		"opa policy":    func(a *AuthRequirements) { a.OPAPolicy = "proxy_authz" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			mutate(&cfg.Routes[1].Auth)
			var ce *ConfigError
			if err := cfg.Validate(); !errors.Is(err, ErrPublicRouteChecks) || !errors.As(err, &ce) || ce.ID != "web" {
				t.Fatalf("Validate() = %v, want ErrPublicRouteChecks of route web", err)
			}
		})
	}
}

func TestConfigValidateNormalizesHosts(t *testing.T) {
	cfg := validConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := cfg.Routes[0].Hosts[0]; got != "api.example.com" {
		t.Fatalf("host = %q, want lowercase api.example.com", got)
	}
}

func TestConfigValidateErrorCarriesElementID(t *testing.T) {
	cfg := validConfig()
	cfg.Routes[0].Auth.Mode = "bogus"
	err := cfg.Validate()
	var cerr *ConfigError
	if !errors.As(err, &cerr) {
		t.Fatalf("error %T, want *ConfigError", err)
	}
	if cerr.Kind != "route" || cerr.ID != "api" {
		t.Fatalf("ConfigError = %+v, want route/api", cerr)
	}
}
