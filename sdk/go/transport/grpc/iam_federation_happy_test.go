// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package grpc

import (
	"context"
	"sync"
	"testing"

	"google.golang.org/grpc"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// fakeFederationServer implements FederationServiceServer.
type fakeFederationServer struct {
	iampb.UnimplementedFederationServiceServer
	fail bool
}

func (f *fakeFederationServer) err() error { return failErr(f.fail) }

func sampleProvider() *iampb.ExternalProvider {
	return &iampb.ExternalProvider{
		Id: "pr1", TenantId: "t1", Name: "okta", Type: iampb.ProviderType_PROVIDER_TYPE_OIDC,
		Enabled: true, ClientId: "c1", IssuerUrl: "https://issuer", Scopes: []string{"openid"},
		AutoProvision: true, AllowLinking: true, DefaultRoles: []string{"user"},
		CreatedAt: iamTime(), UpdatedAt: iamTime(),
	}
}

func sampleFederatedIdentity() *iampb.FederatedIdentity {
	return &iampb.FederatedIdentity{
		Id: "fi1", UserId: "u1", TenantId: "t1", ProviderId: "pr1",
		ExternalId: "ext1", ExternalEmail: "a@b.c", ExternalName: "Alice",
		CreatedAt: iamTime(), LastLogin: iamTime(),
	}
}

func (f *fakeFederationServer) CreateProvider(context.Context, *iampb.CreateProviderRequest) (*iampb.ExternalProvider, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return sampleProvider(), nil
}
func (f *fakeFederationServer) GetProvider(context.Context, *iampb.GetProviderRequest) (*iampb.ExternalProvider, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return sampleProvider(), nil
}
func (f *fakeFederationServer) UpdateProvider(context.Context, *iampb.UpdateProviderRequest) (*iampb.ExternalProvider, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return sampleProvider(), nil
}
func (f *fakeFederationServer) DeleteProvider(context.Context, *iampb.DeleteProviderRequest) (*iampb.DeleteProviderResponse, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return &iampb.DeleteProviderResponse{}, nil
}
func (f *fakeFederationServer) ListProviders(context.Context, *iampb.ListProvidersRequest) (*iampb.ListProvidersResponse, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return &iampb.ListProvidersResponse{Providers: []*iampb.ExternalProvider{sampleProvider()}, Total: 1}, nil
}
func (f *fakeFederationServer) LinkAccount(context.Context, *iampb.LinkAccountRequest) (*iampb.LinkAccountResponse, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return &iampb.LinkAccountResponse{Success: true}, nil
}
func (f *fakeFederationServer) UnlinkAccount(context.Context, *iampb.UnlinkAccountRequest) (*iampb.UnlinkAccountResponse, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return &iampb.UnlinkAccountResponse{}, nil
}
func (f *fakeFederationServer) GetUserLinks(context.Context, *iampb.GetUserLinksRequest) (*iampb.GetUserLinksResponse, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return &iampb.GetUserLinksResponse{Identities: []*iampb.FederatedIdentity{sampleFederatedIdentity()}}, nil
}

func newFederationHandler(t *testing.T, fail bool) *iamHandler {
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterFederationServiceServer(s, &fakeFederationServer{fail: fail})
	})
	return newIAMHandler(srv.dial(t))
}

var iamFederationCases = []iamCase{
	{"CreateProvider", "quicbaas.IAM.Federation", "CreateProvider", map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "name": "okta", "type": "oidc", "scopes": []string{"openid"}}},
	{"GetProvider", "quicbaas.IAM.Federation", "GetProvider", map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1"}},
	{"UpdateProvider", "quicbaas.IAM.Federation", "UpdateProvider", map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "name": "okta2", "enabled": true}},
	{"DeleteProvider", "quicbaas.IAM.Federation", "DeleteProvider", map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1"}},
	{"ListProviders", "quicbaas.IAM.Federation", "ListProviders", map[string]interface{}{"tenant_id": "t1"}},
	// Identity service maps to FederationService.
	{"LinkIdentity", "quicbaas.IAM.Identity", "LinkIdentity", map[string]interface{}{"tenant_id": "t1", "user_id": "u1", "provider_id": "pr1", "auth_code": "code"}},
	{"UnlinkIdentity", "quicbaas.IAM.Identity", "UnlinkIdentity", map[string]interface{}{"tenant_id": "t1", "user_id": "u1", "provider_id": "pr1"}},
	{"ListUserIdentities", "quicbaas.IAM.Identity", "ListUserIdentities", map[string]interface{}{"tenant_id": "t1", "user_id": "u1"}},
}

