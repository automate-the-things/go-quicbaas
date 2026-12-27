package idptest

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

const testToken = "idptest-token"

func oidcLogin(p *Provider) func(*testing.T, string, *idpv1.OnboardTenantResponse) (*idpv1.VerifyLoginRequest, *idpv1.VerifiedClaims) {
	return func(t *testing.T, tenantID string, on *idpv1.OnboardTenantResponse) (*idpv1.VerifyLoginRequest, *idpv1.VerifiedClaims) {
		t.Helper()
		claims := &idpv1.VerifiedClaims{Subject: "user-" + tenantID, Email: "u@example.test", EmailVerified: true, Groups: []string{"contract-members"}}
		tok, err := p.IssueOIDCLogin(tenantID, "nonce-1", claims)
		if err != nil {
			t.Fatalf("IssueOIDCLogin: %v", err)
		}
		want, _ := proto.Clone(claims).(*idpv1.VerifiedClaims)
		want.Issuer = on.GetIssuer()
		return &idpv1.VerifyLoginRequest{
			TenantId: tenantID,
			Org:      "acme",
			Login: &idpv1.VerifyLoginRequest_Oidc{Oidc: &idpv1.OidcLogin{
				Issuer: on.GetIssuer(), ClientId: on.GetClientId(), IdToken: tok, Nonce: "nonce-1",
			}},
		}, want
	}
}

func samlLogin(p *Provider) func(*testing.T, string, *idpv1.OnboardTenantResponse) (*idpv1.VerifyLoginRequest, *idpv1.VerifiedClaims) {
	return func(t *testing.T, tenantID string, on *idpv1.OnboardTenantResponse) (*idpv1.VerifyLoginRequest, *idpv1.VerifiedClaims) {
		t.Helper()
		claims := &idpv1.VerifiedClaims{Subject: "saml-" + tenantID, Groups: []string{"contract-admins"}}
		a, err := p.IssueSAMLLogin(tenantID, "urn:sp", "req-1", claims)
		if err != nil {
			t.Fatalf("IssueSAMLLogin: %v", err)
		}
		want, _ := proto.Clone(claims).(*idpv1.VerifiedClaims)
		want.Issuer = on.GetIssuer()
		return &idpv1.VerifyLoginRequest{
			TenantId: tenantID,
			Org:      "acme",
			Login:    &idpv1.VerifyLoginRequest_Saml{Saml: &idpv1.SamlLogin{Assertion: a, Audience: "urn:sp", RequestId: "req-1"}},
		}, want
	}
}

func TestProvider_ContractOIDC(t *testing.T) {
	p := New(testToken)
	RunContract(t, Harness{Server: p, Credential: &idpv1.ProviderCredential{ApiToken: testToken}, Org: "acme", Login: oidcLogin(p)})
}

func TestProvider_ContractSAML(t *testing.T) {
	p := New(testToken)
	RunContract(t, Harness{Server: p, Credential: &idpv1.ProviderCredential{ApiToken: testToken}, Org: "acme", Login: samlLogin(p)})
}

func onboard(t *testing.T, p *Provider, tenantID string) *idpv1.OnboardTenantResponse {
	t.Helper()
	h := Harness{Server: p, Credential: &idpv1.ProviderCredential{ApiToken: testToken}, Org: "acme"}
	return h.onboard(t, tenantID)
}

func TestProvider_OnboardIsIdempotentPerOrg(t *testing.T) {
	p := New(testToken)
	first := onboard(t, p, "t1")
	again := onboard(t, p, "t1")
	if !proto.Equal(first, again) {
		t.Fatalf("second OnboardTenant = %v, want the first result %v", again, first)
	}
	req := Harness{Credential: &idpv1.ProviderCredential{ApiToken: testToken}, Org: "other"}.onboardRequest("t1")
	_, err := p.OnboardTenant(context.Background(), req)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("OnboardTenant at another org = %v, want FailedPrecondition", err)
	}
}

func TestProvider_OnboardRefusesUnknownSeedGroup(t *testing.T) {
	p := New(testToken)
	req := Harness{Credential: &idpv1.ProviderCredential{ApiToken: testToken}, Org: "acme"}.onboardRequest("t1")
	req.SeedAdminGroup = "nobody"
	if _, err := p.OnboardTenant(context.Background(), req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("OnboardTenant = %v, want InvalidArgument", err)
	}
	if p.Onboarded("t1") {
		t.Fatal("a refused OnboardTenant onboarded the tenant")
	}
}

