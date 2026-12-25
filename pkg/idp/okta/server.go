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

package okta

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// Kind is the provider kind Okta registers under in the host's idp.Registry.
const Kind = "okta"

// Server is Okta's implementation of the identity provider contract
// (api/proto/idp). It keeps no credential: the Management-API token comes
// from each call's input and is used for that call only. Its HTTP client is
// the one the host passes to NewServer; it builds none of its own.
//
// OnboardTenant, OffboardTenant and Health are served. VerifyLogin is refused
// with codes.Unimplemented until the row's login slice (docs/plans/3808.md
// slice 6); today an Okta login is verified by the host's generic OIDC
// federation flow.
type Server struct {
	idpv1.UnimplementedIdentityProviderServer

	provisioner *Provisioner
}

var _ idpv1.IdentityProviderServer = (*Server)(nil)

// NewServer builds Okta's provider on the host's HTTP client. A nil client is
// refused with *InvalidConfigError: the provider reaches Okta only through
// the client the host gives it.
func NewServer(client *http.Client, logger *slog.Logger) (*Server, error) {
	if client == nil {
		return nil, &InvalidConfigError{Reason: "the host's HTTP client is required"}
	}
	return &Server{provisioner: New(Config{HTTPClient: client}, logger)}, nil
}

// OnboardTenant creates or reuses the tenant's OAuth app and groups in the
// Okta org and configures the groups scope, claim and access policy. A request
// with no tenant, credential, valid org, app label, callback URL or group, a
// group with no name or named twice, or a seed admin group that is not one of
// the groups is refused with codes.InvalidArgument before any call to Okta.
func (s *Server) OnboardTenant(ctx context.Context, req *idpv1.OnboardTenantRequest) (*idpv1.OnboardTenantResponse, error) {
	if err := validateOnboard(req); err != nil {
		return nil, err
	}
	groups := make([]RoleGroup, 0, len(req.GetGroups()))
	for _, g := range req.GetGroups() {
		groups = append(groups, RoleGroup{Name: g.GetName(), Description: g.GetDescription()})
	}
	result, err := s.provisioner.ProvisionApp(ctx, ProvisionRequest{
		APIToken:    req.GetCredential().GetApiToken(),
		OrgName:     req.GetOrg(),
		AppLabel:    req.GetAppLabel(),
		CallbackURL: req.GetCallbackUrl(),
		AppURL:      req.GetAppUrl(),
		RoleGroups:  groups,
		GroupsClaimFilter: GroupsClaimFilter{
			Type:  req.GetGroupsClaimFilter().GetType(),
			Value: req.GetGroupsClaimFilter().GetValue(),
		},
		SeedAdminGroupName: req.GetSeedAdminGroup(),
	})
	if err != nil {
		return nil, toStatus(ctx, fmt.Sprintf("okta: onboard tenant %q in org %q", req.GetTenantId(), req.GetOrg()), err)
	}
	resp := &idpv1.OnboardTenantResponse{
		Issuer:       result.Issuer,
		ClientId:     result.ClientID,
		ClientSecret: result.ClientSecret,
		Groups:       make([]*idpv1.ProvisionedGroup, 0, len(groups)),
	}
	for _, g := range groups {
		id, ok := result.Groups[g.Name]
		if !ok || id == "" {
			return nil, status.Errorf(codes.Internal, "okta: onboard tenant %q in org %q: group %q has no Okta ID", req.GetTenantId(), req.GetOrg(), g.Name)
		}
		resp.Groups = append(resp.Groups, &idpv1.ProvisionedGroup{Name: g.Name, Id: id, Existed: result.ExistingGroups[g.Name]})
	}
	return resp, nil
}

// Health reports whether the org is reachable with the call's credential: it
// reads the credential's owner (GET /api/v1/users/me). An org that cannot be
// reached or answers with an error other than a refused credential is
// UNHEALTHY with the cause in the detail. A missing credential or invalid org
// is refused with codes.InvalidArgument, and a credential Okta refuses with
// codes.Unauthenticated or codes.PermissionDenied.
func (s *Server) Health(ctx context.Context, req *idpv1.HealthRequest) (*idpv1.HealthResponse, error) {
	if req.GetCredential().GetApiToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "okta: credential is required")
	}
	if err := ValidateOrgName(req.GetOrg()); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "okta: health: %v", err)
	}
	_, err := s.provisioner.getTokenOwner(ctx, orgBaseURL(req.GetOrg()), req.GetCredential().GetApiToken())
	if err == nil {
		return &idpv1.HealthResponse{Status: idpv1.HealthStatus_HEALTH_STATUS_HEALTHY}, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, status.FromContextError(ctxErr).Err()
	}
	if code, refused := credentialRefusal(err); refused {
		return nil, status.Errorf(code, "okta: health of org %q: %v", req.GetOrg(), err)
	}
	return &idpv1.HealthResponse{
		Status: idpv1.HealthStatus_HEALTH_STATUS_UNHEALTHY,
		Detail: err.Error(),
	}, nil
}

