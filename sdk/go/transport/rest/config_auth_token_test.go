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

package rest

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// authRecorder records the Authorization header of every non-health request.
type authRecorder struct {
	mu   sync.Mutex
	got  []string
	seen []bool
}

func (rec *authRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/health" {
		rec.mu.Lock()
		_, ok := r.Header["Authorization"]
		rec.got = append(rec.got, r.Header.Get("Authorization"))
		rec.seen = append(rec.seen, ok)
		rec.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{}`))
}

func (rec *authRecorder) snapshot() ([]string, []bool) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.got...), append([]bool(nil), rec.seen...)
}

// configTokenTransports builds, for srv, a transport with its own client and
// one with a caller-supplied client, both with token in Config.AuthToken.
func configTokenTransports(t *testing.T, srv *httptest.Server, token string, opts ...Option) map[string]*Transport {
	t.Helper()
	cfg := &transport.Config{Address: srv.URL, MaxRetries: 0, AuthToken: token}
	suppliedCfg := &transport.Config{Address: srv.URL, MaxRetries: 0, AuthToken: token}
	client := &http.Client{Timeout: 5 * time.Second}
	if srv.TLS != nil {
		tlsCfg := trustServer(srv)
		cfg.TLSConfig = tlsCfg
		client.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	built, err := New(cfg, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	supplied, err := New(suppliedCfg, append([]Option{WithHTTPClient(client)}, opts...)...)
	if err != nil {
		t.Fatalf("New WithHTTPClient: %v", err)
	}
	t.Cleanup(func() { _ = built.Close(); _ = supplied.Close() })
	return map[string]*Transport{"built": built, "supplied": supplied}
}

func iamBatchCall(tr *Transport) error {
	_, err := tr.iamHandler.doRequest(context.Background(), http.MethodPost, "/api/v1/iam/check/batch", map[string]any{"items": []any{}})
	return err
}

func jsonCall(tr *Transport) error {
	var out map[string]any
	return tr.doJSONRequest(context.Background(), http.MethodPost, "/api/v1/kv/get", map[string]any{"key": "k"}, &out)
}

func TestConfigAuthToken_SentOnEveryRequest(t *testing.T) {
	for _, name := range []string{"built", "supplied"} {
		t.Run(name, func(t *testing.T) {
			rec := &authRecorder{}
			srv := httptest.NewTLSServer(rec)
			defer srv.Close()
			tr := configTokenTransports(t, srv, "cfg-tok-2745")[name]
			if err := iamBatchCall(tr); err != nil {
				t.Fatalf("iam doRequest: %v", err)
			}
			if err := jsonCall(tr); err != nil {
				t.Fatalf("doJSONRequest: %v", err)
			}
			got, _ := rec.snapshot()
			if len(got) != 2 {
				t.Fatalf("requests = %d, want 2", len(got))
			}
			for i, h := range got {
				if h != "Bearer cfg-tok-2745" {
					t.Errorf("request %d Authorization = %q, want %q", i, h, "Bearer cfg-tok-2745")
				}
			}
		})
	}
}

func TestConfigAuthToken_OptionWins(t *testing.T) {
	cases := map[string]struct {
		opt  Option
		want string
	}{
		"WithAuthToken":             {WithAuthToken("opt-tok"), "Bearer opt-tok"},
		"WithHeader(Authorization)": {WithHeader("Authorization", "Bearer hdr-tok"), "Bearer hdr-tok"},
		"WithHeader(authorization)": {WithHeader("authorization", "Bearer low-tok"), "Bearer low-tok"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := &authRecorder{}
			srv := httptest.NewTLSServer(rec)
			defer srv.Close()
			trs := configTokenTransports(t, srv, "cfg-tok", tc.opt)
			for _, tr := range trs {
				if err := iamBatchCall(tr); err != nil {
					t.Fatalf("iam doRequest: %v", err)
				}
			}
			got, _ := rec.snapshot()
			if len(got) != len(trs) {
				t.Fatalf("requests = %d, want %d", len(got), len(trs))
			}
			for i, h := range got {
				if h != tc.want {
					t.Errorf("request %d Authorization = %q, want %q", i, h, tc.want)
				}
			}
		})
	}
}

func TestConfigAuthToken_EmptySendsNoHeader(t *testing.T) {
	rec := &authRecorder{}
	srv := httptest.NewTLSServer(rec)
	defer srv.Close()
	for _, tr := range configTokenTransports(t, srv, "") {
		if err := iamBatchCall(tr); err != nil {
			t.Fatalf("iam doRequest: %v", err)
		}
	}
	got, seen := rec.snapshot()
	if len(got) != 2 {
		t.Fatalf("requests = %d, want 2", len(got))
	}
	for i := range seen {
		if seen[i] {
			t.Errorf("request %d carried Authorization %q, want none", i, got[i])
		}
	}
}

func TestConfigAuthToken_RefusedOverPlaintext(t *testing.T) {
	for _, name := range []string{"built", "supplied"} {
		t.Run(name, func(t *testing.T) {
			rec := &authRecorder{}
			srv := httptest.NewServer(rec)
			defer srv.Close()
			tr := configTokenTransports(t, srv, "cfg-tok-2745")[name]
			// The IAM handler wraps the refusal with its own code, so only
			// the sentinel is checked here.
			if err := iamBatchCall(tr); !stderrors.Is(err, ErrPlaintextBearer) {
				t.Fatalf("err = %v, want %v", err, ErrPlaintextBearer)
			}
			if got, _ := rec.snapshot(); len(got) != 0 {
				t.Errorf("server received %d requests, want 0", len(got))
			}
		})
	}
}
