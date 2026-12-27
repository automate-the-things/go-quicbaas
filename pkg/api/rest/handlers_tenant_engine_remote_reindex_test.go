//go:build rest && rag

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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// notFoundErr is the service error every failing fake returns: the handlers
// answer it with 404.
func notFoundErr() error {
	return service.NewError(dberrors.ErrNotFound, "test", "not found")
}

// withURLParams binds chi URL parameters on a request.
func withURLParams(req *http.Request, kv ...string) *http.Request {
	rctx := chi.NewRouteContext()
	for i := 0; i+1 < len(kv); i += 2 {
		rctx.URLParams.Add(kv[i], kv[i+1])
	}
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// =============================================================================
// UpdateTenantEngineQuotas and UpdateTenantEngineEntitlements
// =============================================================================

// engineTenantManager records the tenant ID and value each engine update gets.
type engineTenantManager struct {
	iam.TenantManager
	err          error
	calls        int
	tenantID     string
	quotas       qrdbsdk.Quotas
	entitlements qrdbsdk.Entitlements
}

func (m *engineTenantManager) UpdateEngineQuotas(_ context.Context, id string, quotas qrdbsdk.Quotas) error {
	m.calls++
	m.tenantID = id
	m.quotas = quotas
	return m.err
}

func (m *engineTenantManager) UpdateEngineEntitlements(_ context.Context, id string, entitlements qrdbsdk.Entitlements) error {
	m.calls++
	m.tenantID = id
	m.entitlements = entitlements
	return m.err
}

// engineTenantService returns mgr (which may be a nil interface) and err from
// GetTenantManager.
type engineTenantService struct {
	*testutil.MockQuicBaaS
	mgr TenantManager
	err error
}

func (s *engineTenantService) GetTenantManager(context.Context) (TenantManager, error) {
	return s.mgr, s.err
}

func newEngineTenantHandler(t *testing.T, svc service.QuicBaaS) *IAMHandler {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	cfg := DefaultConfig()
	cfg.Address = ":0"
	server, err := NewServer(svc, cfg, log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return &IAMHandler{server: server}
}

func TestUpdateTenantEngineQuotasAndEntitlements(t *testing.T) {
	quotas := qrdbsdk.Quotas{MaxDatabases: 7, MaxRaftGroups: 3}
	entitlements := qrdbsdk.Entitlements{AllowDedicatedRaft: true, AllowedIsolationModes: []string{"raft"}}

	endpoints := []struct {
		name string
		path string
		call func(h *IAMHandler, w http.ResponseWriter, r *http.Request)
		sent any
		got  func(m *engineTenantManager) any
	}{
		{
			name: "quotas",
			path: "/api/v1/tenants/acme/engine/quotas",
			call: func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.UpdateTenantEngineQuotas(w, r) },
			sent: quotas,
			got:  func(m *engineTenantManager) any { return m.quotas },
		},
		{
			name: "entitlements",
			path: "/api/v1/tenants/acme/engine/entitlements",
			call: func(h *IAMHandler, w http.ResponseWriter, r *http.Request) { h.UpdateTenantEngineEntitlements(w, r) },
			sent: entitlements,
			got:  func(m *engineTenantManager) any { return m.entitlements },
		},
	}

	for _, ep := range endpoints {
		valid, err := json.Marshal(ep.sent)
		require.NoError(t, err)

		run := func(t *testing.T, h *IAMHandler, body io.Reader, tenantID string) *httptest.ResponseRecorder {
			t.Helper()
			req := withURLParams(httptest.NewRequest(http.MethodPut, ep.path, body), "tenant_id", tenantID)
			w := httptest.NewRecorder()
			ep.call(h, w, req)
			return w
		}

		t.Run(ep.name+"/refused before the manager", func(t *testing.T) {
			cases := []struct {
				name     string
				tenantID string
				body     io.Reader
				want     string
			}{
				{"no tenant id", "", bytes.NewReader(valid), "tenant ID is required"},
				{"body read error", "acme", &errorReader{}, "failed to read request body"},
				{"bad json", "acme", strings.NewReader("{not json"), "invalid JSON body"},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					mgr := &engineTenantManager{}
					h := newEngineTenantHandler(t, &engineTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr})
					w := run(t, h, tc.body, tc.tenantID)
					assert.Equal(t, http.StatusBadRequest, w.Code)
					assert.Contains(t, w.Body.String(), tc.want)
					assert.Zero(t, mgr.calls, "the manager must not be called")
				})
			}
		})

		t.Run(ep.name+"/service without a tenant manager", func(t *testing.T) {
			h, _, cleanup := setupIAMHandler(t)
			defer cleanup()
			w := run(t, h, bytes.NewReader(valid), "acme")
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Contains(t, w.Body.String(), "tenant manager not available")
		})

		t.Run(ep.name+"/GetTenantManager error", func(t *testing.T) {
			h := newEngineTenantHandler(t, &engineTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS(), err: notFoundErr()})
			w := run(t, h, bytes.NewReader(valid), "acme")
			assert.Equal(t, http.StatusNotFound, w.Code)
		})

		t.Run(ep.name+"/nil tenant manager", func(t *testing.T) {
			h := newEngineTenantHandler(t, &engineTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS()})
			w := run(t, h, bytes.NewReader(valid), "acme")
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Contains(t, w.Body.String(), "tenant manager not initialized")
		})

		t.Run(ep.name+"/update error", func(t *testing.T) {
			mgr := &engineTenantManager{err: notFoundErr()}
			h := newEngineTenantHandler(t, &engineTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr})
			w := run(t, h, bytes.NewReader(valid), "acme")
			assert.Equal(t, http.StatusNotFound, w.Code)
			assert.Equal(t, 1, mgr.calls)
		})

		t.Run(ep.name+"/success", func(t *testing.T) {
			mgr := &engineTenantManager{}
			h := newEngineTenantHandler(t, &engineTenantService{MockQuicBaaS: testutil.NewMockQuicBaaS(), mgr: mgr})
			w := run(t, h, bytes.NewReader(valid), "acme")
			assert.Equal(t, http.StatusNoContent, w.Code)
			assert.Empty(t, w.Body.String())
			assert.Equal(t, 1, mgr.calls)
			assert.Equal(t, "acme", mgr.tenantID)
			assert.Equal(t, ep.sent, ep.got(mgr))
		})
	}
}

