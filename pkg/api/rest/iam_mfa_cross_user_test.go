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
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/permscope"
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
	cancelled int
	started   int
	verified  int
	generated int
}

func (m *crossUserMFAManager) GenerateBackupCodes(_ context.Context, _ uint64, _ string) ([]string, error) {
	m.generated++
	return []string{"recovery-code-1", "recovery-code-2"}, nil
}

func (m *crossUserMFAManager) CancelEnrollment(_ context.Context, _ uint64, _, _ string) error {
	m.cancelled++
	return nil
}

func (m *crossUserMFAManager) BeginChallenge(_ context.Context, _ uint64, _, _ string) (*iam.MFAChallenge, error) {
	m.started++
	return &iam.MFAChallenge{ID: "chal", ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (m *crossUserMFAManager) VerifyChallenge(_ context.Context, _ uint64, _, _, _ string) (*iam.MFAVerifyResponse, error) {
	m.verified++
	return &iam.MFAVerifyResponse{Success: true}, nil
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
	// resolveAs, when non-zero, is the account ID ResolveCallerAccount
	// returns for any subject.
	resolveAs uint64
}

// ResolveCallerAccount returns resolveAs when set, otherwise delegates to the
// embedded mock.
func (s *crossUserService) ResolveCallerAccount(ctx context.Context, subject interfaces.Subject) (uint64, error) {
	if s.resolveAs != 0 {
		return s.resolveAs, nil
	}
	return s.MockQuicBaaS.ResolveCallerAccount(ctx, subject)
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
		authz.err = &ForbiddenError{Reason: "tenants:delete denied"}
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
	ctx := auth.SubjectIntoContext(req.Context(), interfaces.Subject{ID: id, Authenticated: true, IDKind: interfaces.SubjectIDUserID})
	return req.WithContext(ctx)
}

// asTenantAdmin wires an authorizer that grants tenants:delete and
// authenticates the request, so a handler test reaches the code behind the
// tenant-admin gate.
func asTenantAdmin(h *IAMHandler, req *http.Request) *http.Request {
	h.server.SetBarrierScopeAuthorizer(&scopeAuthorizerStub{})
	ctx := qrdbsdk.WithIdentity(req.Context(), &qrdbsdk.Identity{Subject: "admin", TenantID: "tenant1"})
	return req.WithContext(ctx)
}

// grantListAuthorizer admits exactly the permissions in grants, whatever
// their tenancy scope, and records each decision in the embedded stub.
type grantListAuthorizer struct {
	*scopeAuthorizerStub
	grants map[string]bool
}

func (a *grantListAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	if err := a.scopeAuthorizerStub.Authorize(ctx, identity, resource, action); err != nil {
		return err
	}
	if perm := resource + ":" + action; !a.grants[perm] {
		return &ForbiddenError{Reason: perm + " not granted"}
	}
	return nil
}

// eachRefusedCaller runs check for each caller that may not act on another
// account's second factor: a profile editor, and a holder of tenants:create
// without tenants:delete.
func eachRefusedCaller(t *testing.T, check func(t *testing.T, f *crossUserFixture)) {
	t.Helper()
	for name, grants := range map[string]map[string]bool{
		"users:update only":                     {"users:update": true},
		"tenants:create without tenants:delete": {"users:update": true, "tenants:create": true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCrossUserFixture(t, false)
			f.handler.server.SetBarrierScopeAuthorizer(&grantListAuthorizer{scopeAuthorizerStub: f.authz, grants: grants})
			check(t, f)
		})
	}
}

func TestBeginMFAEnrollment_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		w := httptest.NewRecorder()
		f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.begun, "BeginEnrollment must not run for a refused caller")
		assert.NotContains(t, w.Body.String(), "secret")
	})
}

// TestBeginMFAEnrollment_NumericUsernameIsNotSelf: a caller whose username is
// "105" is account 7, not the user with ID 105, so it needs tenants:delete.
func TestBeginMFAEnrollment_NumericUsernameIsNotSelf(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		req := f.request("105", "")
		req = req.WithContext(auth.SubjectIntoContext(req.Context(), interfaces.Subject{
			ID:            "105",
			Username:      "105",
			IDKind:        interfaces.SubjectIDUsername,
			UserID:        7,
			Authenticated: true,
		}))
		w := httptest.NewRecorder()
		f.handler.BeginMFAEnrollment(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.begun, "BeginEnrollment must not run for a username that only looks like the target ID")
	})
}

// TestBeginMFAEnrollment_ServiceTokenNamedLikeAUserIsNotSelf pins that a
// service token (a token subject with no bound user) whose subject resolves
// to a user's account never takes the self exemption.
func TestBeginMFAEnrollment_ServiceTokenNamedLikeAUserIsNotSelf(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		f.svc.resolveAs = 42
		req := f.request("42", "")
		ctx := qrdbsdk.WithIdentity(req.Context(), auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "svc-client", TenantID: "acme"}, 0))
		ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
			ID:            "svc-client",
			Username:      "svc-client",
			IDKind:        interfaces.SubjectIDUsername,
			Authenticated: true,
		})
		req = req.WithContext(ctx)
		w := httptest.NewRecorder()
		f.handler.BeginMFAEnrollment(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.begun, "BeginEnrollment must not run for a service token named like the target user")
	})
}

