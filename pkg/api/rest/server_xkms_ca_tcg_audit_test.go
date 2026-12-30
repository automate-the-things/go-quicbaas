//go:build rest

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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	testca "github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// xkmsCARefusalAuditLog keeps every event it is given; every other
// AuditLogger method is the nil embedded interface and is never called.
type xkmsCARefusalAuditLog struct {
	iam.AuditLogger
	mu     sync.Mutex
	events []*iam.AuditEvent
}

func (l *xkmsCARefusalAuditLog) LogAsync(event *iam.AuditEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event)
}

func (l *xkmsCARefusalAuditLog) Log(_ context.Context, event *iam.AuditEvent) error {
	l.LogAsync(event)
	return nil
}

func (l *xkmsCARefusalAuditLog) recorded() []*iam.AuditEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*iam.AuditEvent(nil), l.events...)
}

// xkmsCAAuditedFacade is a service facade that yields only an audit log;
// every other QuicBaaS method is the nil embedded interface.
type xkmsCAAuditedFacade struct {
	service.QuicBaaS
	log *xkmsCARefusalAuditLog
}

func (f *xkmsCAAuditedFacade) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return f.log, nil
}

// TestXKMSCA_TCGRefusalIsAuditedOnce: an EK or AK request on the REST routes
// (which QUIC serves through the same handlers), refused for its missing
// evidence or for its tenant, leaves exactly one event naming the principal
// and the requested binding: the pre-check records it and the servicer behind
// it never sees the request.
func TestXKMSCA_TCGRefusalIsAuditedOnce(t *testing.T) {
	for _, route := range xkmsCATCGRoutes(t)[:2] {
		for _, tc := range []struct {
			name, bound, requested string
		}{
			{"evidence", tenantctx.SystemTenantID, tenantctx.SystemTenantID},
			{"tenant", "tenant-a", "tenant-a"},
		} {
			t.Run(route.name+"/"+tc.name, func(t *testing.T) {
				log := &xkmsCARefusalAuditLog{}
				s := &Server{config: &Config{SPIFFETrustDomain: "example.test"}, service: &xkmsCAAuditedFacade{log: log}}
				s.SetCertificateAuthority(testca.New(t, "rest-tcg-audit-ca"))

				payload, err := json.Marshal(route.body(tc.requested))
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				r := httptest.NewRequest(http.MethodPost, route.path, bytes.NewReader(payload))
				r = r.WithContext(auth.SubjectIntoContext(tenantctx.WithTenant(r.Context(), tc.bound), interfaces.Subject{
					ID: "operator-9", Username: "operator", UserID: 9, TenantID: tc.bound, Authenticated: true,
				}))
				w := httptest.NewRecorder()
				BodyLimitMiddleware(s.config.MaxBodySize)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					route.handler(s, w, r)
				})).ServeHTTP(w, r)
				if w.Code != http.StatusNotImplemented && w.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want the refusal; body=%s", w.Code, w.Body.String())
				}

				events := log.recorded()
				if len(events) != 1 {
					t.Fatalf("recorded %d events, want exactly 1", len(events))
				}
				event := events[0]
				if event.Action != "certificate.device_identity.refused" || event.Outcome != iam.AuditOutcomeDenied {
					t.Fatalf("event = %s/%s, want the denied device identity refusal", event.Action, event.Outcome)
				}
				if event.Actor == nil || event.Actor.Username != "operator" || event.Actor.UserID != "9" {
					t.Fatalf("actor = %+v, want the calling principal", event.Actor)
				}
				if got := event.Details["requested_tenant"]; got != tc.requested {
					t.Fatalf("requested_tenant = %v, want %q", got, tc.requested)
				}
				if got := event.Details["type"]; got != map[string]string{"EK": service.DeviceIdentityTypeEK, "AK": service.DeviceIdentityTypeAK}[route.name] {
					t.Fatalf("type = %v, want the route's flavor", got)
				}
			})
		}
	}
}