// =============================================================================
// HandleListRemoteRuns and HandleCompleteRemoteRun
// =============================================================================

// remoteRunScheduler is a scheduler that serves remote runs and records each
// request it gets.
type remoteRunScheduler struct {
	*MockSchedulerService
	err          error
	listReqs     []*service.ListRemoteRunsRequest
	completeReqs []*service.CompleteRemoteRunRequest
	runs         []*scheduler.RemoteRun
}

func (s *remoteRunScheduler) ListRemoteRuns(_ context.Context, req *service.ListRemoteRunsRequest) (*service.ListRemoteRunsResponse, error) {
	s.listReqs = append(s.listReqs, req)
	if s.err != nil {
		return nil, s.err
	}
	return &service.ListRemoteRunsResponse{Runs: s.runs}, nil
}

func (s *remoteRunScheduler) CompleteRemoteRun(_ context.Context, req *service.CompleteRemoteRunRequest) (*service.CompleteRemoteRunResponse, error) {
	s.completeReqs = append(s.completeReqs, req)
	if s.err != nil {
		return nil, s.err
	}
	return &service.CompleteRemoteRunResponse{JobID: req.Run.JobID}, nil
}

var _ service.RemoteRunService = (*remoteRunScheduler)(nil)

// remoteRunQuicBaaS serves sched as the scheduler.
type remoteRunQuicBaaS struct {
	*testutil.MockQuicBaaS
	sched service.SchedulerService
}

func (m *remoteRunQuicBaaS) Scheduler() service.SchedulerService { return m.sched }

func setupRemoteRunServer(t *testing.T, sched *remoteRunScheduler) *Server {
	t.Helper()
	server, _, cleanup := setupMockServer(t)
	t.Cleanup(cleanup)
	server.service = &remoteRunQuicBaaS{MockQuicBaaS: testutil.NewMockQuicBaaS(), sched: sched}
	return server
}