func TestIAMFederation_Success(t *testing.T) {
	h := newFederationHandler(t, false)
	for _, tc := range iamFederationCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.handleRequest(context.Background(), tc.service, tc.method, tc.req)
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
		})
	}
}

func TestIAMFederation_ServerError(t *testing.T) {
	h := newFederationHandler(t, true)
	for _, tc := range iamFederationCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.handleRequest(context.Background(), tc.service, tc.method, tc.req)
			if err == nil {
				t.Fatalf("%s: expected error from failing server", tc.name)
			}
		})
	}
}

// TestIAMFederation_RefusesExplicitEmailDomains: the gRPC provider messages
// carry no allowed email domain list, so any explicit list, an empty one
// included, is refused instead of being dropped.
func TestIAMFederation_SendsEmailDomains(t *testing.T) {
	capture := &capturingFederationServer{}
	srv := newHandlerServer(t, func(s *grpc.Server) {
		iampb.RegisterFederationServiceServer(s, capture)
	})
	h := newIAMHandler(srv.dial(t))
	const svc = "quicbaas.IAM.Federation"
	ctx := context.Background()

	t.Run("typed create sends the list", func(t *testing.T) {
		opts := &cli.CreateProviderOptions{TenantID: "t1", ProviderID: "pr1", Name: "Okta", AllowLinking: true, AllowedEmailDomains: []string{"example.com", "example.org"}}
		if _, err := h.handleRequest(ctx, svc, "CreateProvider", opts); err != nil {
			t.Fatalf("CreateProvider = %v", err)
		}
		got := capture.lastCreate().GetAllowedEmailDomains()
		if len(got) != 2 || got[0] != "example.com" || got[1] != "example.org" {
			t.Fatalf("create sent domains %v, want [example.com example.org]", got)
		}
	})
	t.Run("map create sends the list", func(t *testing.T) {
		req := map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "name": "Okta", "allowed_email_domains": []string{"example.net"}}
		if _, err := h.handleRequest(ctx, svc, "CreateProvider", req); err != nil {
			t.Fatalf("CreateProvider = %v", err)
		}
		if got := capture.lastCreate().GetAllowedEmailDomains(); len(got) != 1 || got[0] != "example.net" {
			t.Fatalf("create sent domains %v, want [example.net]", got)
		}
	})
	t.Run("typed update without a list sends no field", func(t *testing.T) {
		if _, err := h.handleRequest(ctx, svc, "UpdateProvider", &cli.UpdateProviderOptions{TenantID: "t1", ProviderID: "pr1"}); err != nil {
			t.Fatalf("UpdateProvider = %v", err)
		}
		if got := capture.lastUpdate().GetAllowedEmailDomains(); got != nil {
			t.Fatalf("update sent %v, want no domain field", got)
		}
	})
	t.Run("typed update with an empty list sends an empty list", func(t *testing.T) {
		if _, err := h.handleRequest(ctx, svc, "UpdateProvider", &cli.UpdateProviderOptions{TenantID: "t1", ProviderID: "pr1", AllowedEmailDomains: []string{}}); err != nil {
			t.Fatalf("UpdateProvider = %v", err)
		}
		got := capture.lastUpdate().GetAllowedEmailDomains()
		if got == nil || len(got.GetDomains()) != 0 {
			t.Fatalf("update sent %v, want an empty EmailDomainList", got)
		}
	})
	t.Run("map update with an empty list sends an empty list", func(t *testing.T) {
		req := map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "allowed_email_domains": []string{}}
		if _, err := h.handleRequest(ctx, svc, "UpdateProvider", req); err != nil {
			t.Fatalf("UpdateProvider = %v", err)
		}
		got := capture.lastUpdate().GetAllowedEmailDomains()
		if got == nil || len(got.GetDomains()) != 0 {
			t.Fatalf("update sent %v, want an empty EmailDomainList", got)
		}
	})
	t.Run("typed update with a list sends it", func(t *testing.T) {
		if _, err := h.handleRequest(ctx, svc, "UpdateProvider", &cli.UpdateProviderOptions{TenantID: "t1", ProviderID: "pr1", AllowedEmailDomains: []string{"example.com"}}); err != nil {
			t.Fatalf("UpdateProvider = %v", err)
		}
		got := capture.lastUpdate().GetAllowedEmailDomains().GetDomains()
		if len(got) != 1 || got[0] != "example.com" {
			t.Fatalf("update sent domains %v, want [example.com]", got)
		}
	})
	t.Run("the response carries the list", func(t *testing.T) {
		resp, err := h.handleRequest(ctx, svc, "GetProvider", map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1"})
		if err != nil {
			t.Fatalf("GetProvider = %v", err)
		}
		p, ok := resp.(*cli.Provider)
		if !ok || len(p.AllowedEmailDomains) != 1 || p.AllowedEmailDomains[0] != "example.com" {
			t.Fatalf("GetProvider = %#v, want domains [example.com]", resp)
		}
	})
}

