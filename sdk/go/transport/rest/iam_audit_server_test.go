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
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	serveriam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
)

// auditStore is an audit logger that holds events and keeps each filter it
// is asked for.
type auditStore struct {
	serveriam.AuditLogger
	events  []*serveriam.AuditEvent
	filters []*serveriam.AuditFilter
}

func (s *auditStore) Query(_ context.Context, f *serveriam.AuditFilter) ([]*serveriam.AuditEvent, int, error) {
	s.filters = append(s.filters, f)
	return s.events, len(s.events), nil
}

func (s *auditStore) GetEvent(_ context.Context, _, eventID string) (*serveriam.AuditEvent, error) {
	for _, e := range s.events {
		if e.ID == eventID {
			return e, nil
		}
	}
	return nil, serveriam.ErrAuditEventNotFound
}

type auditStoreService struct {
	*testutil.MockQuicBaaS
	store *auditStore
}

func (s *auditStoreService) GetAuditLogger(context.Context) (serveriam.AuditLogger, error) {
	return s.store, nil
}

// serveAuditStore serves the server's own audit routes over store.
func serveAuditStore(t *testing.T, store *auditStore) *httptest.Server {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json"})
	require.NoError(t, err)
	api, err := restapi.NewServer(&auditStoreService{MockQuicBaaS: testutil.NewMockQuicBaaS(), store: store}, nil, log)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, api.Shutdown(context.Background())) })

	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(tenantctx.WithTenant(r.Context(), auditTestTenant)))
		})
	})
	restapi.RegisterAuditRoutes(router, restapi.NewIAMHandler(restapi.IAMHandlerDependencies{Server: api}))
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

// The server reads back the filter the client was given.
func TestAuditFilterReadByServer(t *testing.T) {
	store := &auditStore{}
	client := iam.NewAuditClient(newTestTransport(t, serveAuditStore(t, store)))
	at := time.Date(2026, 3, 4, 5, 6, 7, 89000000, time.UTC)
	denied := iam.AuditOutcomeDenied

	_, err := client.Query(context.Background(), &iam.AuditFilter{TenantID: auditTestTenant})
	require.NoError(t, err)
	_, err = client.Query(context.Background(), &iam.AuditFilter{
		TenantID: auditTestTenant, ActorID: "a+b&c=d #e", ResourceID: "r%1",
		EventType: iam.AuditEventTypeSession, Outcome: &denied,
		StartTime: at, EndTime: at.Add(time.Hour), Limit: 7, Offset: 9,
	})
	require.NoError(t, err)

	end := at.Add(time.Hour)
	assert.Equal(t, []*serveriam.AuditFilter{
		{TenantID: auditTestTenant, Limit: 100},
		{
			TenantID: auditTestTenant, ActorID: "a+b&c=d #e", ResourceID: "r%1",
			EventTypes: []serveriam.AuditEventType{serveriam.AuditEventSessionEvent},
			Outcomes:   []serveriam.AuditOutcome{serveriam.AuditOutcomeDenied},
			StartTime:  &at, EndTime: &end, Limit: 7, Offset: 9,
		},
	}, store.filters)
}

func TestAuditEventReturnedAsStoredByServer(t *testing.T) {
	checkAuditEventReturnedAsStored(t, func(t *testing.T, events ...*serveriam.AuditEvent) *httptest.Server {
		return serveAuditStore(t, &auditStore{events: events})
	})
}
