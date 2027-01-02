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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const auditPageJSON = `{"events":[{"actor":"alice","tenant_id":"t1","client_ip":"10.0.0.1","request_id":"r1","prev_hash":"h0","attributes":{"k":"v"}}],"next":"c2","total":1}`

func TestQRDBAuditClient_QueryAudit_MethodPathQueryAndBearer(t *testing.T) {
	var (
		mu                          sync.Mutex
		hits                        int
		method, path, query, bearer string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
		bearer = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(auditPageJSON))
	}))
	t.Cleanup(srv.Close)

	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, WithAuthToken("tok-audit"), WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	page, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{Actor: "alice", TenantID: "t1", Limit: 5})
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("requests reaching the server: got %d, want 1", hits)
	}
	if method != http.MethodGet {
		t.Errorf("method: got %s, want GET", method)
	}
	if path != "/v1/audit/events" {
		t.Errorf("path: got %s, want /v1/audit/events", path)
	}
	if want := "actor=alice&limit=5&tenant_id=t1"; query != want {
		t.Errorf("query: got %q, want %q", query, want)
	}
	if want := "Bearer tok-audit"; bearer != want {
		t.Errorf("Authorization: got %q, want %q", bearer, want)
	}

	want := &qrdbtransport.AuditPage{
		Events: []qrdbtransport.AuditEvent{{
			Actor:      "alice",
			TenantID:   "t1",
			ClientIP:   "10.0.0.1",
			RequestID:  "r1",
			PrevHash:   "h0",
			Attributes: map[string]any{"k": "v"},
		}},
		Next:  "c2",
		Total: 1,
	}
	if !reflect.DeepEqual(page, want) {
		t.Errorf("page:\n got %+v\nwant %+v", page, want)
	}
}

// TestQRDBAuditClient_QueryAudit_BoundsKeepFractionalSeconds: From and To
// reach go-qrdb with their fractional seconds, so a sub-second range is
// neither widened nor narrowed.
func TestQRDBAuditClient_QueryAudit_BoundsKeepFractionalSeconds(t *testing.T) {
	cases := []struct {
		name             string
		from, to         time.Time
		wantFrom, wantTo string
	}{
		{
			name:     "fractional",
			from:     time.Date(2026, 1, 2, 11, 59, 59, 100_000_000, time.UTC),
			to:       time.Date(2026, 1, 2, 13, 0, 0, 900_000_000, time.FixedZone("UTC+1", 3600)),
			wantFrom: "2026-01-02T11:59:59.1Z",
			wantTo:   "2026-01-02T12:00:00.9Z",
		},
		{
			name:     "whole second unchanged",
			from:     time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
			wantFrom: "2026-01-02T12:00:00Z",
			wantTo:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu       sync.Mutex
				from, to string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				from, to = r.URL.Query().Get("from"), r.URL.Query().Get("to")
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(auditPageJSON))
			}))
			t.Cleanup(srv.Close)

			tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0}, WithAuthToken("tok-audit"), WithInsecurePlaintextCredentials())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() { _ = tr.Close() })

			if _, err := tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{From: tc.from, To: tc.to}); err != nil {
				t.Fatalf("QueryAudit: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if from != tc.wantFrom {
				t.Errorf("from: got %q, want %q", from, tc.wantFrom)
			}
			if to != tc.wantTo {
				t.Errorf("to: got %q, want %q", to, tc.wantTo)
			}
			for _, b := range []struct {
				name string
				got  string
				want time.Time
			}{{"from", from, tc.from}, {"to", to, tc.to}} {
				if b.got == "" {
					continue
				}
				ts, err := time.Parse(time.RFC3339, b.got)
				if err != nil {
					t.Errorf("%s: server parse of %q: %v", b.name, b.got, err)
					continue
				}
				if !ts.Equal(b.want) {
					t.Errorf("%s: server reads %s, want %s", b.name, ts.Format(time.RFC3339Nano), b.want.UTC().Format(time.RFC3339Nano))
				}
			}
		})
	}
}

func TestQRDBAuditClient_EmitAudit_NotImplemented(t *testing.T) {
	tr, err := New(&transport.Config{Address: "http://127.0.0.1:1", MaxRetries: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	err = tr.QRDBAudit().EmitAudit(context.Background(), qrdbtransport.AuditEvent{Actor: "a"})
	var ni *qrdbtransport.NotImplementedError
	if !errors.As(err, &ni) {
		t.Fatalf("EmitAudit: got %v, want *NotImplementedError", err)
	}
}

// queryAuditBody runs QueryAudit against a server that answers body.
func queryAuditBody(t *testing.T, body string) (*qrdbtransport.AuditPage, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	return tr.QRDBAudit().QueryAudit(context.Background(), qrdbtransport.AuditFilter{})
}

// TestQRDBAuditClient_QueryAudit_NullBodyIsAnError: a null body is not an
// empty page; it must not read as "no audit events".
func TestQRDBAuditClient_QueryAudit_NullBodyIsAnError(t *testing.T) {
	page, err := queryAuditBody(t, `null`)
	if err == nil {
		t.Fatalf("QueryAudit: got page %+v and no error, want an error", page)
	}
	if page != nil {
		t.Errorf("page: got %+v, want nil", page)
	}
}

func TestQRDBAuditClient_QueryAudit_EmptyEventsIsAnEmptyPage(t *testing.T) {
	page, err := queryAuditBody(t, `{"events":[]}`)
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if page == nil || len(page.Events) != 0 {
		t.Fatalf("page: got %+v, want an empty page", page)
	}
}

// TestQRDBAuditClient_QueryAudit_LargeIntegerAttributeIsExact: an integer
// above 2^53 survives the decode without float64 rounding.
func TestQRDBAuditClient_QueryAudit_LargeIntegerAttributeIsExact(t *testing.T) {
	page, err := queryAuditBody(t, `{"events":[{"actor":"alice","attributes":{"seq":9007199254740993}}],"total":1}`)
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(page.Events) != 1 {
		t.Fatalf("events: got %d, want 1", len(page.Events))
	}
	got := page.Events[0].Attributes["seq"]
	if s := fmt.Sprint(got); s != "9007199254740993" {
		t.Errorf("seq: got %T %s, want 9007199254740993 exactly", got, s)
	}
}
