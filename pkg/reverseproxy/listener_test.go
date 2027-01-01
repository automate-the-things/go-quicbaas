package reverseproxy

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"testing"
)

func TestEngineStartServesPlainHTTP(t *testing.T) {
	backend := okBackend(t)
	e, _ := newPublicEngine(t, backend.URL)
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := e.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	status := e.Status()
	if len(status.Listeners) != 1 {
		t.Fatalf("listeners = %d, want 1", len(status.Listeners))
	}
	addr := status.Listeners[0].BoundAddress
	if addr == "" {
		t.Fatal("BoundAddress empty after Start")
	}
	resp, err := http.Get("http://" + addr + "/hello")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer closeBody(t, resp)
	if body := readBody(t, resp); body != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestEngineStartTwice(t *testing.T) {
	backend := okBackend(t)
	e, _ := newPublicEngine(t, backend.URL)
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := e.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	if err := e.Start(); !errors.Is(err, ErrEngineStarted) {
		t.Fatalf("second Start err = %v, want ErrEngineStarted", err)
	}
}

func TestEngineStartBadAddress(t *testing.T) {
	backend := okBackend(t)
	cfg := publicConfig(backend.URL)
	cfg.Listeners = append(cfg.Listeners, ListenerConfig{ID: "bad", Address: "256.256.256.256:1"})
	e, err := New(cfg, Deps{Logger: testLogger()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = e.Start()
	var lerr *ListenerError
	if !errors.As(err, &lerr) {
		t.Fatalf("Start err = %v, want *ListenerError", err)
	}
	if lerr.ID != "bad" {
		t.Fatalf("ListenerError.ID = %q, want bad", lerr.ID)
	}
	// The failed Start must fully roll back so Stop is a no-op and Start can
	// be retried.
	if err := e.Stop(context.Background()); err != nil {
		t.Fatalf("Stop after failed Start: %v", err)
	}
}

func TestEngineServesTLSWithHTTP2(t *testing.T) {
	backend := okBackend(t)
	cert, roots := genTestCert(t)
	cfg := publicConfig(backend.URL)
	e, err := New(cfg, Deps{
		Logger: testLogger(),
		ServerTLS: &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := e.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	status := e.Status()
	if !status.Listeners[0].TLS {
		t.Error("ListenerStatus.TLS = false, want true")
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true,
	}}
	resp, err := client.Get("https://" + status.Listeners[0].BoundAddress + "/hello")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer closeBody(t, resp)
	if body := readBody(t, resp); body != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("proto = %s, want HTTP/2", resp.Proto)
	}
}

func TestEngineTLSListenerH1Only(t *testing.T) {
	backend := okBackend(t)
	cert, roots := genTestCert(t)
	cfg := publicConfig(backend.URL)
	cfg.Listeners[0].Protocols = []string{ProtocolH1}
	e, err := New(cfg, Deps{
		Logger: testLogger(),
		ServerTLS: &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := e.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := e.Stop(context.Background()); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2: true,
	}}
	resp, err := client.Get("https://" + e.Status().Listeners[0].BoundAddress + "/hello")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer closeBody(t, resp)
	if body := readBody(t, resp); body != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
	if resp.ProtoMajor != 1 {
		t.Fatalf("proto = %s, want HTTP/1.1 on an h1-only listener", resp.Proto)
	}
}

// TestListener_RefusesTLS12 checks that no TLS listener serves a version below
// 1.3, whatever the host's own configuration allows.
func TestListener_RefusesTLS12(t *testing.T) {
	backend := okBackend(t)
	cert, roots := genTestCert(t)
	older := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	tests := []struct {
		name      string
		serverTLS *tls.Config
	}{
		{"lowest version 1.2", older},
		{"no lowest version", &tls.Config{Certificates: []tls.Certificate{cert}}},
		{"configuration chosen for each client", &tls.Config{
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return older, nil },
		}},
		{"no configuration chosen for a client", &tls.Config{
			Certificates:       []tls.Certificate{cert},
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return nil, nil },
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, err := New(publicConfig(backend.URL), Deps{Logger: testLogger(), ServerTLS: tt.serverTLS})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := e.Start(); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() {
				if err := e.Stop(context.Background()); err != nil {
					t.Errorf("Stop: %v", err)
				}
			})
			addr := e.Status().Listeners[0].BoundAddress
			conn, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12})
			if err == nil {
				_ = conn.Close()
				t.Error("a TLS 1.2 client completed the handshake")
			}
			conn, err = tls.Dial("tcp", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13})
			if err != nil {
				t.Fatalf("TLS 1.3 client: %v", err)
			}
			if err := conn.Close(); err != nil {
				t.Errorf("close: %v", err)
			}
		})
	}
}

// TestListener_ConfigForClientBelowTLS13 checks that a configuration chosen for
// one client is refused in the handshake when it cannot serve TLS 1.3, and that
// the host's own error is kept.
func TestListener_ConfigForClientBelowTLS13(t *testing.T) {
	chosen := errors.New("no configuration for this client")
	tests := []struct {
		name string
		cfg  *tls.Config
		err  error
		want error
	}{
		{"highest version 1.2", &tls.Config{MaxVersion: tls.VersionTLS12}, nil, ErrTLSVersionTooLow},
		{"host's error", nil, chosen, chosen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := listenerTLS(&tls.Config{
				GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return tt.cfg, tt.err },
			})
			if _, err := c.GetConfigForClient(&tls.ClientHelloInfo{}); !errors.Is(err, tt.want) {
				t.Fatalf("GetConfigForClient = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestNew_RefusesServerTLSBelowTLS13 checks that a configuration that could
// complete no handshake is refused before a listener is bound.
func TestNew_RefusesServerTLSBelowTLS13(t *testing.T) {
	backend := okBackend(t)
	_, err := New(publicConfig(backend.URL), Deps{Logger: testLogger(), ServerTLS: &tls.Config{MaxVersion: tls.VersionTLS12}})
	if !errors.Is(err, ErrTLSVersionTooLow) {
		t.Fatalf("New = %v, want ErrTLSVersionTooLow", err)
	}
}

func TestEngineStopNotStarted(t *testing.T) {
	backend := okBackend(t)
	e, _ := newPublicEngine(t, backend.URL)
	if err := e.Stop(context.Background()); err != nil {
		t.Fatalf("Stop on unstarted engine = %v, want nil", err)
	}
}

func TestServerProtocols(t *testing.T) {
	tests := []struct {
		name   string
		in     []string
		wantH1 bool
		wantH2 bool
	}{
		{"empty enables both", nil, true, true},
		{"h1 only", []string{ProtocolH1}, true, false},
		{"h2 only", []string{ProtocolH2}, false, true},
		{"both explicit", []string{ProtocolH1, ProtocolH2}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := serverProtocols(tt.in)
			if p.HTTP1() != tt.wantH1 {
				t.Errorf("HTTP1() = %v, want %v", p.HTTP1(), tt.wantH1)
			}
			if p.HTTP2() != tt.wantH2 {
				t.Errorf("HTTP2() = %v, want %v", p.HTTP2(), tt.wantH2)
			}
		})
	}
}
