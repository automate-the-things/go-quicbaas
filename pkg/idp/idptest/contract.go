package idptest

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// Harness is what RunContract needs of a provider under test.
type Harness struct {
	// Server is the provider under test.
	Server idpv1.IdentityProviderServer

	// Credential is the credential the provider accepts.
	Credential *idpv1.ProviderCredential

	// Org is the organisation at the provider the suite onboards tenants in.
	Org string

	// Login returns a login the provider accepts for tenantID once onboarding
	// returned onboarded, and the claims VerifyLogin must return for it. Nil
	// skips the login cases.
	Login func(t *testing.T, tenantID string, onboarded *idpv1.OnboardTenantResponse) (*idpv1.VerifyLoginRequest, *idpv1.VerifiedClaims)
}

var tenantSeq atomic.Uint64

func (h Harness) tenantID(name string) string {
	return fmt.Sprintf("contract-%s-%d", name, tenantSeq.Add(1))
}

func (h Harness) onboardRequest(tenantID string) *idpv1.OnboardTenantRequest {
	return &idpv1.OnboardTenantRequest{
		TenantId:    tenantID,
		Org:         h.Org,
		AppLabel:    "contract-" + tenantID,
		CallbackUrl: "https://app.invalid/callback",
		AppUrl:      "https://app.invalid",
		Groups: []*idpv1.GroupSpec{
			{Name: "contract-admins", Description: "administrators"},
			{Name: "contract-members", Description: "members"},
		},
		SeedAdminGroup: "contract-admins",
		Credential:     h.Credential,
	}
}

func (h Harness) onboard(t *testing.T, tenantID string) *idpv1.OnboardTenantResponse {
	t.Helper()
	resp, err := h.Server.OnboardTenant(context.Background(), h.onboardRequest(tenantID))
	if err != nil {
		t.Fatalf("OnboardTenant(%s): %v", tenantID, err)
	}
	return resp
}

