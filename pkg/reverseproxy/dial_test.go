package reverseproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sharedAddress is a backend address that two tenants use, each in a network
// of its own.
const sharedAddress = "192.0.2.10:8080"

// tenantNetworks is a host's dial function: an address is looked up in the
// network of the tenant.
type tenantNetworks struct {
	backends map[string]string // the real address by tenant

	mu    sync.Mutex
	dials []string
}

func (n *tenantNetworks) dial(ctx context.Context, tenant, network, address string) (net.Conn, error) {
	n.mu.Lock()
	n.dials = append(n.dials, tenant+" "+network+" "+address)
	n.mu.Unlock()
	return (&net.Dialer{}).DialContext(ctx, network, n.backends[tenant])
}

func (n *tenantNetworks) seen() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.dials)
}

// namedBackend starts a backend that answers with name.
func namedBackend(t *testing.T, name string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, name)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// poolRequest sends one request to the shared address over the transport of a
// pool and returns the answer.
func poolRequest(t *testing.T, e *Engine, poolID string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+sharedAddress+"/", http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := e.state.Load().pools[poolID].transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("pool %s: %v", poolID, err)
	}
	defer closeBody(t, resp)
	return readBody(t, resp)
}

// twoTenantsConfig gives each of the two hosts to a tenant of its own. Both
// pools have the same backend address.
func twoTenantsConfig(backendURL string) Config {
	cfg := Config{Listeners: []ListenerConfig{{ID: "main", Address: "127.0.0.1:0"}}}
	for _, tt := range []struct{ host, tenant string }{{hostA, "tenant-a"}, {hostB, "tenant-b"}} {
		cfg.Routes = append(cfg.Routes, RouteConfig{
			ID: "route-" + tt.tenant, Hosts: []string{tt.host}, PathPrefix: "/", PoolID: "pool-" + tt.tenant,
			Tenant: tt.tenant, ClientRanges: []string{"127.0.0.0/8"}, Auth: AuthRequirements{Mode: AuthModePublic},
		})
		cfg.Pools = append(cfg.Pools, BackendPoolConfig{
			ID: "pool-" + tt.tenant, Tenant: tt.tenant, Backends: []BackendConfig{{URL: backendURL}},
		})
	}
	return cfg
}

func TestDial_TwoTenantsOnOneAddress(t *testing.T) {
	cfg := twoTenantsConfig("http://" + sharedAddress)
	cfg.Pools = append(cfg.Pools, BackendPoolConfig{ID: "pool", Backends: []BackendConfig{{URL: "http://" + sharedAddress}}})
	networks := &tenantNetworks{backends: map[string]string{
		"tenant-a": namedBackend(t, "backend of a"),
		"tenant-b": namedBackend(t, "backend of b"),
		"":         namedBackend(t, "backend of no tenant"),
	}}
	deps := tenantDeps()
	deps.Dial = networks.dial
	e, err := New(cfg, deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for range 2 {
		for poolID, want := range map[string]string{
			"pool-tenant-a": "backend of a", "pool-tenant-b": "backend of b", "pool": "backend of no tenant",
		} {
			if got := poolRequest(t, e, poolID); got != want {
				t.Errorf("pool %s reached %q, want %q", poolID, got, want)
			}
		}
	}
	got := networks.seen()
	slices.Sort(got)
	want := []string{" tcp " + sharedAddress, "tenant-a tcp " + sharedAddress, "tenant-b tcp " + sharedAddress}
	if !slices.Equal(got, want) {
		t.Errorf("dials = %q, want %q", got, want)
	}
}

func TestDial_TenantWithoutADialFunctionRefused(t *testing.T) {
	deps := tenantDeps()
	deps.Dial = nil
	var refused *ConfigError
	if _, err := New(twoTenantsConfig("http://"+sharedAddress), deps); !errors.Is(err, ErrDialRequired) ||
		!errors.As(err, &refused) || refused.ID != "pool-tenant-a" {
		t.Fatalf("New = %v, want ErrDialRequired of pool-tenant-a", err)
	}
}

// TestDial_ChangedTenantTakesNoOldConnection checks that a pool that is given
// to another tenant leaves the open connection of the first one behind.
func TestDial_ChangedTenantTakesNoOldConnection(t *testing.T) {
	networks := &tenantNetworks{backends: map[string]string{
		"tenant-a": namedBackend(t, "backend of a"),
		"tenant-b": namedBackend(t, "backend of b"),
	}}
	deps := tenantDeps()
	deps.Dial = networks.dial
	cfg := twoTenantsConfig("http://" + sharedAddress)
	e, err := New(cfg, deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := poolRequest(t, e, "pool-tenant-a"); got != "backend of a" {
		t.Fatalf("reached %q, want the backend of a", got)
	}

	moved := twoTenantsConfig("http://" + sharedAddress)
	moved.Routes[0].Tenant, moved.Pools[0].Tenant = "tenant-b", "tenant-b"
	if err := e.Reload(moved); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := poolRequest(t, e, "pool-tenant-a"); got != "backend of b" {
		t.Errorf("after the change reached %q, want the backend of b", got)
	}
}

func TestDial_NoConnectionIsAnError(t *testing.T) {
	var left time.Duration
	deps := tenantDeps()
	deps.Dial = func(ctx context.Context, _, _, _ string) (net.Conn, error) {
		if deadline, ok := ctx.Deadline(); ok {
			left = time.Until(deadline)
		}
		return nil, nil
	}
	sink := &captureSink{}
	deps.Audit = sink
	e, err := New(publicConfig("http://"+sharedAddress), deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://svc.example/", http.NoBody))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if ev := sink.last(t); ev.Decision != DecisionError || !strings.Contains(ev.Reason, ErrDialNoConnection.Error()) {
		t.Errorf("audit event = %+v, want an error that names the missing connection", ev)
	}
	if left <= 0 || left > defaultDialTimeout {
		t.Errorf("the dial had %v left, want at most %v", left, defaultDialTimeout)
	}

	_, err = e.state.Load().pools["pool"].transport.DialContext(t.Context(), "tcp", sharedAddress)
	if !errors.Is(err, ErrDialNoConnection) {
		t.Errorf("dial = %v, want ErrDialNoConnection", err)
	}
}
