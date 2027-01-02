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
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// kmsBackendSafetyItem is one item in the server's safety check and report
// replies (pkg/api/rest SafetyCheckItemResponse).
const kmsBackendSafetyItem = `{"id":"k1","type":"key","operation_count":90,"bytes_processed":1024,` +
	`"usage_percent":90,"max_operations":100,"max_bytes":4096}`

// TestKMSBackendSafetyRoutes pins the REST mapping of the CLI's kms backend
// and safety verbs: quicbaas.Backend Status/Test and quicbaas.Safety
// Check/Report reach the server's /api/v1/kms routes and decode into the
// typed service replies the CLI asserts.
func TestKMSBackendSafetyRoutes(t *testing.T) {
	var gotMethod, gotURI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotURI = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/kms/backend/status":
			_, _ = w.Write([]byte(`{"backend_type":"xkms","status":"healthy","capabilities":{"export":true},"timestamp":1700000000}`))
		case "/api/v1/kms/backend/test":
			_, _ = w.Write([]byte(`{"success":true,"duration_ns":1500,"message":"ok","timestamp":1700000000}`))
		case "/api/v1/kms/safety/check":
			_, _ = w.Write([]byte(`{"items":[` + kmsBackendSafetyItem + `],"threshold_percent":80,` +
				`"total_keys_checked":3,"total_deks_checked":2,"timestamp":1700000000}`))
		case "/api/v1/kms/safety/report":
			_, _ = w.Write([]byte(`{"items":[` + kmsBackendSafetyItem + `],"total_operations":90,` +
				`"total_bytes_processed":1024,"server_config":{"enforce":true,"max_operations":100,` +
				`"max_bytes":4096,"warning_percent":80,"auto_rotate_percent":95},"timestamp":1700000000}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	defer server.Close()

	tr := newTestTransport(t, server)
	ctx := context.Background()
	wantTS := time.Unix(1700000000, 0).UTC()

	tests := []struct {
		name       string
		service    string
		method     string
		req        interface{}
		wantMethod string
		wantURI    string
		check      func(t *testing.T, resp interface{})
	}{
		{
			name: "BackendStatus", service: "quicbaas.Backend", method: "Status",
			wantMethod: http.MethodGet, wantURI: "/api/v1/kms/backend/status",
			check: func(t *testing.T, resp interface{}) {
				r, ok := resp.(*service.BackendStatusResponse)
				if !ok || r.BackendType != "xkms" || r.Status != "healthy" || !r.Capabilities["export"] ||
					!r.Timestamp.Equal(wantTS) {
					t.Fatalf("unexpected response %#v", resp)
				}
			},
		},
		{
			name: "BackendTest", service: "quicbaas.Backend", method: "Test",
			wantMethod: http.MethodPost, wantURI: "/api/v1/kms/backend/test",
			check: func(t *testing.T, resp interface{}) {
				r, ok := resp.(*service.BackendTestResponse)
				if !ok || !r.Success || r.Duration != 1500*time.Nanosecond || r.Message != "ok" ||
					!r.Timestamp.Equal(wantTS) {
					t.Fatalf("unexpected response %#v", resp)
				}
			},
		},
		{
			name: "SafetyCheck", service: "quicbaas.Safety", method: "Check",
			req:        &service.SafetyCheckRequest{ThresholdPercent: 80},
			wantMethod: http.MethodGet, wantURI: "/api/v1/kms/safety/check?threshold_percent=80",
			check: func(t *testing.T, resp interface{}) {
				r, ok := resp.(*service.SafetyCheckResponse)
				if !ok || len(r.Items) != 1 || r.ThresholdPercent != 80 || r.TotalKeysChecked != 3 ||
					r.TotalDEKsChecked != 2 || !r.Timestamp.Equal(wantTS) {
					t.Fatalf("unexpected response %#v", resp)
				}
				it := r.Items[0]
				if it.ID != "k1" || it.Type != "key" || it.OperationCount != 90 || it.BytesProcessed != 1024 ||
					it.UsagePercent != 90 || it.MaxOperations != 100 || it.MaxBytes != 4096 {
					t.Fatalf("unexpected item %#v", it)
				}
			},
		},
		{
			name: "SafetyCheckNoRequest", service: "quicbaas.Safety", method: "Check",
			wantMethod: http.MethodGet, wantURI: "/api/v1/kms/safety/check",
			check: func(t *testing.T, resp interface{}) {
				if _, ok := resp.(*service.SafetyCheckResponse); !ok {
					t.Fatalf("unexpected response %#v", resp)
				}
			},
		},
		{
			name: "SafetyReport", service: "quicbaas.Safety", method: "Report",
			req:        &service.SafetyReportRequest{IncludeDetails: true},
			wantMethod: http.MethodGet, wantURI: "/api/v1/kms/safety/report?include_details=true",
			check: func(t *testing.T, resp interface{}) {
				r, ok := resp.(*service.SafetyReportResponse)
				if !ok || len(r.Items) != 1 || r.TotalOperations != 90 || r.TotalBytesProcessed != 1024 ||
					!r.Timestamp.Equal(wantTS) {
					t.Fatalf("unexpected response %#v", resp)
				}
				want := service.AEADServerConfig{Enforce: true, MaxOperations: 100, MaxBytes: 4096,
					WarningPercent: 80, AutoRotatePercent: 95}
				if r.ServerConfig != want {
					t.Fatalf("server config = %#v, want %#v", r.ServerConfig, want)
				}
			},
		},
		{
			name: "SafetyReportNoRequest", service: "quicbaas.Safety", method: "Report",
			wantMethod: http.MethodGet, wantURI: "/api/v1/kms/safety/report",
			check: func(t *testing.T, resp interface{}) {
				if _, ok := resp.(*service.SafetyReportResponse); !ok {
					t.Fatalf("unexpected response %#v", resp)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotMethod, gotURI = "", ""
			resp, err := tr.Request(ctx, tc.service, tc.method, tc.req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotMethod != tc.wantMethod || gotURI != tc.wantURI {
				t.Errorf("got %s %s, want %s %s", gotMethod, gotURI, tc.wantMethod, tc.wantURI)
			}
			tc.check(t, resp)
		})
	}

	t.Run("wrong request type", func(t *testing.T) {
		for _, m := range []string{"Check", "Report"} {
			if _, err := tr.Request(ctx, "quicbaas.Safety", m, "x"); err == nil {
				t.Errorf("%s: expected an error for a wrong request type", m)
			}
		}
	})

	t.Run("unknown method", func(t *testing.T) {
		if _, err := tr.Request(ctx, "quicbaas.Backend", "Nope", nil); err == nil {
			t.Error("Backend: expected an error for an unknown method")
		}
		if _, err := tr.Request(ctx, "quicbaas.Safety", "Nope", nil); err == nil {
			t.Error("Safety: expected an error for an unknown method")
		}
	})
}
