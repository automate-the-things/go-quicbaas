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

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	qrdbauth "github.com/jeremyhahn/go-qrdb/pkg/auth"
	"github.com/jeremyhahn/go-qrdb/pkg/auth/middleware"
	"github.com/jeremyhahn/go-qrdb/pkg/permission"
	"github.com/jeremyhahn/go-qrdb/pkg/user"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/platformtoken"
)

const rotationRoutePattern = "/api/v1/tenants/{tenant_id}/apps/{client_id}/rotate-secret"

// appManagerService is a service whose application manager is apps. It counts
// the handlers that asked for the manager.
type appManagerService struct {
	service.QuicBaaS
	apps  *iam.AppManager
	asked int
}

func (s *appManagerService) GetAppManager(context.Context) (*iam.AppManager, error) {
	s.asked++
	return s.apps, nil
}

// noCertificate authenticates nobody, so every request takes the bearer path
// of a caller without a client certificate.
type noCertificate struct{}

func (noCertificate) Authenticate(context.Context) (*qrdbauth.Identity, error) {
	return nil, qrdbauth.ErrUnauthenticated
}

func (noCertificate) Name() string { return "none" }

// storedUsers is the user service the REST middleware reads a caller's stored
// record from.
type storedUsers struct {
	user.UserServicer
	byName map[string]*user.User
}

func (s *storedUsers) GetUserByUsername(_ context.Context, tenantID, username string) (*user.User, error) {
	if u, ok := s.byName[username]; ok && u.TenantID == tenantID {
		return u, nil
	}
	return nil, &user.UserNotFoundError{Lookup: tenantID + "/" + username}
}

// rotationRoute serves the registered rotation route of server behind go-qrdb's
// REST middleware, with the node's authorizer and server's bearer fallback.
func rotationRoute(t *testing.T, authorizer qrdbsdk.Authorizer, server *rest.Server, users user.UserServicer) http.Handler {
	t.Helper()
	all := rest.Routes()
	i := slices.IndexFunc(all, func(spec rest.RouteSpec) bool {
		return spec.Method == http.MethodPost && spec.Pattern == rotationRoutePattern
	})
	require.GreaterOrEqual(t, i, 0, "the rotation route is not registered")
	spec := all[i]

	routes := middleware.NewRESTRouteRegistry()
	routes.Register(spec.Method, spec.Pattern, permission.Permission(spec.Resource+":"+spec.Action))
	routes.SetFallback(spec.Method, spec.Pattern, server)
	router := chi.NewRouter()
	router.Method(spec.Method, spec.Pattern, server.BindRoute(spec))
	return middleware.New(authorizer,
		middleware.WithAuthenticator(noCertificate{}),
		middleware.WithUserService(users),
	).RESTMiddleware(routes, router)
}

// rotationRouteFixture is the application rotation fixture behind the
// registered REST route, with a platform-token issuer the route trusts.
type rotationRouteFixture struct {
	appRotationFixture
	server  *rest.Server
	service *appManagerService
	issuer  *platformBearerTestIssuer
	users   *storedUsers
	now     time.Time
}

func newRotationRouteFixture(t *testing.T) rotationRouteFixture {
	t.Helper()
	f := rotationRouteFixture{
		appRotationFixture: newAppRotationFixture(t),
		issuer:             newPlatformBearerTestIssuer(t, "platform-kid"),
		users:              &storedUsers{byName: map[string]*user.User{}},
		now:                time.Unix(1_700_000_000, 0),
	}
	validator, err := platformtoken.NewValidator(platformtoken.Options{
		Issuer:       "https://issuer.example",
		Audience:     "https://quicbaas.example",
		JWKS:         f.issuer.jwks(),
		Clock:        func() time.Time { return f.now },
		ModeResolver: func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOffline },
	})
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	f.service = &appManagerService{QuicBaaS: testutil.NewMockQuicBaaS(), apps: f.apps}
	f.server, err = rest.NewServer(f.service, rest.DefaultConfig(), log)
	require.NoError(t, err)
	f.server.SetModuleTokenAuthorizer(validator)
	return f
}

// storeUser creates a user with the role that grants kv:get and the rotation,
// for the identity store and for the middleware alike.
func (f rotationRouteFixture) storeUser(t *testing.T, name string, attributes map[string]string) uint64 {
	t.Helper()
	id := f.createReader(t, name, attributes)
	f.users.byName[name] = &user.User{
		ID: id, Username: name, TenantID: "acme", Attributes: attributes, Lifecycle: user.LifecycleActive,
	}
	return id
}