func TestBeginMFAEnrollment_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.begun)
}

func TestBeginMFAEnrollment_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(selfUserID(), ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.begun)
}

const crossUserCompleteBody = `{"enrollment_id":"enr","code":"123456"}`

func TestCompleteMFAEnrollment_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		w := httptest.NewRecorder()
		f.handler.CompleteMFAEnrollment(w, f.request(crossUserTargetID, crossUserCompleteBody))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.completed)
	})
}

func TestCompleteMFAEnrollment_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.CompleteMFAEnrollment(w, f.request(crossUserTargetID, crossUserCompleteBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.completed)
}

func TestCompleteMFAEnrollment_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.CompleteMFAEnrollment(w, f.request(selfUserID(), crossUserCompleteBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.completed)
}

const crossUserSessionBody = `{"token_hash":"h","mfa_verified":true}`

func TestCreateSession_WithoutTenantsDeleteIsForbidden(t *testing.T) {
	// The route's users:update alone, which a profile editor holds, never
	// creates a session: not for another account, nor for the caller's own,
	// since the body sets mfa_verified, device trust and expiry (#3864).
	for _, userID := range []string{crossUserTargetID, selfUserID()} {
		f := newCrossUserFixture(t, true)
		w := httptest.NewRecorder()
		f.handler.CreateSession(w, f.request(userID, crossUserSessionBody))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Empty(t, f.svc.sessions.created, "a refused session must not be persisted")
		requireDecision(t, f, "tenants", "delete")
	}
}

func TestCreateSession_UnwiredAuthorizerIsUnavailable(t *testing.T) {
	f := newCrossUserFixture(t, false)
	f.handler.server.SetBarrierScopeAuthorizer(nil)
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, f.svc.sessions.created)
}

func TestCreateSession_WithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))

	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Len(t, f.svc.sessions.created, 1)
}

func TestCreateSession_SystemCallerInAnotherTenantIsRefused(t *testing.T) {
	f := newCrossUserFixture(t, false)
	req := f.request(crossUserTargetID, crossUserSessionBody)
	req = systemAdminLiftRequest(t, req.WithContext(tenantctx.WithSystem(req.Context())), "users", "update")
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Empty(t, f.svc.sessions.created, "a refused session must not be persisted")
	assert.Empty(t, f.authz.made(), "the refusal renders no decision in the named tenant")
}

// Generating another account's backup codes replaces its recovery codes and
// returns the new set: a users:update profile editor is refused it, and the
// tenant-admin grant passes (owner ruling 361c, #3864).
func TestGenerateBackupCodes_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.GenerateBackupCodes(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, f.svc.mfa.generated, "GenerateBackupCodes must not run for a refused caller")
	assert.NotContains(t, w.Body.String(), "recovery-code")
	requireDecision(t, f, "tenants", "delete")
}

func TestGenerateBackupCodes_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.GenerateBackupCodes(w, f.request(crossUserTargetID, ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.generated)
	requireDecision(t, f, "tenants", "delete")
}

// scopeRuleAuthorizer grants a role's permissions under go-qrdb's tenancy
// scopes, read from the SDK's own registry: a cross-scope permission is held
// only by a system-tenant identity, whatever the role lists.
type scopeRuleAuthorizer struct {
	t      *testing.T
	grants map[string]bool
}

func (a *scopeRuleAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	perm := resource + ":" + action
	if !a.grants[perm] {
		return &ForbiddenError{Reason: perm + " not granted"}
	}
	resolver, err := permscope.New()
	require.NoError(a.t, err)
	scope, err := resolver.Scope(ctx, qrdbsdk.Permission(perm))
	require.NoError(a.t, err)
	if scope == qrdbsdk.PermissionScopeCross && identity.TenantID != qrdbsdk.SystemTenantID {
		return &ForbiddenError{Reason: perm + " is cross-scope"}
	}
	return nil
}