func TestProvider_OffboardRemovesTenantAndLogins(t *testing.T) {
	p := New(testToken)
	on := onboard(t, p, "t1")
	req, _ := oidcLogin(p)(t, "t1", on)
	cred := &idpv1.ProviderCredential{ApiToken: testToken}

	_, err := p.OffboardTenant(context.Background(), &idpv1.OffboardTenantRequest{TenantId: "t1", Org: "acme", ClientId: "not-the-app", Credential: cred})
	if status.Code(err) != codes.InvalidArgument || !p.Onboarded("t1") {
		t.Fatalf("OffboardTenant with a foreign client ID = %v (onboarded %v), want InvalidArgument and the tenant kept", err, p.Onboarded("t1"))
	}
	if _, err := p.OffboardTenant(context.Background(), &idpv1.OffboardTenantRequest{TenantId: "t1", Org: "acme", ClientId: on.GetClientId(), Credential: cred}); err != nil {
		t.Fatalf("OffboardTenant: %v", err)
	}
	if p.Onboarded("t1") {
		t.Fatal("tenant still onboarded after OffboardTenant")
	}
	if _, err := p.VerifyLogin(context.Background(), req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("VerifyLogin after offboarding = %v, want Unauthenticated", err)
	}
	_, err = p.OffboardTenant(context.Background(), &idpv1.OffboardTenantRequest{TenantId: "t1", Org: "acme", ClientId: on.GetClientId(), Credential: cred})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("second OffboardTenant = %v, want NotFound", err)
	}
}

func TestProvider_VerifyLoginRefusesOtherKindAndOrg(t *testing.T) {
	p := New(testToken)
	on := onboard(t, p, "t1")
	req, _ := oidcLogin(p)(t, "t1", on)
	tok := req.GetOidc().GetIdToken()

	// An OIDC token presented as a SAML assertion is refused.
	saml := &idpv1.VerifyLoginRequest{TenantId: "t1", Org: "acme", Login: &idpv1.VerifyLoginRequest_Saml{Saml: &idpv1.SamlLogin{Assertion: []byte(tok)}}}
	if _, err := p.VerifyLogin(context.Background(), saml); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("VerifyLogin of an ID token as SAML = %v, want Unauthenticated", err)
	}
	// The right token at another org is refused.
	req.Org = "other"
	if _, err := p.VerifyLogin(context.Background(), req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("VerifyLogin at another org = %v, want Unauthenticated", err)
	}
	// The wrong client ID is refused.
	req.Org = "acme"
	req.GetOidc().ClientId = "client-other"
	if _, err := p.VerifyLogin(context.Background(), req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("VerifyLogin with another client ID = %v, want Unauthenticated", err)
	}
}

func TestProvider_IssueRefusesUnknownTenantAndNoSubject(t *testing.T) {
	p := New(testToken)
	if _, err := p.IssueOIDCLogin("t1", "n", &idpv1.VerifiedClaims{Subject: "s"}); err == nil {
		t.Fatal("IssueOIDCLogin for a tenant not onboarded succeeded")
	}
	onboard(t, p, "t1")
	if _, err := p.IssueSAMLLogin("t1", "a", "r", &idpv1.VerifiedClaims{}); err == nil {
		t.Fatal("IssueSAMLLogin with no subject succeeded")
	}
}

func TestProvider_HealthReportsUnhealthy(t *testing.T) {
	p := New(testToken)
	cred := &idpv1.ProviderCredential{ApiToken: testToken}
	p.SetUnhealthy("org unreachable")
	resp, err := p.Health(context.Background(), &idpv1.HealthRequest{Org: "acme", Credential: cred})
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_UNHEALTHY || resp.GetDetail() != "org unreachable" {
		t.Fatalf("Health = %v, want UNHEALTHY with the detail", resp)
	}
	p.SetUnhealthy("")
	resp, err = p.Health(context.Background(), &idpv1.HealthRequest{Org: "acme", Credential: cred})
	if err != nil || resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_HEALTHY {
		t.Fatalf("Health after recovery = %v, %v; want HEALTHY", resp, err)
	}
}

func TestNew_PanicsOnEmptyToken(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(\"\") did not panic")
		}
	}()
	New("")
}