func TestHandleListRemoteRuns(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService()}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleListRemoteRuns(w, httptest.NewRequest(http.MethodGet, "/api/v1/scheduler/remote-runs?tenant_id=acme", nil))
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "at least one handler is required")
		assert.Empty(t, sched.listReqs)
	})

	t.Run("handlers and tenant reach the service", func(t *testing.T) {
		run := &scheduler.RemoteRun{RemoteRunRef: scheduler.RemoteRunRef{JobID: 42}, Name: "nightly", Handler: "remote:a"}
		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService(), runs: []*scheduler.RemoteRun{run}}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleListRemoteRuns(w, httptest.NewRequest(http.MethodGet,
			"/api/v1/scheduler/remote-runs?handler=remote:a&handler=remote:b&tenant_id=acme", nil))
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, sched.listReqs, 1)
		assert.Equal(t, "acme", sched.listReqs[0].TenantID)
		assert.Equal(t, []string{"remote:a", "remote:b"}, sched.listReqs[0].Handlers)

		var resp service.ListRemoteRunsResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Runs, 1)
		assert.Equal(t, uint64(42), resp.Runs[0].JobID)
		assert.Equal(t, "nightly", resp.Runs[0].Name)
		assert.Equal(t, "remote:a", resp.Runs[0].Handler)
	})

	t.Run("service error", func(t *testing.T) {
		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService(), err: notFoundErr()}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleListRemoteRuns(w, httptest.NewRequest(http.MethodGet, "/api/v1/scheduler/remote-runs?handler=remote:a", nil))
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Len(t, sched.listReqs, 1)
	})
}