// The tenant's own administrator, holding every tenants:* and users:* grant
// under qrdb's real scopes, generates another account's backup codes, creates
// a session and begins an MFA enrollment and a challenge in its tenant; a
// profile editor (users:read, users:update) is refused each (#3864, #2833).
func TestTenantAdmin_ReachesItsTenantsDataOutUnderRealScopes(t *testing.T) {
	admin := map[string]bool{"tenants:create": true, "tenants:delete": true, "tenants:update": true,
		"users:read": true, "users:update": true, "users:delete": true}
	editor := map[string]bool{"users:read": true, "users:update": true}

	f := newCrossUserFixture(t, false)
	f.handler.server.SetBarrierScopeAuthorizer(&scopeRuleAuthorizer{t: t, grants: admin})
	w := httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))
	assert.Equal(t, http.StatusCreated, w.Code, "tenant admin session: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.GenerateBackupCodes(w, f.request(crossUserTargetID, ""))
	assert.Equal(t, http.StatusOK, w.Code, "tenant admin backup codes: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))
	assert.Equal(t, http.StatusOK, w.Code, "tenant admin enrollment: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.BeginMFAChallenge(w, f.request(crossUserTargetID, crossUserChallengeBody))
	assert.Equal(t, http.StatusOK, w.Code, "tenant admin challenge: %s", w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.begun)
	assert.Equal(t, 1, f.svc.mfa.started)

	f = newCrossUserFixture(t, false)
	f.handler.server.SetBarrierScopeAuthorizer(&scopeRuleAuthorizer{t: t, grants: editor})
	w = httptest.NewRecorder()
	f.handler.CreateSession(w, f.request(crossUserTargetID, crossUserSessionBody))
	assert.Equal(t, http.StatusForbidden, w.Code, "profile editor session: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.GenerateBackupCodes(w, f.request(crossUserTargetID, ""))
	assert.Equal(t, http.StatusForbidden, w.Code, "profile editor backup codes: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.BeginMFAEnrollment(w, f.request(crossUserTargetID, ""))
	assert.Equal(t, http.StatusForbidden, w.Code, "profile editor enrollment: %s", w.Body.String())
	w = httptest.NewRecorder()
	f.handler.BeginMFAChallenge(w, f.request(crossUserTargetID, crossUserChallengeBody))
	assert.Equal(t, http.StatusForbidden, w.Code, "profile editor challenge: %s", w.Body.String())
	assert.Empty(t, f.svc.sessions.created)
	assert.Zero(t, f.svc.mfa.generated)
	assert.Zero(t, f.svc.mfa.begun)
	assert.Zero(t, f.svc.mfa.started)
}

func TestGenerateBackupCodes_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.GenerateBackupCodes(w, f.request(selfUserID(), ""))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.generated)
	assert.Empty(t, f.authz.made(), "a user's own codes take only the route's users:update")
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

const (
	crossUserChallengeBody = `{"session_token":"tok"}`
	crossUserVerifyBody    = `{"challenge_id":"chal","code":"123456"}`
)

// cancelRequest is f.request with the enrollment ID the cancel route carries.
func (f *crossUserFixture) cancelRequest(userID string) *http.Request {
	req := f.request(userID, "")
	chi.RouteContext(req.Context()).URLParams.Add("enrollment_id", "enr")
	return req
}

// requireDecision asserts the authorizer was asked for resource:action.
func requireDecision(t *testing.T, f *crossUserFixture, resource, action string) {
	t.Helper()
	made := f.authz.made()
	require.NotEmpty(t, made)
	for _, d := range made {
		if d.resource == resource && d.action == action {
			return
		}
	}
	t.Fatalf("decisions = %+v, want %s:%s", made, resource, action)
}

func TestCancelMFAEnrollment_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.CancelMFAEnrollment(w, f.cancelRequest(crossUserTargetID))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, f.svc.mfa.cancelled, "CancelEnrollment must not run for a refused caller")
	requireDecision(t, f, "tenants", "delete")
}

func TestCancelMFAEnrollment_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.CancelMFAEnrollment(w, f.cancelRequest(crossUserTargetID))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.cancelled)
}

func TestCancelMFAEnrollment_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.CancelMFAEnrollment(w, f.cancelRequest(selfUserID()))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.cancelled)
}

func TestBeginMFAChallenge_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		w := httptest.NewRecorder()
		f.handler.BeginMFAChallenge(w, f.request(crossUserTargetID, crossUserChallengeBody))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.started, "BeginChallenge must not run for a refused caller")
		requireDecision(t, f, "tenants", "delete")
	})
}

func TestBeginMFAChallenge_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.BeginMFAChallenge(w, f.request(crossUserTargetID, crossUserChallengeBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.started)
}

func TestBeginMFAChallenge_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.BeginMFAChallenge(w, f.request(selfUserID(), crossUserChallengeBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.started)
}

func TestVerifyMFAChallenge_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	eachRefusedCaller(t, func(t *testing.T, f *crossUserFixture) {
		w := httptest.NewRecorder()
		f.handler.VerifyMFAChallenge(w, f.request(crossUserTargetID, crossUserVerifyBody))

		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, f.svc.mfa.verified, "VerifyChallenge must not run for a refused caller")
		requireDecision(t, f, "tenants", "delete")
	})
}

func TestVerifyMFAChallenge_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f := newCrossUserFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.VerifyMFAChallenge(w, f.request(crossUserTargetID, crossUserVerifyBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.verified)
}

func TestVerifyMFAChallenge_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f := newCrossUserFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.VerifyMFAChallenge(w, f.request(selfUserID(), crossUserVerifyBody))

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, f.svc.mfa.verified)
}