// VerifyLogin refuses a request with no login with codes.InvalidArgument and
// every other request with codes.Unimplemented: Okta logins are verified by
// the host's OIDC federation flow until the row's login slice moves them
// behind this call.
func (s *Server) VerifyLogin(_ context.Context, req *idpv1.VerifyLoginRequest) (*idpv1.VerifyLoginResponse, error) {
	if req.GetLogin() == nil {
		return nil, status.Error(codes.InvalidArgument, "okta: a login is required")
	}
	return nil, status.Error(codes.Unimplemented, "okta: VerifyLogin is not served; the host's OIDC federation flow verifies Okta logins")
}

// validateOnboard refuses an onboarding request Okta cannot serve, before any
// call to Okta.
func validateOnboard(req *idpv1.OnboardTenantRequest) error {
	switch {
	case req.GetTenantId() == "":
		return status.Error(codes.InvalidArgument, "okta: tenant_id is required")
	case req.GetCredential().GetApiToken() == "":
		return status.Error(codes.InvalidArgument, "okta: credential is required")
	case req.GetAppLabel() == "":
		return status.Error(codes.InvalidArgument, "okta: app_label is required")
	case req.GetCallbackUrl() == "":
		return status.Error(codes.InvalidArgument, "okta: callback_url is required")
	case len(req.GetGroups()) == 0:
		return status.Error(codes.InvalidArgument, "okta: at least one group is required")
	}
	if err := ValidateOrgName(req.GetOrg()); err != nil {
		return status.Errorf(codes.InvalidArgument, "okta: onboard tenant %q: %v", req.GetTenantId(), err)
	}
	seen := make(map[string]bool, len(req.GetGroups()))
	for _, g := range req.GetGroups() {
		if g.GetName() == "" {
			return status.Error(codes.InvalidArgument, "okta: a group has no name")
		}
		if seen[g.GetName()] {
			return status.Errorf(codes.InvalidArgument, "okta: group %q is named twice", g.GetName())
		}
		seen[g.GetName()] = true
	}
	if sa := req.GetSeedAdminGroup(); sa != "" && !seen[sa] {
		return status.Errorf(codes.InvalidArgument, "okta: seed_admin_group %q is not one of the groups", sa)
	}
	return nil
}

// toStatus turns a provisioning error into the contract's status: a
// cancelled or expired call keeps its context code, a credential Okta refuses
// is codes.Unauthenticated or codes.PermissionDenied, an invalid input is
// codes.InvalidArgument, any other request Okta refuses (HTTP 4xx but 429) is
// codes.FailedPrecondition, and any other failure (unreachable, HTTP 429 or
// 5xx, an unreadable answer) is codes.Unavailable. The
// message names what failed and keeps the cause.
func toStatus(ctx context.Context, what string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return status.Errorf(status.FromContextError(ctxErr).Code(), "%s: %v", what, err)
	}
	if code, refused := credentialRefusal(err); refused {
		return status.Errorf(code, "%s: %v", what, err)
	}
	if errors.Is(err, ErrInvalidOrgName) || errors.Is(err, ErrInvalidConfig) {
		return status.Errorf(codes.InvalidArgument, "%s: %v", what, err)
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 && httpErr.StatusCode != http.StatusTooManyRequests {
		return status.Errorf(codes.FailedPrecondition, "%s: %v", what, err)
	}
	return status.Errorf(codes.Unavailable, "%s: %v", what, err)
}

// credentialRefusal reports whether Okta refused the call's credential: HTTP
// 401 is codes.Unauthenticated and HTTP 403 codes.PermissionDenied.
func credentialRefusal(err error) (codes.Code, bool) {
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		return codes.OK, false
	}
	switch httpErr.StatusCode {
	case http.StatusUnauthorized:
		return codes.Unauthenticated, true
	case http.StatusForbidden:
		return codes.PermissionDenied, true
	}
	return codes.OK, false
}

// orgBaseURL is the Management-API base URL of a validated org name.
func orgBaseURL(org string) string {
	return "https://" + org + ".okta.com"
}
