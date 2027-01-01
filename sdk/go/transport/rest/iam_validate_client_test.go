// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestAppValidateClient_OnlyTheRefusalIsAnAnswer proves the server's 401 for a
// refused client is the answer false, and every other failure, a 401 for the
// caller's own credential above all, stays an error.
func TestAppValidateClient_OnlyTheRefusalIsAnAnswer(t *testing.T) {
	cases := map[string]struct {
		status  int
		body    string
		valid   bool
		wantErr func(error) bool
	}{
		"valid":            {status: http.StatusOK, body: `{"valid":true}`, valid: true},
		"refused":          {status: http.StatusUnauthorized, body: `{"error":"unauthorized","error_description":"invalid client credentials"}`},
		"caller not known": {status: http.StatusUnauthorized, body: `{"error":"unauthorized","error_description":"invalid token"}`, wantErr: errors.IsUnauthorized},
		"caller forbidden": {status: http.StatusForbidden, body: `{"error":"forbidden","error_description":"invalid client credentials"}`, wantErr: errors.IsForbidden},
		"server down":      {status: http.StatusServiceUnavailable, body: `{"error":"unavailable"}`, wantErr: errors.IsServerError},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/iam/validate-client" {
					t.Errorf("called %s %s", r.Method, r.URL.Path)
				}
				var sent map[string]string
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Errorf("decode body: %v", err)
				}
				if sent["client_id"] != "c1" || sent["client_secret"] != "s1" {
					t.Errorf("sent %v", sent)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if _, err := w.Write([]byte(tc.body)); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer srv.Close()
			tr, err := New(&transport.Config{Address: srv.URL, Timeout: 5 * time.Second})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer func() {
				if err := tr.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
			}()

			valid, err := iam.NewAppClient(tr).ValidateClient(context.Background(), "c1", "s1")
			if valid != tc.valid {
				t.Errorf("valid = %v, want %v", valid, tc.valid)
			}
			if tc.wantErr == nil && err != nil {
				t.Errorf("error = %v, want none", err)
			}
			if tc.wantErr != nil && (err == nil || !tc.wantErr(err)) {
				t.Errorf("error = %v is not the expected one", err)
			}
		})
	}
}
