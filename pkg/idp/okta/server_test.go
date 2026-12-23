// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package okta

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

const serverTestToken = "ssws-host-token"

// tokenCheckingOkta accepts only requests that carry want as their SSWS
// token, answers 401 to any other, and records every Authorization header it
// saw. Accepted requests go to next.
type tokenCheckingOkta struct {
	want string
	next http.Handler

	mu   sync.Mutex
	seen []string
}

func (o *tokenCheckingOkta) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	o.mu.Lock()
	o.seen = append(o.seen, auth)
	o.mu.Unlock()
	if auth != "SSWS "+o.want {
		writeOktaErr(w, http.StatusUnauthorized, "E0000011", "Invalid token provided")
		return
	}
	o.next.ServeHTTP(w, r)
}

func (o *tokenCheckingOkta) headers() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.seen...)
}

// countingTransport is the host's outbound seam in these tests: it counts the
// requests it carries and sends them to the test server.
type countingTransport struct {
	inner http.RoundTripper

	mu sync.Mutex
	n  int
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return c.inner.RoundTrip(req)
}

func (c *countingTransport) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// newTestServer builds Okta's provider on a host client that reaches handler
// in place of https://<org>.okta.com.
func newTestServer(t *testing.T, handler http.Handler) (*Server, *countingTransport) {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	ct := &countingTransport{inner: &testTransport{server: ts}}
	srv, err := NewServer(&http.Client{Transport: ct, Timeout: 5 * time.Second}, slog.Default())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, ct
}

func onboardRequest() *idpv1.OnboardTenantRequest {
	return &idpv1.OnboardTenantRequest{
		TenantId:    "tenant-a",
		Org:         "acme",
		AppLabel:    "Acme App",
		CallbackUrl: "https://app.acme.com/cb",
		AppUrl:      "https://app.acme.com",
		Groups: []*idpv1.GroupSpec{
			{Name: "Acme Administrators", Description: "admins"},
			{Name: "Acme Auditors", Description: "auditors"},
		},
		GroupsClaimFilter: &idpv1.GroupsClaimFilter{Type: "STARTS_WITH", Value: "Acme"},
		SeedAdminGroup:    "Acme Administrators",
		Credential:        &idpv1.ProviderCredential{ApiToken: serverTestToken},
	}
}

func wantCode(t *testing.T, call string, resp any, err error, want codes.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded with %v, want %v", call, resp, want)
	}
	if got := status.Code(err); got != want {
		t.Fatalf("%s refused with %v (%v), want %v", call, got, err, want)
	}
}

func TestNewServer_RefusesNilClient(t *testing.T) {
	srv, err := NewServer(nil, nil)
	if srv != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("NewServer(nil) = %v, %v; want nil and ErrInvalidConfig", srv, err)
	}
}

func TestServer_OnboardTenantThroughContract(t *testing.T) {
	okta := &tokenCheckingOkta{want: serverTestToken, next: &mockOkta{t: t}}
	srv, ct := newTestServer(t, okta)
	var provider idpv1.IdentityProviderServer = srv

	resp, err := provider.OnboardTenant(context.Background(), onboardRequest())
	if err != nil {
		t.Fatalf("OnboardTenant: %v", err)
	}
	if resp.GetIssuer() != "https://acme.okta.com" || resp.GetClientId() != "client-1" || resp.GetClientSecret() != "secret-1" {
		t.Errorf("OnboardTenant = issuer %q, client %q, secret %q; want https://acme.okta.com, client-1, secret-1",
			resp.GetIssuer(), resp.GetClientId(), resp.GetClientSecret())
	}
	want := []struct{ name, id string }{
		{"Acme Administrators", "grp-Acme-Administrators"},
		{"Acme Auditors", "grp-Acme-Auditors"},
	}
	if len(resp.GetGroups()) != len(want) {
		t.Fatalf("OnboardTenant groups = %v, want %v", resp.GetGroups(), want)
	}
	for i, g := range resp.GetGroups() {
		if g.GetName() != want[i].name || g.GetId() != want[i].id {
			t.Errorf("group %d = %q/%q, want %q/%q", i, g.GetName(), g.GetId(), want[i].name, want[i].id)
		}
	}
	// Every request went through the host's client with the call's token.
	headers := okta.headers()
	if len(headers) == 0 || ct.count() != len(headers) {
		t.Fatalf("Okta saw %d requests, the host client carried %d; want the same, non-zero", len(headers), ct.count())
	}
	for _, h := range headers {
		if h != "SSWS "+serverTestToken {
			t.Fatalf("Okta saw Authorization %q, want the call's credential", h)
		}
	}
}

