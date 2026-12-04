//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// crossUserCallerID is the account of the authenticated caller; the target
// account of a cross-user request is crossUserTargetID.
const (
	crossUserCallerID = uint64(7)
	crossUserTargetID = "42"
)

type crossUserMFAManager struct {
	MFAManager
	begun     int
	completed int
	disabled  int
}

func (m *crossUserMFAManager) BeginEnrollment(_ context.Context, _ uint64, _ string, _ iam.MFAMethod) (*iam.MFAEnrollResponse, error) {
	m.begun++
	return &iam.MFAEnrollResponse{EnrollmentID: "enr", Secret: "secret", ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (m *crossUserMFAManager) CompleteEnrollment(_ context.Context, _ uint64, _, _, _ string) error {
	m.completed++
	return nil
}

func (m *crossUserMFAManager) DisableMFA(_ context.Context, _ uint64, _ string) error {
	m.disabled++
	return nil
}

type crossUserSessionManager struct {
	SessionManager
	created []*iam.SessionExt
}

func (m *crossUserSessionManager) Create(_ context.Context, session *iam.SessionExt) error {
	m.created = append(m.created, session)
	return nil
}

type crossUserService struct {
	*testutil.MockQuicBaaS
	mfa      *crossUserMFAManager
	sessions *crossUserSessionManager
}

func (s *crossUserService) GetMFAManager(context.Context) (MFAManager, error) { return s.mfa, nil }

func (s *crossUserService) GetSessionManager(context.Context) (SessionManager, error) {
	return s.sessions, nil
}

type crossUserFixture struct {
	handler *IAMHandler
	svc     *crossUserService
	authz   *scopeAuthorizerStub
}

func newCrossUserFixture(t *testing.T, deny bool) *crossUserFixture {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	svc := &crossUserService{
		MockQuicBaaS: testutil.NewMockQuicBaaS(),
		mfa:          &crossUserMFAManager{},
		sessions:     &crossUserSessionManager{},
	}
	cfg := DefaultConfig()
	cfg.Address = ":0"
	server, err := NewServer(svc, cfg, log)
	require.NoError(t, err)
	t.Cleanup(func() { server.Close() })
	authz := &scopeAuthorizerStub{}
	if deny {
		authz.err = &ForbiddenError{Reason: "tenants:create denied"}
	}
	server.SetBarrierScopeAuthorizer(authz)
	return &crossUserFixture{handler: &IAMHandler{server: server}, svc: svc, authz: authz}
}

func (f *crossUserFixture) request(userID, body string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tenant_id", "acme")
	rctx.URLParams.Add("user_id", userID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/acme/users/"+userID, strings.NewReader(body))
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "mallory", TenantID: "acme"})
	ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            "mallory",
		Authenticated: true,
		UserID:        crossUserCallerID,
		IDKind:        interfaces.SubjectIDUserID,
	})
	req = req.WithContext(callerRouteContext(ctx, rctx))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func selfUserID() string { return "7" }

// asAccountOwner authenticates the request as the owner of the account named
// in its user_id URL parameter: the self-service caller of the MFA routes.
func asAccountOwner(req *http.Request) *http.Request {
	id := "owner"
	if rctx := chi.RouteContext(req.Context()); rctx != nil {
		if userID := rctx.URLParam("user_id"); userID != "" {
			id = userID
		}
	}
	ctx := auth.SubjectIntoContext(req.Context(), interfaces.Subject{ID: id, Authenticated: true})
	return req.WithContext(ctx)
}

// asTenantAdmin wires an authorizer that grants tenants:create and
// authenticates the request, so a handler test reaches the code behind the
// tenant-admin gate.
func asTenantAdmin(h *IAMHandler, req *http.Request) *http.Request {
	h.server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant1"})
	return req.WithContext(ctx)
}

func TestBeginMFAEnrollment_CrossUserWithoutTenantsCreateIsForbidden(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, f.svc.mfa.begun, "BeginEnrollment must not run for a refused caller")
	assert.NotContains(t, w.Body.String(), "secret")
}

func TestBeginMFAEnrollment_CrossUserWithTenantsCreatePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.begun)
}

func TestBeginMFAEnrollment_SelfPassesWithoutTenantsCreate(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(selfUserID(), ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.begun)
}

const crossUserCompleteBody = `{"enrollment_id":"enr","code":"123456"}`

func TestCompleteMFAEnrollment_CrossUserWithoutTenantsCreateIsForbidden(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.CompleteMFAEnrollment(w, f.request(crossUserTargetID, crossUserCompleteBody))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, f.svc.mfa.completed)
}

func TestCompleteMFAEnrollment_CrossUserWithTenantsCreatePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.CompleteMFAEnrollment(w, f.request(crossUserTargetID, crossUserCompleteBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.completed)
}

func TestCompleteMFAEnrollment_SelfPassesWithoutTenantsCreate(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.CompleteMFAEnrollment(w, f.request(selfUserID(), crossUserCompleteBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.completed)
}

const crossUserSessionBody = `{"token_hash":"h","mfa_verified":true}`

func TestCreateSession_WithoutTenantsCreateIsForbidden(t *testing.T) {
	for _, userID := range []string{crossUserTargetID, selfUserID()} {
		f := newCrossUserFixture(t, true)
		w := httptest.NewRecorder()
		f.handler.CreateSession(w, f.request(userID, crossUserSessionBody))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Empty(t, f.svc.sessions.created, "a refused session must not be persisted")
	}
}

func TestCreateSession_WithTenantsCreatePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))

	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Len(t, f.svc.sessions.created, 1)
}

func TestCreateSession_UnwiredAuthorizerIsUnavailable(t *testing.T) {
	f := newCrossUserFixture(t, false)
	f.handler.server.SetBarrierScopeAuthorizer(nil)
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, f.svc.sessions.created)
}

func TestDisableMFA_CrossUserWithUsersDeleteOnlyIsForbidden(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.DisableMFA(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, f.svc.mfa.disabled, "DisableMFA must not run for a refused caller")
	made := f.authz.made()
	require.NotEmpty(t, made)
	sawTenantsDelete := false
	for _, d := range made {
		assert.NotEqual(t, "users", d.resource, "the handler must not settle for users:*")
		if d.resource == "tenants" && d.action == "delete" {
			sawTenantsDelete = true
		}
	}
	assert.True(t, sawTenantsDelete, "decisions = %+v, want tenants:delete", made)
}

func TestDisableMFA_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.DisableMFA(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.disabled)
}

func TestDisableMFA_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.DisableMFA(w, f.request(selfUserID(), ""))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.disabled)
}
