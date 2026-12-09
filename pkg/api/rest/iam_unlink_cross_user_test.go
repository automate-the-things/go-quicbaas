//go:build rest

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// unlinkRecordingManager counts the federated links UnlinkAccount removes.
type unlinkRecordingManager struct {
	iam.FederationManager
	unlinked int
}

func (m *unlinkRecordingManager) UnlinkAccount(_ context.Context, _ uint64, _, _ string) error {
	m.unlinked++
	return nil
}

// unlinkCrossUserService is the cross-user service with a federation manager.
type unlinkCrossUserService struct {
	*crossUserService
	fed *unlinkRecordingManager
}

func (s *unlinkCrossUserService) GetFederationManager(context.Context) (iam.FederationManager, error) {
	return s.fed, nil
}

// newUnlinkFixture is newCrossUserFixture whose service also serves a
// recording federation manager.
func newUnlinkFixture(t *testing.T, deny bool) (*crossUserFixture, *unlinkRecordingManager) {
	t.Helper()
	f := newCrossUserFixture(t, deny)
	fed := &unlinkRecordingManager{}
	f.handler.server.service = &unlinkCrossUserService{crossUserService: f.svc, fed: fed}
	return f, fed
}

// asUnlinkTenantAdmin authenticates req as a tenant-admin service token (no
// bound user, so never the account the URL names) whose authorizer grants
// tenants:delete, so a handler test reaches the code behind UnlinkAccount's
// cross-user gate without a caller-account lookup.
func asUnlinkTenantAdmin(h *IAMHandler, req *http.Request) *http.Request {
	req = asTenantAdmin(h, req)
	ctx := qrdbsdk.WithIdentity(req.Context(), auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "admin-svc", TenantID: "tenant1"}, 0))
	ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            "admin-svc",
		Username:      "admin-svc",
		IDKind:        interfaces.SubjectIDUsername,
		Authenticated: true,
	})
	return req.WithContext(ctx)
}

func unlinkRequest(f *crossUserFixture, userID string) *http.Request {
	req := f.request(userID, "")
	req.Method = http.MethodDelete
	chi.RouteContext(req.Context()).URLParams.Add("provider_id", "okta")
	return req
}

func TestUnlinkAccount_CrossUserWithoutTenantsDeleteIsForbidden(t *testing.T) {
	f, fed := newUnlinkFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.UnlinkAccount(w, unlinkRequest(f, crossUserTargetID))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, fed.unlinked, "UnlinkAccount must not run for a refused caller")
	requireDecision(t, f, "tenants", "delete")
}

func TestUnlinkAccount_CrossUserWithTenantsDeletePasses(t *testing.T) {
	f, fed := newUnlinkFixture(t, false)
	w := httptest.NewRecorder()
	f.handler.UnlinkAccount(w, unlinkRequest(f, crossUserTargetID))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, fed.unlinked)
}

func TestUnlinkAccount_SelfPassesWithoutTenantsDelete(t *testing.T) {
	f, fed := newUnlinkFixture(t, true)
	w := httptest.NewRecorder()
	f.handler.UnlinkAccount(w, unlinkRequest(f, selfUserID()))

	assert.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Equal(t, 1, fed.unlinked)
}

// TestUnlinkAccount_ServiceTokenNamedLikeAUserIsNotSelf pins that a service
// token whose subject resolves to the target account is not its owner.
func TestUnlinkAccount_ServiceTokenNamedLikeAUserIsNotSelf(t *testing.T) {
	f, fed := newUnlinkFixture(t, true)
	f.svc.resolveAs = 42
	req := unlinkRequest(f, "42")
	ctx := qrdbsdk.WithIdentity(req.Context(), auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: "svc-client", TenantID: "acme"}, 0))
	ctx = auth.SubjectIntoContext(ctx, interfaces.Subject{
		ID:            "svc-client",
		Username:      "svc-client",
		IDKind:        interfaces.SubjectIDUsername,
		Authenticated: true,
	})
	w := httptest.NewRecorder()
	f.handler.UnlinkAccount(w, req.WithContext(ctx))

	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Zero(t, fed.unlinked, "UnlinkAccount must not run for a service token named like the target user")
}