func TestServer_TokenComesFromEachCall(t *testing.T) {
	okta := &tokenCheckingOkta{want: serverTestToken, next: &mockOkta{t: t}}
	srv, _ := newTestServer(t, okta)

	if _, err := srv.OnboardTenant(context.Background(), onboardRequest()); err != nil {
		t.Fatalf("OnboardTenant with the accepted token: %v", err)
	}
	// A later call with another token is not served with the earlier one:
	// the provider keeps none.
	req := onboardRequest()
	req.Credential = &idpv1.ProviderCredential{ApiToken: "ssws-other"}
	before := len(okta.headers())
	resp, err := srv.OnboardTenant(context.Background(), req)
	wantCode(t, "OnboardTenant", resp, err, codes.Unauthenticated)
	if resp != nil {
		t.Errorf("OnboardTenant returned %v with its error", resp)
	}
	after := okta.headers()[before:]
	if len(after) == 0 {
		t.Fatal("the refused call reached Okta with no request")
	}
	for _, h := range after {
		if h != "SSWS ssws-other" {
			t.Fatalf("Okta saw Authorization %q, want the second call's credential", h)
		}
	}
}

func TestServer_OnboardTenantRefusesBadInput(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*idpv1.OnboardTenantRequest)
	}{
		{"no tenant", func(r *idpv1.OnboardTenantRequest) { r.TenantId = "" }},
		{"no credential", func(r *idpv1.OnboardTenantRequest) { r.Credential = nil }},
		{"empty token", func(r *idpv1.OnboardTenantRequest) { r.Credential = &idpv1.ProviderCredential{} }},
		{"no org", func(r *idpv1.OnboardTenantRequest) { r.Org = "" }},
		{"crafted org", func(r *idpv1.OnboardTenantRequest) { r.Org = "legit.okta.com@attacker.example" }},
		{"no app label", func(r *idpv1.OnboardTenantRequest) { r.AppLabel = "" }},
		{"no callback", func(r *idpv1.OnboardTenantRequest) { r.CallbackUrl = "" }},
		{"no groups", func(r *idpv1.OnboardTenantRequest) { r.Groups, r.SeedAdminGroup = nil, "" }},
		{"unnamed group", func(r *idpv1.OnboardTenantRequest) { r.Groups[1].Name = "" }},
		{"group named twice", func(r *idpv1.OnboardTenantRequest) { r.Groups[1].Name = r.Groups[0].Name }},
		{"seed group not in groups", func(r *idpv1.OnboardTenantRequest) { r.SeedAdminGroup = "Acme Others" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ct := newTestServer(t, &mockOkta{t: t})
			req := onboardRequest()
			tc.mutate(req)
			resp, err := srv.OnboardTenant(context.Background(), req)
			wantCode(t, "OnboardTenant", resp, err, codes.InvalidArgument)
			if n := ct.count(); n != 0 {
				t.Errorf("a refused request sent %d requests to Okta, want none", n)
			}
		})
	}
}

func TestServer_OnboardTenantMapsOktaFailures(t *testing.T) {
	cases := []struct {
		name string
		okta http.Handler
		want codes.Code
	}{
		{"group create forbidden", &mockOkta{groupCreateErr: true}, codes.PermissionDenied},
		{"app create rejected", &mockOkta{appCreateFail: true}, codes.FailedPrecondition},
		{"okta down", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeOktaErr(w, http.StatusInternalServerError, "E0000009", "Internal Server Error")
		}), codes.Unavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if m, ok := tc.okta.(*mockOkta); ok {
				m.t = t
			}
			srv, _ := newTestServer(t, tc.okta)
			resp, err := srv.OnboardTenant(context.Background(), onboardRequest())
			wantCode(t, "OnboardTenant", resp, err, tc.want)
			if resp != nil {
				t.Errorf("OnboardTenant returned %v with its error", resp)
			}
			if !strings.Contains(err.Error(), `org "acme"`) {
				t.Errorf("error %q does not name the org", err)
			}
		})
	}
}

func TestServer_OnboardTenantKeepsCancellation(t *testing.T) {
	srv, _ := newTestServer(t, &mockOkta{t: t})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, err := srv.OnboardTenant(ctx, onboardRequest())
	wantCode(t, "OnboardTenant", resp, err, codes.Canceled)
}

