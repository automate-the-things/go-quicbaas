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
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// plaintextCredentialCases sets each credential header the guard knows,
// one per case (issue #3200).
var plaintextCredentialCases = map[string][]Option{
	"Authorization":             {WithAuthToken("tok-3200")},
	"Proxy-Authorization":       {WithHeader("Proxy-Authorization", "Basic cHJveHk6c2VjcmV0")},
	"Cookie":                    {WithHeader("Cookie", "session=s3cret-3200")},
	"X-QuicBaaS-BasicAuth-User": {WithHeader("X-QuicBaaS-BasicAuth-User", "alice")},
	"X-QuicBaaS-BasicAuth-Pass": {WithHeader("X-QuicBaaS-BasicAuth-Pass", "s3cret-3200")},
}

func TestPlaintextCredential_RefusedByDefault(t *testing.T) {
	for name, opts := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			plain := httptest.NewServer(rec)
			t.Cleanup(plain.Close)
			for trName, tr := range credHeaderTransports(t, plain, opts...) {
				t.Run(trName, func(t *testing.T) {
					err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil)
					checkRefusal(t, err, ErrPlaintextBearer)
					if !strings.Contains(err.Error(), "/v1/unmarked") {
						t.Errorf("refusal does not name the URL: %v", err)
					}
				})
			}
			if n := rec.hits.Load(); n != 0 {
				t.Fatalf("plaintext server received %d requests, want 0", n)
			}
		})
	}
}

func TestPlaintextCredential_AllowedWithFlag(t *testing.T) {
	for name, opts := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			plain := httptest.NewServer(rec)
			t.Cleanup(plain.Close)
			opts := append([]Option{WithInsecurePlaintextCredentials()}, opts...)
			for trName, tr := range credHeaderTransports(t, plain, opts...) {
				t.Run(trName, func(t *testing.T) {
					before := rec.hits.Load()
					if err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil); err != nil {
						t.Fatalf("request with flag: %v", err)
					}
					if n := rec.hits.Load() - before; n != 1 {
						t.Errorf("server got %d requests, want 1", n)
					}
				})
			}
		})
	}
}

func TestPlaintextCredential_HTTPSUnaffected(t *testing.T) {
	for name, opts := range plaintextCredentialCases {
		t.Run(name, func(t *testing.T) {
			rec := &credHeaderRecorder{}
			srv := httptest.NewTLSServer(rec)
			t.Cleanup(srv.Close)
			for trName, tr := range credHeaderTransports(t, srv, opts...) {
				t.Run(trName, func(t *testing.T) {
					before := rec.hits.Load()
					if err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil); err != nil {
						t.Fatalf("https request: %v", err)
					}
					if n := rec.hits.Load() - before; n != 1 {
						t.Errorf("server got %d requests, want 1", n)
					}
				})
			}
		})
	}
}

func TestPlaintextCredential_NoCredentialUnaffected(t *testing.T) {
	rec := &credHeaderRecorder{}
	plain := httptest.NewServer(rec)
	t.Cleanup(plain.Close)
	for trName, tr := range credHeaderTransports(t, plain, WithHeader("X-Request-Tag", "3200")) {
		t.Run(trName, func(t *testing.T) {
			before := rec.hits.Load()
			if err := tr.doJSONRequest(context.Background(), http.MethodGet, "/v1/unmarked", nil, nil); err != nil {
				t.Fatalf("request without credentials: %v", err)
			}
			if n := rec.hits.Load() - before; n != 1 {
				t.Errorf("server got %d requests, want 1", n)
			}
		})
	}
}

// The flag never relaxes the barrier-secret rule or the tenant barrier
// verbs' plaintext refusal.
func TestPlaintextCredential_FlagKeepsSecretAndTenantRefusals(t *testing.T) {
	rec := &credHeaderRecorder{}
	plain := httptest.NewServer(rec)
	t.Cleanup(plain.Close)
	for trName, tr := range credHeaderTransports(t, plain, WithInsecurePlaintextCredentials(), WithAuthToken("tok-3200")) {
		t.Run(trName+"/barrier-secret", func(t *testing.T) {
			err := tr.doJSONRequest(withSecretHop(context.Background(), "BarrierUnseal"), http.MethodPost, "/v1/barrier/unseal", nil, nil)
			if err == nil || !strings.Contains(err.Error(), "barrier secret") {
				t.Fatalf("err = %v, want the barrier-secret refusal", err)
			}
			if got := errors.Code(err); got != errors.CodeForbidden {
				t.Errorf("code = %v, want CodeForbidden", got)
			}
		})
		t.Run(trName+"/tenant-barrier-verb", func(t *testing.T) {
			err := tenantStatus(tr)
			if !stderrors.Is(err, ErrPlaintextBearer) {
				t.Fatalf("err = %v, want ErrPlaintextBearer", err)
			}
		})
	}
	if n := rec.hits.Load(); n != 0 {
		t.Fatalf("plaintext server received %d requests, want 0", n)
	}
}
