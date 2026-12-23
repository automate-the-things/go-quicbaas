// Package idptest holds a second identity provider written as a test double,
// and the contract suite every provider passes (SPEC row identity-provider,
// docs/plans/3808.md slice 1).
//
// Provider implements the generated IdentityProviderServer in memory: it
// onboards and offboards tenants, issues logins a test hands to VerifyLogin,
// and reports health. It refuses every call whose credential is missing or is
// not the one it was built with, and every login it did not issue for the
// tenant, so tests that pass through it pass through the contract's refusals
// too.
package idptest

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// IssuerBase is the issuer prefix of the double; a tenant's issuer is
// IssuerBase followed by its org.
const IssuerBase = "https://idptest.invalid/"

// Provider is an in-memory identity provider. Build it with New; it is safe
// for concurrent use.
type Provider struct {
	token string

	mu        sync.Mutex
	tenants   map[string]*tenant // by tenant ID
	logins    map[string]*login  // by ID token or SAML assertion
	unhealthy string             // non-empty: Health reports this detail
}

type tenant struct {
	org          string
	issuer       string
	clientID     string
	clientSecret string
	groups       []*idpv1.ProvisionedGroup
}

type login struct {
	tenantID  string
	saml      bool
	nonce     string // OIDC
	audience  string // SAML
	requestID string // SAML
	claims    *idpv1.VerifiedClaims
}

var _ idpv1.IdentityProviderServer = (*Provider)(nil)

// New returns a provider that accepts only apiToken as its credential. It
// panics on an empty token: a double that accepts no credential would let
// a missing-credential path pass.
func New(apiToken string) *Provider {
	if apiToken == "" {
		panic("idptest: New needs a non-empty API token")
	}
	return &Provider{
		token:   apiToken,
		tenants: map[string]*tenant{},
		logins:  map[string]*login{},
	}
}

// SetUnhealthy makes Health report UNHEALTHY with detail; an empty detail
// makes it healthy again.
func (p *Provider) SetUnhealthy(detail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unhealthy = detail
}

// Onboarded reports whether tenantID is onboarded.
func (p *Provider) Onboarded(tenantID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.tenants[tenantID]
	return ok
}

// IssueOIDCLogin issues an ID token for an onboarded tenant that VerifyLogin
// accepts with the tenant's issuer and client ID and nonce. The verified
// claims are claims with the tenant's issuer; claims must name a subject.
func (p *Provider) IssueOIDCLogin(tenantID, nonce string, claims *idpv1.VerifiedClaims) (string, error) {
	return p.issue(tenantID, &login{nonce: nonce, claims: claims})
}

// IssueSAMLLogin issues a SAML assertion for an onboarded tenant that
// VerifyLogin accepts with audience and requestID. The verified claims are
// claims with the tenant's issuer; claims must name a subject.
func (p *Provider) IssueSAMLLogin(tenantID, audience, requestID string, claims *idpv1.VerifiedClaims) ([]byte, error) {
	tok, err := p.issue(tenantID, &login{saml: true, audience: audience, requestID: requestID, claims: claims})
	if err != nil {
		return nil, err
	}
	return []byte(tok), nil
}