func TestServer_HealthThroughContract(t *testing.T) {
	okta := &tokenCheckingOkta{want: serverTestToken, next: &mockOkta{t: t}}
	srv, ct := newTestServer(t, okta)
	var provider idpv1.IdentityProviderServer = srv

	resp, err := provider.Health(context.Background(), &idpv1.HealthRequest{
		Org: "acme", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
	})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_HEALTHY || resp.GetDetail() != "" {
		t.Fatalf("Health = %v (%q), want HEALTHY with no detail", resp.GetStatus(), resp.GetDetail())
	}
	if ct.count() != 1 {
		t.Errorf("Health sent %d requests through the host client, want 1", ct.count())
	}
}

func TestServer_HealthRefusals(t *testing.T) {
	cases := []struct {
		name string
		req  *idpv1.HealthRequest
		want codes.Code
	}{
		{"no credential", &idpv1.HealthRequest{Org: "acme"}, codes.InvalidArgument},
		{"crafted org", &idpv1.HealthRequest{Org: "a.b/c", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken}}, codes.InvalidArgument},
		{"wrong token", &idpv1.HealthRequest{Org: "acme", Credential: &idpv1.ProviderCredential{ApiToken: "ssws-wrong"}}, codes.Unauthenticated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, &tokenCheckingOkta{want: serverTestToken, next: &mockOkta{t: t}})
			resp, err := srv.Health(context.Background(), tc.req)
			wantCode(t, "Health", resp, err, tc.want)
		})
	}
}

func TestServer_HealthReportsUnreachableOktaUnhealthy(t *testing.T) {
	ts := httptest.NewServer(&mockOkta{t: t})
	ts.Close() // nothing listens: the org cannot be reached
	srv, err := NewServer(&http.Client{Transport: &testTransport{server: ts}, Timeout: 5 * time.Second}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	resp, err := srv.Health(context.Background(), &idpv1.HealthRequest{
		Org: "acme", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
	})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_UNHEALTHY || resp.GetDetail() == "" {
		t.Fatalf("Health = %v (%q), want UNHEALTHY with a detail", resp.GetStatus(), resp.GetDetail())
	}
	if strings.Contains(resp.GetDetail(), serverTestToken) {
		t.Fatalf("Health detail %q carries the credential", resp.GetDetail())
	}
}

func TestServer_HealthReportsOktaErrorUnhealthy(t *testing.T) {
	srv, _ := newTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeOktaErr(w, http.StatusServiceUnavailable, "E0000010", "Service is in read only mode")
	}))
	resp, err := srv.Health(context.Background(), &idpv1.HealthRequest{
		Org: "acme", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
	})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_UNHEALTHY || !strings.Contains(resp.GetDetail(), "read only mode") {
		t.Fatalf("Health = %v (%q), want UNHEALTHY naming Okta's error", resp.GetStatus(), resp.GetDetail())
	}
}

func TestServer_HealthKeepsCancellation(t *testing.T) {
	srv, _ := newTestServer(t, &mockOkta{t: t})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp, err := srv.Health(ctx, &idpv1.HealthRequest{
		Org: "acme", Credential: &idpv1.ProviderCredential{ApiToken: serverTestToken},
	})
	wantCode(t, "Health", resp, err, codes.Canceled)
}

func TestServer_UnservedCallsRefused(t *testing.T) {
	srv, ct := newTestServer(t, &mockOkta{t: t})
	ctx := context.Background()
	cred := &idpv1.ProviderCredential{ApiToken: serverTestToken}

	resp, err := srv.VerifyLogin(ctx, &idpv1.VerifyLoginRequest{TenantId: "tenant-a", Org: "acme"})
	wantCode(t, "VerifyLogin with no login", resp, err, codes.InvalidArgument)

	resp, err = srv.VerifyLogin(ctx, &idpv1.VerifyLoginRequest{
		TenantId: "tenant-a", Org: "acme",
		Login: &idpv1.VerifyLoginRequest_Oidc{Oidc: &idpv1.OidcLogin{Issuer: "https://acme.okta.com", ClientId: "client-1", IdToken: "a.b.c", Nonce: "n"}},
	})
	wantCode(t, "VerifyLogin", resp, err, codes.Unimplemented)

	off, err := srv.OffboardTenant(ctx, &idpv1.OffboardTenantRequest{TenantId: "tenant-a", Org: "acme", ClientId: "client-1", Credential: cred})
	wantCode(t, "OffboardTenant", off, err, codes.Unimplemented)

	if n := ct.count(); n != 0 {
		t.Errorf("refused calls sent %d requests to Okta, want none", n)
	}
}
