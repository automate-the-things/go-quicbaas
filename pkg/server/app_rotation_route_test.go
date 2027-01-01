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

// appManagerService is a service whose application manager is apps.
type appManagerService struct {
	service.QuicBaaS
	apps *iam.AppManager
}

func (s *appManagerService) GetAppManager(context.Context) (*iam.AppManager, error) {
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

// TestAppRotationRoute_MissingAttributeDeny proves the permission of the
// registered REST rotation route is decided with the caller's missing user
// attributes: a policy that denies the route's permission, and not the
// application's scope, to a caller without an attribute refuses a service
// token and a user without attributes, whose signed bearer carries the
// permission. A user who has the attribute, and a service the policy does not
// deny, rotate.
func TestAppRotationRoute_MissingAttributeDeny(t *testing.T) {
	f := newAppRotationFixture(t)
	now := time.Unix(1_700_000_000, 0)
	issuer := newPlatformBearerTestIssuer(t, "platform-kid")
	validator, err := platformtoken.NewValidator(platformtoken.Options{
		Issuer:       "https://issuer.example",
		Audience:     "https://quicbaas.example",
		JWKS:         issuer.jwks(),
		Clock:        func() time.Time { return now },
		ModeResolver: func(string) platformtoken.AuthzMode { return platformtoken.AuthzModeOffline },
	})
	require.NoError(t, err)
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	server, err := rest.NewServer(
		&appManagerService{QuicBaaS: testutil.NewMockQuicBaaS(), apps: f.apps}, rest.DefaultConfig(), log)
	require.NoError(t, err)
	server.SetModuleTokenAuthorizer(validator)

	users := &storedUsers{byName: map[string]*user.User{}}
	storeUser := func(name string, attributes map[string]string) uint64 {
		id := f.createReader(t, name, attributes)
		users.byName[name] = &user.User{
			ID: id, Username: name, TenantID: "acme", Attributes: attributes, Lifecycle: user.LifecycleActive,
		}
		return id
	}
	serviceID := f.registerApp(t, "service", "kv:get").ClientID
	route := rotationRoute(t, f.s.capturedNodeAuthorizer(), server, users)

	for _, tc := range []struct {
		name, subject string
		userID        uint64
		deny          bool
		want          int
	}{
		{"service token", serviceID, 0, true, http.StatusForbidden},
		{"user without attributes", "dora", storeUser("dora", nil), true, http.StatusForbidden},
		{"user with the attribute", "erin", storeUser("erin", map[string]string{"clearance": "high"}), true, http.StatusOK},
		{"service token without the deny", serviceID, 0, false, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policies := []*iam.Policy{abacTestPolicy("allow-caller", "acme", tc.subject, "**", iam.EffectAllow)}
			if tc.deny {
				deny := abacTestPolicy("deny-no-clearance", "acme", tc.subject, "tenants", iam.EffectDeny)
				deny.Spec.Rules[0].When = []iam.Condition{{Expression: "subject.user_attrs.clearance notexists"}}
				policies = append(policies, deny)
			}
			var live []*qrdbsdk.ABACPolicy
			for _, policy := range policies {
				converted, err := policyToABAC(policy)
				require.NoError(t, err)
				live = append(live, converted)
			}
			require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload(live))

			claims := platformBearerTestClaims{
				issuer:   "https://issuer.example",
				audience: []string{"https://quicbaas.example"},
				subject:  tc.subject,
				tenant:   "acme",
				scopes:   []string{"tenants:update", "kv:get"},
				expires:  now.Add(10 * time.Minute),
				issued:   now,
			}
			if tc.userID != 0 {
				claims.userID = strconv.FormatUint(tc.userID, 10)
			}
			app := f.registerApp(t, "target", "kv:get")
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants/acme/apps/"+app.ClientID+"/rotate-secret", nil)
			req.Header.Set("Authorization", "Bearer "+issuer.sign(t, claims))
			rec := httptest.NewRecorder()
			route.ServeHTTP(rec, req)

			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			_, err := f.apps.ValidateClient(context.Background(), app.ClientID, app.ClientSecret)
			if tc.want != http.StatusOK {
				require.NoError(t, err, "a refused rotation keeps the secret")
				return
			}
			require.Error(t, err, "a rotation replaces the secret")
			var rotated struct {
				ClientSecret string `json:"client_secret"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rotated))
			_, err = f.apps.ValidateClient(context.Background(), app.ClientID, rotated.ClientSecret)
			require.NoError(t, err)
		})
	}
}
