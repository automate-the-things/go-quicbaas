package reverseproxy

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rangesConfig returns publicConfig with its route limited to ranges.
func rangesConfig(backendURL string, ranges ...string) Config {
	cfg := publicConfig(backendURL)
	cfg.Routes[0].ClientRanges = ranges
	return cfg
}

// requestFrom sends one request from remoteAddr to the engine.
func requestFrom(e *Engine, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://svc.example/", http.NoBody)
	req.RemoteAddr = remoteAddr
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestClientRanges_ClientOutsideRefusedAndRecorded(t *testing.T) {
	backend, calls := countingBackend(t)
	auth, sink := &fakeAuth{decision: &AuthDecision{Allowed: true}}, &captureSink{}
	cfg := rangesConfig(backend.URL, "198.51.100.0/24", "2001:db8::/32")
	cfg.Routes[0].Auth.Mode = AuthModeMTLS
	e, err := New(cfg, Deps{Auth: auth, Audit: sink, Logger: testLogger(), ServerTLS: &tls.Config{MinVersion: tls.VersionTLS13}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rec := requestFrom(e, "203.0.113.9:1234")
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "client address") || strings.Contains(body, "198.51.100") || strings.Contains(body, "2001:db8") {
		t.Errorf("body = %q, want a reason that does not list the ranges", body)
	}
	if got := calls.Load(); got != 0 {
		t.Errorf("the backend was called %d times, want 0", got)
	}
	if auth.routeSeen() != nil {
		t.Error("the auth chain was asked about a client outside the ranges")
	}
	if len(sink.events) != 1 {
		t.Fatalf("%d audit events, want 1", len(sink.events))
	}
	if ev := sink.last(t); ev.Decision != DecisionDeny || ev.RouteID != "svc" || ev.RemoteAddr != "203.0.113.9:1234" {
		t.Errorf("audit event = %+v, want a denial of route svc for the client", ev)
	}
	if got := e.state.Load().metrics["svc"].denied.Load(); got != 1 {
		t.Errorf("denied = %d, want 1", got)
	}

	if rec := requestFrom(e, "198.51.100.7:1234"); rec.Code != http.StatusOK || calls.Load() != 1 || auth.routeSeen() == nil {
		t.Errorf("client inside = %d, backend calls %d; want 200 and 1 after the auth chain", rec.Code, calls.Load())
	}
}

// TestClientRanges_EmptyListRefusesEveryClient checks that a tenant's route
// without ranges is shut, and a route without a tenant is open.
func TestClientRanges_EmptyListRefusesEveryClient(t *testing.T) {
	for name, ranges := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			cfg := tenantConfig()
			cfg.Routes[0].ClientRanges = ranges
			e, err := New(cfg, tenantDeps())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			table := e.state.Load().table
			for _, addr := range []string{"127.0.0.1:1", "192.0.2.1:1", "[::1]:1", ""} {
				if table.match("a.example.com", "/").admits(addr) {
					t.Errorf("the tenant's route admits %q", addr)
				}
				if !table.match("b.example.com", "/").admits(addr) {
					t.Errorf("the route without a tenant refuses %q", addr)
				}
			}
		})
	}
}

func TestClientRanges_Addresses(t *testing.T) {
	e, err := New(rangesConfig("http://192.0.2.1:8080", "198.51.100.7/24", "2001:db8::/32", "fe80::/10"), Deps{Logger: testLogger()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	route := e.state.Load().table.match("svc.example", "/")
	for addr, want := range map[string]bool{
		"198.51.100.200:1234":          true,
		"198.51.101.1:1234":            false,
		"[2001:db8::5]:1234":           true,
		"[2001:db9::5]:1234":           false,
		"[::ffff:198.51.100.200]:1234": true,
		"[::ffff:203.0.113.1]:1234":    false,
		"[fe80::1%eth0]:1234":          true,
		"[2001:db9::1%eth0]:1234":      false,
		"":                             false,
		"198.51.100.200":               false,
		"localhost:1234":               false,
		"@":                            false,
	} {
		if got := route.admits(addr); got != want {
			t.Errorf("admits(%q) = %t, want %t", addr, got, want)
		}
	}
}

func TestClientRanges_ChangeWithoutARestart(t *testing.T) {
	backend, calls := countingBackend(t)
	e, addr := startEngine(t, rangesConfig(backend.URL, "198.51.100.0/24"), Deps{})
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	status := func() int {
		t.Helper()
		resp, err := client.Get("http://" + addr + "/")
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer closeBody(t, resp)
		_ = readBody(t, resp)
		return resp.StatusCode
	}
	for i, tt := range []struct {
		ranges []string
		want   int
		calls  int64
	}{
		{[]string{"198.51.100.0/24"}, http.StatusForbidden, 0},
		{[]string{"198.51.100.0/24", "127.0.0.0/8"}, http.StatusOK, 1},
		{[]string{"198.51.100.0/24"}, http.StatusForbidden, 1},
		{nil, http.StatusOK, 2},
	} {
		if err := e.Reload(rangesConfig(backend.URL, tt.ranges...)); err != nil {
			t.Fatalf("Reload: %v", err)
		}
		if got := status(); got != tt.want || calls.Load() != tt.calls {
			t.Errorf("change %d: status %d and %d backend calls, want %d and %d", i, got, calls.Load(), tt.want, tt.calls)
		}
	}
}