func TestHandleCompleteRemoteRun(t *testing.T) {
	const path = "/api/v1/scheduler/remote-runs/complete"

	t.Run("refused before the service", func(t *testing.T) {
		cases := []struct {
			name string
			body io.Reader
			want string
		}{
			{"body read error", &errorReader{}, "failed to read request body"},
			{"bad json", strings.NewReader("{not json"), "invalid JSON body"},
			{"job id 0", strings.NewReader(`{"run":{"job_id":0},"message":"done"}`), "run.job_id is required"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService()}
				server := setupRemoteRunServer(t, sched)
				w := httptest.NewRecorder()
				server.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, path, tc.body))
				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, w.Body.String(), tc.want)
				assert.Empty(t, sched.completeReqs)
			})
		}
	})

	t.Run("service error", func(t *testing.T) {
		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService(), err: notFoundErr()}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"run":{"job_id":9}}`)))
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Len(t, sched.completeReqs, 1)
	})

	t.Run("success", func(t *testing.T) {
		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService()}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, path,
			strings.NewReader(`{"run":{"job_id":9},"message":"done"}`)))
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, sched.completeReqs, 1)
		assert.Equal(t, uint64(9), sched.completeReqs[0].Run.JobID)
		assert.Equal(t, "done", sched.completeReqs[0].Message)

		var resp service.CompleteRemoteRunResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, uint64(9), resp.JobID)
	})

	t.Run("tenant scope comes from the query", func(t *testing.T) {
		body := `{"tenant_id":"other","run":{"job_id":9,"tenant_id":"other"}}`

		sched := &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService()}
		server := setupRemoteRunServer(t, sched)
		w := httptest.NewRecorder()
		server.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, path+"?tenant_id=acme", strings.NewReader(body)))
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, sched.completeReqs, 1)
		assert.Equal(t, "acme", sched.completeReqs[0].TenantID)
		assert.Empty(t, sched.completeReqs[0].Run.TenantID)

		sched = &remoteRunScheduler{MockSchedulerService: NewMockSchedulerService()}
		server = setupRemoteRunServer(t, sched)
		w = httptest.NewRecorder()
		server.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		assert.Equal(t, http.StatusOK, w.Code)
		require.Len(t, sched.completeReqs, 1)
		assert.Empty(t, sched.completeReqs[0].TenantID)
		assert.Empty(t, sched.completeReqs[0].Run.TenantID)
	})
}

func TestRemoteRunHandlers_SchedulerAvailability(t *testing.T) {
	handlers := []struct {
		name string
		call func(s *Server, w http.ResponseWriter)
	}{
		{"list", func(s *Server, w http.ResponseWriter) {
			s.HandleListRemoteRuns(w, httptest.NewRequest(http.MethodGet, "/api/v1/scheduler/remote-runs?handler=remote:a", nil))
		}},
		{"complete", func(s *Server, w http.ResponseWriter) {
			s.HandleCompleteRemoteRun(w, httptest.NewRequest(http.MethodPost, "/api/v1/scheduler/remote-runs/complete",
				strings.NewReader(`{"run":{"job_id":9}}`)))
		}},
	}
	for _, h := range handlers {
		t.Run(h.name+"/nil scheduler", func(t *testing.T) {
			server, cleanup := setupNilSchedulerMockServer(t)
			defer cleanup()
			w := httptest.NewRecorder()
			h.call(server, w)
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Contains(t, w.Body.String(), ErrSchedulerServiceUnavailable.Error())
		})
		t.Run(h.name+"/scheduler without remote runs", func(t *testing.T) {
			server, mockSvc, cleanup := setupSchedulerMockServer(t)
			defer cleanup()
			w := httptest.NewRecorder()
			h.call(server, w)
			assert.Equal(t, http.StatusNotImplemented, w.Code)
			assert.Contains(t, w.Body.String(), errRemoteRunsUnserved.Error())
			mockSvc.schedulerService.AssertExpectations(t)
		})
	}
}

// =============================================================================
// HandleRAGReindexDocument
// =============================================================================

func TestHandleRAGReindexDocument(t *testing.T) {
	const path = "/api/v1/rag/documents/7/reindex"

	newServer := func(t *testing.T, vector service.VectorService, embedding service.EmbeddingService) *Server {
		t.Helper()
		server, mockDB, cleanup := setupMockServer(t)
		t.Cleanup(cleanup)
		mockDB.VectorService = vector
		mockDB.EmbeddingService = embedding
		return server
	}
	reindex := func(server *Server, target string, body io.Reader, id string) *httptest.ResponseRecorder {
		req := withURLParams(httptest.NewRequest(http.MethodPost, target, body), "id", id)
		w := httptest.NewRecorder()
		server.HandleRAGReindexDocument(w, req)
		return w
	}
	stored := func() *service.GetVectorResponse {
		return &service.GetVectorResponse{ID: 7, Metadata: map[string]interface{}{"content": "stored text", "source": "doc.md"}}
	}

	t.Run("bad requests", func(t *testing.T) {
		cases := []struct {
			name string
			id   string
			body io.Reader
			want string
		}{
			{"no id", "", nil, "document ID is required"},
			{"id bad", "bad", nil, "document ID must be a positive integer"},
			{"bad json", "7", strings.NewReader("{not json"), "invalid JSON body"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				vector := &mockVectorServiceForRAG{}
				embedding := &MockEmbeddingService{}
				server := newServer(t, vector, embedding)
				w := reindex(server, path, tc.body, tc.id)
				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, w.Body.String(), tc.want)
				vector.AssertNotCalled(t, "GetVector", mock.Anything, mock.Anything)
				embedding.AssertNotCalled(t, "GenerateEmbedding", mock.Anything, mock.Anything)
			})
		}
	})

	t.Run("no vector service", func(t *testing.T) {
		server, _, cleanup := setupMockServer(t)
		defer cleanup()
		server.service = &mockQuicBaaSWithNilVector{MockQuicBaaS: testutil.NewMockQuicBaaS()}
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Contains(t, w.Body.String(), "vector service not configured")
	})

	t.Run("GetVector error", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		vector.On("GetVector", mock.Anything, mock.Anything).Return(nil, notFoundErr())
		embedding := &MockEmbeddingService{}
		server := newServer(t, vector, embedding)
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusNotFound, w.Code)
		embedding.AssertNotCalled(t, "GenerateEmbedding", mock.Anything, mock.Anything)
		vector.AssertNotCalled(t, "UpsertVector", mock.Anything, mock.Anything)
	})

	t.Run("no content to reindex", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		vector.On("GetVector", mock.Anything, mock.Anything).
			Return(&service.GetVectorResponse{ID: 7, Metadata: map[string]interface{}{"source": "doc.md"}}, nil)
		embedding := &MockEmbeddingService{}
		server := newServer(t, vector, embedding)
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), "document has no content to reindex")
		embedding.AssertNotCalled(t, "GenerateEmbedding", mock.Anything, mock.Anything)
		vector.AssertNotCalled(t, "UpsertVector", mock.Anything, mock.Anything)
	})

	t.Run("no embedding service", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		vector.On("GetVector", mock.Anything, mock.Anything).Return(stored(), nil)
		server := newServer(t, vector, nil)
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Contains(t, w.Body.String(), "embedding service not configured")
		vector.AssertNotCalled(t, "UpsertVector", mock.Anything, mock.Anything)
	})

	t.Run("embedding error", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		vector.On("GetVector", mock.Anything, mock.Anything).Return(stored(), nil)
		embedding := &MockEmbeddingService{}
		embedding.On("GenerateEmbedding", mock.Anything, mock.Anything).Return(nil, notFoundErr())
		server := newServer(t, vector, embedding)
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusNotFound, w.Code)
		embedding.AssertNumberOfCalls(t, "GenerateEmbedding", 1)
		vector.AssertNotCalled(t, "UpsertVector", mock.Anything, mock.Anything)
	})

	t.Run("upsert error", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		vector.On("GetVector", mock.Anything, mock.Anything).Return(stored(), nil)
		vector.On("UpsertVector", mock.Anything, mock.Anything).Return(nil, notFoundErr())
		embedding := &MockEmbeddingService{}
		embedding.On("GenerateEmbedding", mock.Anything, mock.Anything).
			Return(&service.GenerateEmbeddingResponse{Embedding: []float32{0.1, 0.2}}, nil)
		server := newServer(t, vector, embedding)
		w := reindex(server, path, nil, "7")
		assert.Equal(t, http.StatusNotFound, w.Code)
		vector.AssertNumberOfCalls(t, "UpsertVector", 1)
	})

	t.Run("success with an empty body", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		var getReq *service.GetVectorRequest
		vector.On("GetVector", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { getReq = args.Get(1).(*service.GetVectorRequest) }).
			Return(stored(), nil)
		var upReq *service.UpsertVectorRequest
		vector.On("UpsertVector", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { upReq = args.Get(1).(*service.UpsertVectorRequest) }).
			Return(&service.UpsertVectorResponse{ID: 7, Version: 5, Success: true}, nil)
		embedding := &MockEmbeddingService{}
		var embedReq *service.GenerateEmbeddingRequest
		embedding.On("GenerateEmbedding", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { embedReq = args.Get(1).(*service.GenerateEmbeddingRequest) }).
			Return(&service.GenerateEmbeddingResponse{Embedding: []float32{0.1, 0.2, 0.3}}, nil)
		server := newServer(t, vector, embedding)

		w := reindex(server, path, nil, "7")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		require.NotNil(t, getReq)
		assert.Equal(t, "default", getReq.Namespace)
		assert.Equal(t, uint64(7), getReq.ID)
		assert.True(t, getReq.IncludeMetadata)
		require.NotNil(t, embedReq)
		assert.Equal(t, "stored text", embedReq.Text)
		require.NotNil(t, upReq)
		assert.Equal(t, "default", upReq.Namespace)
		assert.Equal(t, uint64(7), upReq.ID)
		assert.Equal(t, []float32{0.1, 0.2, 0.3}, upReq.Vector)
		assert.Equal(t, map[string]interface{}{"content": "stored text", "source": "doc.md"}, upReq.Metadata)

		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, float64(7), resp["id"])
		assert.Equal(t, "default", resp["namespace"])
		assert.Equal(t, true, resp["reindexed"])
		assert.Equal(t, float64(5), resp["version"])
	})

	t.Run("success with new content and nil metadata", func(t *testing.T) {
		vector := &mockVectorServiceForRAG{}
		var getReq *service.GetVectorRequest
		vector.On("GetVector", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { getReq = args.Get(1).(*service.GetVectorRequest) }).
			Return(&service.GetVectorResponse{ID: 7}, nil)
		var upReq *service.UpsertVectorRequest
		vector.On("UpsertVector", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { upReq = args.Get(1).(*service.UpsertVectorRequest) }).
			Return(&service.UpsertVectorResponse{ID: 7, Version: 2, Success: true}, nil)
		embedding := &MockEmbeddingService{}
		var embedReq *service.GenerateEmbeddingRequest
		embedding.On("GenerateEmbedding", mock.Anything, mock.Anything).
			Run(func(args mock.Arguments) { embedReq = args.Get(1).(*service.GenerateEmbeddingRequest) }).
			Return(&service.GenerateEmbeddingResponse{Embedding: []float32{0.4}}, nil)
		server := newServer(t, vector, embedding)

		w := reindex(server, path+"?namespace=docs", strings.NewReader(`{"content":"new text"}`), "7")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		require.NotNil(t, getReq)
		assert.Equal(t, "docs", getReq.Namespace)
		require.NotNil(t, embedReq)
		assert.Equal(t, "new text", embedReq.Text)
		require.NotNil(t, upReq)
		assert.Equal(t, "docs", upReq.Namespace)
		assert.Equal(t, []float32{0.4}, upReq.Vector)
		assert.Equal(t, map[string]interface{}{"content": "new text"}, upReq.Metadata)

		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "docs", resp["namespace"])
		assert.Equal(t, true, resp["reindexed"])
		assert.Equal(t, float64(2), resp["version"])
	})
}