// rotate asks route to rotate the secret of a new application that holds
// scope, with a signed bearer of subject that carries scopes, and fails unless
// the answer is want and only a 200 replaced the secret. It reports whether the
// route admitted the request to the handler: the manager decides the route's
// permission again, and its refusal is a 403 too.
func (f rotationRouteFixture) rotate(t *testing.T, route http.Handler, subject string, userID uint64, scopes []string, scope string, want int) (admitted bool) {
	t.Helper()
	claims := platformBearerTestClaims{
		issuer:   "https://issuer.example",
		audience: []string{"https://quicbaas.example"},
		subject:  subject,
		tenant:   "acme",
		scopes:   scopes,
		expires:  f.now.Add(10 * time.Minute),
		issued:   f.now,
	}
	if userID != 0 {
		claims.userID = strconv.FormatUint(userID, 10)
	}
	app := f.registerApp(t, "target", scope)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/acme/apps/"+app.ClientID+"/rotate-secret", nil)
	req.Header.Set("Authorization", "Bearer "+f.issuer.sign(t, claims))
	rec := httptest.NewRecorder()
	asked := f.service.asked
	route.ServeHTTP(rec, req)
	admitted = f.service.asked > asked

	require.Equal(t, want, rec.Code, rec.Body.String())
	_, err := f.apps.ValidateClient(context.Background(), app.ClientID, app.ClientSecret)
	if want != http.StatusOK {
		require.NoError(t, err, "a refused rotation keeps the secret")
		return admitted
	}
	require.Error(t, err, "a rotation replaces the secret")
	var rotated struct {
		ClientSecret string `json:"client_secret"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rotated))
	_, err = f.apps.ValidateClient(context.Background(), app.ClientID, rotated.ClientSecret)
	require.NoError(t, err)
	return admitted
}

// denyWithoutClearance denies subject the permissions of resource while the
// stored user attribute clearance does not exist.
func denyWithoutClearance(subject, resource string) *iam.Policy {
	deny := abacTestPolicy("deny-no-clearance", "acme", subject, resource, iam.EffectDeny)
	deny.Spec.Rules[0].When = []iam.Condition{{Expression: "subject.user_attrs.clearance notexists"}}
	return deny
}

// TestAppRotationRoute_MissingAttributeDeny proves the permission of the
// registered REST rotation route is decided with the caller's missing user
// attributes: a policy that denies the route's permission, and not the
// application's scope, to a caller without an attribute refuses a service
// token and a user without attributes, whose signed bearer carries the
// permission. So does the attribute of a user named like the service, which
// counts for that user only. The route itself refuses, before the handler. A
// user who has the attribute, and a service the policy does not deny, rotate.
//
// A same-named user's role cannot change the answer to this policy, so
// TestAppRotationRoute_ServiceTokenOfSameNamedUser and
// TestNodeAuthorizer_TokenAttributes prove that it does not count.
func TestAppRotationRoute_MissingAttributeDeny(t *testing.T) {
	f := newRotationRouteFixture(t)
	serviceID := f.registerApp(t, "service", "kv:get").ClientID
	withAttribute := f.registerApp(t, "service-with-attribute", "kv:get").ClientID
	f.storeUser(t, withAttribute, map[string]string{"clearance": "high"})
	route := rotationRoute(t, f.s.capturedNodeAuthorizer(), f.server, f.users)

	for _, tc := range []struct {
		name, subject string
		userID        uint64
		deny          bool
		want          int
	}{
		{"service token", serviceID, 0, true, http.StatusForbidden},
		{"user without attributes", "dora", f.storeUser(t, "dora", nil), true, http.StatusForbidden},
		{"user with the attribute", "erin", f.storeUser(t, "erin", map[string]string{"clearance": "high"}), true, http.StatusOK},
		{"service token without the deny", serviceID, 0, false, http.StatusOK},
		{"service token, same-named user's attribute", withAttribute, 0, true, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policies := []*iam.Policy{abacTestPolicy("allow-caller", "acme", tc.subject, "**", iam.EffectAllow)}
			if tc.deny {
				policies = append(policies, denyWithoutClearance(tc.subject, "tenants"))
			}
			f.publishPolicies(t, policies...)
			admitted := f.rotate(t, route, tc.subject, tc.userID, kvTokenScopes, "kv:get", tc.want)
			require.Equal(t, tc.want == http.StatusOK, admitted, "the route decides, not the manager behind it")
		})
	}
}

// TestAppRotationRoute_ServiceTokenOfSameNamedUser proves a service token gets
// nothing from a user whose username is the service's client ID. The
// middleware loads that user's record by name, but neither the attribute that
// a deny asks for, nor the role that grants the route, nor the role that
// exempts from a deny counts for the service. The route itself refuses, before
// the handler.
//
// A deny on the application's scope is left out: only the manager asks for the
// scope, and it drops the attributes of a service token before it asks, so the
// route cannot show the difference. TestNodeAuthorizer_TokenAttributes proves
// that the node's authorizer drops them for every permission.
func TestAppRotationRoute_ServiceTokenOfSameNamedUser(t *testing.T) {
	f := newRotationRouteFixture(t)
	serviceID := f.registerApp(t, "service", "kv:get").ClientID
	f.storeUser(t, serviceID, map[string]string{"clearance": "high"})
	f.users.byName[serviceID].RoleIDs = []string{"kv-reader"}
	route := rotationRoute(t, f.s.capturedNodeAuthorizer(), f.server, f.users)
	allow := abacTestPolicy("allow-caller", "acme", serviceID, "**", iam.EffectAllow)
	exceptReaders := abacTestPolicy("deny-others", "acme", serviceID, "tenants", iam.EffectDeny)
	exceptReaders.Spec.Rules[0].Unless = []iam.Condition{{Expression: "subject.roles contains 'kv-reader'"}}

	for _, tc := range []struct {
		name     string
		policies []*iam.Policy
		scopes   []string
		want     int
	}{
		{"attribute, deny on the route", []*iam.Policy{allow, denyWithoutClearance(serviceID, "tenants")}, kvTokenScopes, http.StatusForbidden},
		{"role that exempts from a deny", []*iam.Policy{allow, exceptReaders}, kvTokenScopes, http.StatusForbidden},
		{"role that grants the route", nil, []string{"kv:get"}, http.StatusForbidden},
		{"the token's own scopes", nil, kvTokenScopes, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.publishPolicies(t, tc.policies...)
			admitted := f.rotate(t, route, serviceID, 0, tc.scopes, "kv:get", tc.want)
			require.Equal(t, tc.want == http.StatusOK, admitted, "the route decides, not the manager behind it")
		})
	}
}

// TestAppRotationRoute_ReloadAfterTheRoute proves the route's permission and
// the application's scopes are decided under one set of policies: a reload
// that moves the caller's deny from the scope to the route's permission, after
// the middleware allowed the route and before the manager decides, refuses the
// rotation, although each permission was allowed at the moment it was asked. A
// reload at the same moment that changes nothing for the caller refuses
// nothing.
func TestAppRotationRoute_ReloadAfterTheRoute(t *testing.T) {
	for _, scope := range []string{"kv:get", "kv:*"} {
		t.Run(scope, func(t *testing.T) {
			f := newRotationRouteFixture(t)
			serviceID := f.registerApp(t, "service", scope).ClientID
			allow := abacTestPolicy("allow-caller", "acme", serviceID, "**", iam.EffectAllow)
			denyScope := abacTestPolicy("deny", "acme", serviceID, "kv", iam.EffectDeny)
			denyRoute := abacTestPolicy("deny", "acme", serviceID, "tenants", iam.EffectDeny)
			scopes := []string{"tenants:update", scope}

			rotateAcrossReload := func(before, after *iam.Policy, want int) {
				t.Helper()
				reloaded := false
				authorizer := &syncingAuthorizer{Authorizer: f.s.capturedNodeAuthorizer(), after: "tenants:update", sync: func() {
					f.publishPolicies(t, allow, after)
					reloaded = true
				}}
				f.publishPolicies(t, allow, before)
				admitted := f.rotate(t, rotationRoute(t, authorizer, f.server, f.users), serviceID, 0, scopes, scope, want)
				require.True(t, reloaded, "the policies must change after the route was allowed")
				require.True(t, admitted, "the manager decides after the reload")
			}
			rotateAcrossReload(denyScope, denyRoute, http.StatusForbidden)
			rotateAcrossReload(abacTestPolicy("deny", "acme", "mallory", "kv", iam.EffectDeny),
				abacTestPolicy("deny", "acme", "mallory", "tenants", iam.EffectDeny), http.StatusOK)

			f.publishPolicies(t, allow)
			f.rotate(t, rotationRoute(t, f.s.capturedNodeAuthorizer(), f.server, f.users), serviceID, 0, scopes, scope, http.StatusOK)
		})
	}
}