// TestIAMFederation_MalformedEmailDomainsRefused pins that a map request whose
// allowed_email_domains is present but not a list of strings is refused before
// the server is called, on create and on update: it must never become an
// empty list that clears the stored domains.
func TestIAMFederation_MalformedEmailDomainsRefused(t *testing.T) {
	const svc = "quicbaas.IAM.Federation"
	ctx := context.Background()
	cases := []struct {
		name  string
		value interface{}
	}{
		{"a string", "example.com"},
		{"a number", 42},
		{"nil", nil},
		{"a list holding a non-string", []interface{}{"example.com", 7}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &capturingFederationServer{}
			srv := newHandlerServer(t, func(s *grpc.Server) {
				iampb.RegisterFederationServiceServer(s, capture)
			})
			h := newIAMHandler(srv.dial(t))

			upd := map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "allowed_email_domains": tc.value}
			_, err := h.handleRequest(ctx, svc, "UpdateProvider", upd)
			if err == nil || !sdkerrors.IsInvalidInput(err) {
				t.Errorf("UpdateProvider err = %v, want an InvalidInput error", err)
			}
			if got := capture.lastUpdate(); got != nil {
				t.Errorf("server saw UpdateProvider %v, want none", got)
			}

			create := map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "name": "Okta", "allowed_email_domains": tc.value}
			_, err = h.handleRequest(ctx, svc, "CreateProvider", create)
			if err == nil || !sdkerrors.IsInvalidInput(err) {
				t.Errorf("CreateProvider err = %v, want an InvalidInput error", err)
			}
			if got := capture.lastCreate(); got != nil {
				t.Errorf("server saw CreateProvider %v, want none", got)
			}
		})
	}
	t.Run("a list of strings is sent", func(t *testing.T) {
		capture := &capturingFederationServer{}
		srv := newHandlerServer(t, func(s *grpc.Server) {
			iampb.RegisterFederationServiceServer(s, capture)
		})
		h := newIAMHandler(srv.dial(t))
		req := map[string]interface{}{"tenant_id": "t1", "provider_id": "pr1", "allowed_email_domains": []interface{}{"example.com"}}
		if _, err := h.handleRequest(ctx, svc, "UpdateProvider", req); err != nil {
			t.Fatalf("UpdateProvider = %v", err)
		}
		got := capture.lastUpdate().GetAllowedEmailDomains().GetDomains()
		if len(got) != 1 || got[0] != "example.com" {
			t.Fatalf("update sent domains %v, want [example.com]", got)
		}
	})
}

// capturingFederationServer records the provider create and update requests
// it receives, and answers GetProvider with a provider carrying a domain list.
type capturingFederationServer struct {
	fakeFederationServer
	mu     sync.Mutex
	create *iampb.CreateProviderRequest
	update *iampb.UpdateProviderRequest
}

func (c *capturingFederationServer) CreateProvider(_ context.Context, r *iampb.CreateProviderRequest) (*iampb.ExternalProvider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.create = r
	return sampleProvider(), nil
}

func (c *capturingFederationServer) UpdateProvider(_ context.Context, r *iampb.UpdateProviderRequest) (*iampb.ExternalProvider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.update = r
	return sampleProvider(), nil
}

func (c *capturingFederationServer) GetProvider(context.Context, *iampb.GetProviderRequest) (*iampb.ExternalProvider, error) {
	p := sampleProvider()
	p.AllowedEmailDomains = []string{"example.com"}
	return p, nil
}

func (c *capturingFederationServer) lastCreate() *iampb.CreateProviderRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.create
}

func (c *capturingFederationServer) lastUpdate() *iampb.UpdateProviderRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.update
}