// RunContract runs the identity provider contract against h: every provider,
// and the double in this package, passes it.
func RunContract(t *testing.T, h Harness) {
	t.Helper()
	if h.Server == nil || h.Credential.GetApiToken() == "" || h.Org == "" {
		t.Fatal("idptest: RunContract needs a server, a credential and an org")
	}
	ctx := context.Background()

	t.Run("OnboardReturnsAppAndGroups", func(t *testing.T) {
		resp := h.onboard(t, h.tenantID("onboard"))
		if resp.GetIssuer() == "" || resp.GetClientId() == "" || resp.GetClientSecret() == "" {
			t.Fatalf("OnboardTenant returned issuer %q, client ID %q and a secret of %d bytes; want all set",
				resp.GetIssuer(), resp.GetClientId(), len(resp.GetClientSecret()))
		}
		var names []string
		for _, g := range resp.GetGroups() {
			if g.GetId() == "" {
				t.Errorf("group %q has no provider ID", g.GetName())
			}
			names = append(names, g.GetName())
		}
		slices.Sort(names)
		if want := []string{"contract-admins", "contract-members"}; !slices.Equal(names, want) {
			t.Errorf("OnboardTenant groups = %v, want %v", names, want)
		}
	})

	t.Run("OnboardRefusesMissingCredential", func(t *testing.T) {
		req := h.onboardRequest(h.tenantID("nocred"))
		req.Credential = nil
		resp, err := h.Server.OnboardTenant(ctx, req)
		wantRefused(t, "OnboardTenant", resp, err, codes.InvalidArgument, codes.Unauthenticated)
	})

	t.Run("OnboardRefusesWrongCredential", func(t *testing.T) {
		req := h.onboardRequest(h.tenantID("badcred"))
		req.Credential = &idpv1.ProviderCredential{ApiToken: h.Credential.GetApiToken() + "-wrong"}
		resp, err := h.Server.OnboardTenant(ctx, req)
		wantRefused(t, "OnboardTenant", resp, err, codes.Unauthenticated, codes.PermissionDenied)
	})

	t.Run("OnboardRefusesMissingTenant", func(t *testing.T) {
		req := h.onboardRequest("")
		resp, err := h.Server.OnboardTenant(ctx, req)
		wantRefused(t, "OnboardTenant", resp, err, codes.InvalidArgument)
	})

	t.Run("OnboardRefusesNoGroups", func(t *testing.T) {
		req := h.onboardRequest(h.tenantID("nogroups"))
		req.Groups, req.SeedAdminGroup = nil, ""
		resp, err := h.Server.OnboardTenant(ctx, req)
		wantRefused(t, "OnboardTenant", resp, err, codes.InvalidArgument)
	})

	t.Run("HealthReportsHealthy", func(t *testing.T) {
		resp, err := h.Server.Health(ctx, &idpv1.HealthRequest{Org: h.Org, Credential: h.Credential})
		if err != nil {
			t.Fatalf("Health: %v", err)
		}
		if resp.GetStatus() != idpv1.HealthStatus_HEALTH_STATUS_HEALTHY {
			t.Fatalf("Health = %v (%q), want HEALTHY", resp.GetStatus(), resp.GetDetail())
		}
	})

	t.Run("HealthRefusesMissingCredential", func(t *testing.T) {
		resp, err := h.Server.Health(ctx, &idpv1.HealthRequest{Org: h.Org})
		wantRefused(t, "Health", resp, err, codes.InvalidArgument, codes.Unauthenticated)
	})

	t.Run("OffboardRemovesTenant", func(t *testing.T) {
		tenantID := h.tenantID("offboard")
		on := h.onboard(t, tenantID)
		req := &idpv1.OffboardTenantRequest{
			TenantId: tenantID, Org: h.Org, ClientId: on.GetClientId(), Groups: on.GetGroups(), Credential: h.Credential,
		}
		if _, err := h.Server.OffboardTenant(ctx, req); err != nil {
			t.Fatalf("OffboardTenant: %v", err)
		}
		// The application is gone, so its client ID names none.
		resp, err := h.Server.OffboardTenant(ctx, req)
		wantRefused(t, "second OffboardTenant", resp, err, codes.NotFound)
	})

	t.Run("OffboardRefusesUnknownClientID", func(t *testing.T) {
		tenantID := h.tenantID("offclient")
		on := h.onboard(t, tenantID)
		req := &idpv1.OffboardTenantRequest{
			TenantId: tenantID, Org: h.Org, ClientId: on.GetClientId() + "-other", Groups: on.GetGroups(), Credential: h.Credential,
		}
		resp, err := h.Server.OffboardTenant(ctx, req)
		wantRefused(t, "OffboardTenant", resp, err, codes.NotFound, codes.InvalidArgument)
		// The refusal removed nothing: the tenant can still be offboarded.
		req.ClientId = on.GetClientId()
		if _, err := h.Server.OffboardTenant(ctx, req); err != nil {
			t.Fatalf("OffboardTenant after the refusal: %v", err)
		}
	})

	t.Run("OffboardRefusesMissingTenant", func(t *testing.T) {
		on := h.onboard(t, h.tenantID("offnotenant"))
		resp, err := h.Server.OffboardTenant(ctx, &idpv1.OffboardTenantRequest{
			Org: h.Org, ClientId: on.GetClientId(), Groups: on.GetGroups(), Credential: h.Credential,
		})
		wantRefused(t, "OffboardTenant", resp, err, codes.InvalidArgument)
	})

	t.Run("OffboardRefusesMissingCredential", func(t *testing.T) {
		tenantID := h.tenantID("offnocred")
		on := h.onboard(t, tenantID)
		resp, err := h.Server.OffboardTenant(ctx, &idpv1.OffboardTenantRequest{
			TenantId: tenantID, Org: h.Org, ClientId: on.GetClientId(), Groups: on.GetGroups(),
		})
		wantRefused(t, "OffboardTenant", resp, err, codes.InvalidArgument, codes.Unauthenticated)
	})

	t.Run("VerifyLoginRefusesNoLogin", func(t *testing.T) {
		resp, err := h.Server.VerifyLogin(ctx, &idpv1.VerifyLoginRequest{TenantId: h.tenantID("nologin"), Org: h.Org})
		wantRefused(t, "VerifyLogin", resp, err, codes.InvalidArgument)
	})

	if h.Login == nil {
		return
	}

	t.Run("VerifyLoginReturnsClaims", func(t *testing.T) {
		tenantID := h.tenantID("login")
		req, want := h.Login(t, tenantID, h.onboard(t, tenantID))
		resp, err := h.Server.VerifyLogin(ctx, req)
		if err != nil {
			t.Fatalf("VerifyLogin: %v", err)
		}
		if !proto.Equal(resp.GetClaims(), want) {
			t.Fatalf("VerifyLogin claims = %v, want %v", resp.GetClaims(), want)
		}
	})

	t.Run("VerifyLoginRefusesTamperedLogin", func(t *testing.T) {
		tenantID := h.tenantID("tamper")
		req, _ := h.Login(t, tenantID, h.onboard(t, tenantID))
		switch l := req.GetLogin().(type) {
		case *idpv1.VerifyLoginRequest_Oidc:
			l.Oidc.IdToken = flipLast(l.Oidc.GetIdToken())
		case *idpv1.VerifyLoginRequest_Saml:
			l.Saml.Assertion = []byte(flipLast(string(l.Saml.GetAssertion())))
		default:
			t.Fatalf("Login returned a request with no login: %v", req)
		}
		resp, err := h.Server.VerifyLogin(ctx, req)
		wantRefused(t, "VerifyLogin", resp, err, codes.Unauthenticated, codes.InvalidArgument)
	})

	t.Run("VerifyLoginRefusesWrongNonceOrRequest", func(t *testing.T) {
		tenantID := h.tenantID("nonce")
		req, _ := h.Login(t, tenantID, h.onboard(t, tenantID))
		switch l := req.GetLogin().(type) {
		case *idpv1.VerifyLoginRequest_Oidc:
			l.Oidc.Nonce += "-other"
		case *idpv1.VerifyLoginRequest_Saml:
			l.Saml.RequestId += "-other"
		}
		resp, err := h.Server.VerifyLogin(ctx, req)
		wantRefused(t, "VerifyLogin", resp, err, codes.Unauthenticated)
	})

	t.Run("VerifyLoginRefusesAnotherTenant", func(t *testing.T) {
		owner, other := h.tenantID("owner"), h.tenantID("other")
		req, _ := h.Login(t, owner, h.onboard(t, owner))
		h.onboard(t, other)
		req.TenantId = other
		resp, err := h.Server.VerifyLogin(ctx, req)
		wantRefused(t, "VerifyLogin", resp, err, codes.Unauthenticated, codes.PermissionDenied)
	})
}

// wantRefused fails t unless err is a status error with one of codes and
// resp is nil.
func wantRefused(t *testing.T, call string, resp proto.Message, err error, want ...codes.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded with %v, want it refused with one of %v", call, resp, want)
	}
	if resp != nil && !isNilMessage(resp) {
		t.Errorf("%s returned %v with its error, want no response", call, resp)
	}
	if got := status.Code(err); !slices.Contains(want, got) {
		t.Errorf("%s refused with %v (%v), want one of %v", call, got, err, want)
	}
}

func isNilMessage(m proto.Message) bool {
	return m == nil || !m.ProtoReflect().IsValid()
}

func flipLast(s string) string {
	if s == "" {
		return "x"
	}
	b := []byte(s)
	b[len(b)-1] ^= 0x01
	return string(b)
}