func (p *Provider) issue(tenantID string, l *login) (string, error) {
	if l.claims == nil || l.claims.GetSubject() == "" {
		return "", fmt.Errorf("idptest: issue login for tenant %q: claims name no subject", tenantID)
	}
	tok, err := randomHex("login-")
	if err != nil {
		return "", fmt.Errorf("idptest: issue login for tenant %q: %w", tenantID, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.tenants[tenantID]
	if !ok {
		return "", fmt.Errorf("idptest: issue login: tenant %q is not onboarded", tenantID)
	}
	c, _ := proto.Clone(l.claims).(*idpv1.VerifiedClaims)
	c.Issuer = t.issuer
	l.claims = c
	l.tenantID = tenantID
	p.logins[tok] = l
	return tok, nil
}

// checkCredential refuses a missing credential with InvalidArgument and a
// wrong one with Unauthenticated.
func (p *Provider) checkCredential(c *idpv1.ProviderCredential) error {
	if c.GetApiToken() == "" {
		return status.Error(codes.InvalidArgument, "idptest: credential is required")
	}
	if subtle.ConstantTimeCompare([]byte(c.GetApiToken()), []byte(p.token)) != 1 {
		return status.Error(codes.Unauthenticated, "idptest: credential is not accepted")
	}
	return nil
}

// VerifyLogin verifies a login the double issued for the request's tenant.
func (p *Provider) VerifyLogin(_ context.Context, req *idpv1.VerifyLoginRequest) (*idpv1.VerifyLoginResponse, error) {
	if req.GetTenantId() == "" {
		return nil, status.Error(codes.InvalidArgument, "idptest: tenant_id is required")
	}
	var key string
	switch l := req.GetLogin().(type) {
	case *idpv1.VerifyLoginRequest_Oidc:
		key = l.Oidc.GetIdToken()
	case *idpv1.VerifyLoginRequest_Saml:
		key = string(l.Saml.GetAssertion())
	default:
		return nil, status.Error(codes.InvalidArgument, "idptest: login is required")
	}
	if key == "" {
		return nil, status.Error(codes.InvalidArgument, "idptest: login carries no token or assertion")
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.tenants[req.GetTenantId()]
	if !ok || t.org != req.GetOrg() {
		return nil, status.Errorf(codes.Unauthenticated, "idptest: tenant %q is not onboarded at org %q", req.GetTenantId(), req.GetOrg())
	}
	l, ok := p.logins[key]
	if !ok || l.tenantID != req.GetTenantId() {
		return nil, status.Error(codes.Unauthenticated, "idptest: login was not issued for this tenant")
	}
	switch r := req.GetLogin().(type) {
	case *idpv1.VerifyLoginRequest_Oidc:
		if l.saml || r.Oidc.GetIssuer() != t.issuer || r.Oidc.GetClientId() != t.clientID || r.Oidc.GetNonce() != l.nonce {
			return nil, status.Error(codes.Unauthenticated, "idptest: ID token does not match the expected issuer, client ID or nonce")
		}
	case *idpv1.VerifyLoginRequest_Saml:
		if !l.saml || r.Saml.GetAudience() != l.audience || r.Saml.GetRequestId() != l.requestID {
			return nil, status.Error(codes.Unauthenticated, "idptest: assertion does not match the expected audience or request ID")
		}
	}
	c, _ := proto.Clone(l.claims).(*idpv1.VerifiedClaims)
	return &idpv1.VerifyLoginResponse{Claims: c}, nil
}

// OnboardTenant creates the tenant's application and groups, or returns the
// ones it created before for the same org.
func (p *Provider) OnboardTenant(_ context.Context, req *idpv1.OnboardTenantRequest) (*idpv1.OnboardTenantResponse, error) {
	if err := p.checkCredential(req.GetCredential()); err != nil {
		return nil, err
	}
	if err := validateOnboard(req); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.tenants[req.GetTenantId()]; ok {
		if t.org != req.GetOrg() {
			return nil, status.Errorf(codes.FailedPrecondition, "idptest: tenant %q is onboarded at another org", req.GetTenantId())
		}
		return t.response(), nil
	}
	clientID, err := randomHex("client-")
	if err != nil {
		return nil, status.Errorf(codes.Internal, "idptest: onboard tenant %q: %v", req.GetTenantId(), err)
	}
	secret, err := randomHex("secret-")
	if err != nil {
		return nil, status.Errorf(codes.Internal, "idptest: onboard tenant %q: %v", req.GetTenantId(), err)
	}
	t := &tenant{
		org:          req.GetOrg(),
		issuer:       IssuerBase + req.GetOrg(),
		clientID:     clientID,
		clientSecret: secret,
	}
	for i, g := range req.GetGroups() {
		t.groups = append(t.groups, &idpv1.ProvisionedGroup{Name: g.GetName(), Id: fmt.Sprintf("%s-grp-%d", clientID, i)})
	}
	p.tenants[req.GetTenantId()] = t
	return t.response(), nil
}

func validateOnboard(req *idpv1.OnboardTenantRequest) error {
	switch {
	case req.GetTenantId() == "":
		return status.Error(codes.InvalidArgument, "idptest: tenant_id is required")
	case req.GetOrg() == "":
		return status.Error(codes.InvalidArgument, "idptest: org is required")
	case req.GetAppLabel() == "":
		return status.Error(codes.InvalidArgument, "idptest: app_label is required")
	case len(req.GetGroups()) == 0:
		return status.Error(codes.InvalidArgument, "idptest: at least one group is required")
	}
	seen := map[string]bool{}
	for _, g := range req.GetGroups() {
		if g.GetName() == "" {
			return status.Error(codes.InvalidArgument, "idptest: a group has no name")
		}
		if seen[g.GetName()] {
			return status.Errorf(codes.InvalidArgument, "idptest: group %q is named twice", g.GetName())
		}
		seen[g.GetName()] = true
	}
	if s := req.GetSeedAdminGroup(); s != "" && !seen[s] {
		return status.Errorf(codes.InvalidArgument, "idptest: seed_admin_group %q is not one of the groups", s)
	}
	return nil
}

func (t *tenant) response() *idpv1.OnboardTenantResponse {
	groups := make([]*idpv1.ProvisionedGroup, 0, len(t.groups))
	for _, g := range t.groups {
		c, _ := proto.Clone(g).(*idpv1.ProvisionedGroup)
		groups = append(groups, c)
	}
	return &idpv1.OnboardTenantResponse{
		Issuer:       t.issuer,
		ClientId:     t.clientID,
		ClientSecret: t.clientSecret,
		Groups:       groups,
	}
}

// OffboardTenant removes the tenant's application, its groups and every
// login issued for it. It refuses a tenant that is not onboarded with
// NotFound and a client ID that is not the tenant's application with
// InvalidArgument.
func (p *Provider) OffboardTenant(_ context.Context, req *idpv1.OffboardTenantRequest) (*idpv1.OffboardTenantResponse, error) {
	if err := p.checkCredential(req.GetCredential()); err != nil {
		return nil, err
	}
	if req.GetTenantId() == "" {
		return nil, status.Error(codes.InvalidArgument, "idptest: tenant_id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t, ok := p.tenants[req.GetTenantId()]
	if !ok || t.org != req.GetOrg() {
		return nil, status.Errorf(codes.NotFound, "idptest: tenant %q is not onboarded at org %q", req.GetTenantId(), req.GetOrg())
	}
	if req.GetClientId() != t.clientID {
		return nil, status.Errorf(codes.InvalidArgument, "idptest: client_id does not name tenant %q's application", req.GetTenantId())
	}
	delete(p.tenants, req.GetTenantId())
	for k, l := range p.logins {
		if l.tenantID == req.GetTenantId() {
			delete(p.logins, k)
		}
	}
	return &idpv1.OffboardTenantResponse{}, nil
}

// Health reports HEALTHY unless SetUnhealthy set a detail.
func (p *Provider) Health(_ context.Context, req *idpv1.HealthRequest) (*idpv1.HealthResponse, error) {
	if err := p.checkCredential(req.GetCredential()); err != nil {
		return nil, err
	}
	if req.GetOrg() == "" {
		return nil, status.Error(codes.InvalidArgument, "idptest: org is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unhealthy != "" {
		return &idpv1.HealthResponse{Status: idpv1.HealthStatus_HEALTH_STATUS_UNHEALTHY, Detail: p.unhealthy}, nil
	}
	return &idpv1.HealthResponse{Status: idpv1.HealthStatus_HEALTH_STATUS_HEALTHY}, nil
}

func randomHex(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return prefix + hex.EncodeToString(b), nil
}
