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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// oktaIDRE matches an Okta object ID. An ID from a caller is checked against
// it before it is put in a URL path.
var oktaIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// errAppNotFound reports that no app in the org has the requested client ID.
var errAppNotFound = errors.New("no app has the client ID")

// maxListPages bounds a paged listing, so an answer that always names a next
// page cannot hold a call forever.
const maxListPages = 1000

// oktaApp is the part of an Okta app offboarding reads.
type oktaApp struct {
	appSearchResult
	Status string `json:"status"`
}

// OffboardTenant removes the tenant's OAuth app, the access policy onboarding
// made for it and the groups onboarding created. The app is deactivated
// first, so logins stop before anything is deleted, and deleted last, so a
// call that failed part way finds it again and can be repeated.
//
// A group marked existed is kept, and so is a group another app is assigned
// to. The groups scope and claim on the default Custom Authorization Server
// are shared by every app of the org and are kept.
//
// A request with no tenant, credential, valid org or client ID, or a group
// with no valid ID, is refused with codes.InvalidArgument before any call to
// Okta. A client ID no app in the org has is refused with codes.NotFound.
func (s *Server) OffboardTenant(ctx context.Context, req *idpv1.OffboardTenantRequest) (*idpv1.OffboardTenantResponse, error) {
	if err := validateOffboard(req); err != nil {
		return nil, err
	}
	var groupIDs []string
	for _, g := range req.GetGroups() {
		if !g.GetExisted() {
			groupIDs = append(groupIDs, g.GetId())
		}
	}
	err := s.provisioner.removeApp(ctx, orgBaseURL(req.GetOrg()), req.GetCredential().GetApiToken(), req.GetClientId(), groupIDs)
	if err != nil {
		what := fmt.Sprintf("okta: offboard tenant %q in org %q", req.GetTenantId(), req.GetOrg())
		if errors.Is(err, errAppNotFound) {
			return nil, status.Errorf(codes.NotFound, "%s: %v", what, err)
		}
		return nil, toStatus(ctx, what, err)
	}
	return &idpv1.OffboardTenantResponse{}, nil
}

// validateOffboard refuses an offboarding request before any call to Okta.
func validateOffboard(req *idpv1.OffboardTenantRequest) error {
	switch {
	case req.GetTenantId() == "":
		return status.Error(codes.InvalidArgument, "okta: tenant_id is required")
	case req.GetCredential().GetApiToken() == "":
		return status.Error(codes.InvalidArgument, "okta: credential is required")
	case req.GetClientId() == "":
		return status.Error(codes.InvalidArgument, "okta: client_id is required")
	}
	if err := ValidateOrgName(req.GetOrg()); err != nil {
		return status.Errorf(codes.InvalidArgument, "okta: offboard tenant %q: %v", req.GetTenantId(), err)
	}
	for _, g := range req.GetGroups() {
		if !oktaIDRE.MatchString(g.GetId()) {
			return status.Errorf(codes.InvalidArgument, "okta: offboard tenant %q: group %q has no valid Okta ID", req.GetTenantId(), g.GetName())
		}
	}
	return nil
}

// removeApp deactivates the app with clientID, deletes its access policy and
// the groups in groupIDs no other app uses, and then deletes the app.
func (p *Provisioner) removeApp(ctx context.Context, baseURL, token, clientID string, groupIDs []string) error {
	app, err := p.findAppByClientID(ctx, baseURL, token, clientID)
	if err != nil {
		return err
	}
	appURL := baseURL + "/api/v1/apps/" + app.ID
	if app.Status != "INACTIVE" {
		if err := p.send(ctx, "deactivate_app", http.MethodPost, baseURL, appURL+"/lifecycle/deactivate", token); err != nil {
			return err
		}
	}
	if err := p.deleteAccessPolicy(ctx, baseURL, token, app.Label); err != nil {
		return err
	}
	for _, id := range groupIDs {
		if err := p.deleteUnsharedGroup(ctx, baseURL, token, app.ID, id); err != nil {
			return err
		}
	}
	if err := p.send(ctx, "delete_app", http.MethodDelete, baseURL, appURL, token); err != nil && !isNotFound(err) {
		return err
	}
	p.logger.InfoContext(ctx, "okta app removed", "org", orgNameFromURL(baseURL), "app_id", app.ID, "client_id", clientID)
	return nil
}

// findAppByClientID returns the org's OIDC app whose client ID is clientID, or
// an error that is errAppNotFound when no app has it.
func (p *Provisioner) findAppByClientID(ctx context.Context, baseURL, token, clientID string) (*oktaApp, error) {
	query := url.Values{"filter": {`name eq "oidc_client"`}, "limit": {"200"}}
	var found *oktaApp
	err := listAll(ctx, p, "find_app", baseURL, "/api/v1/apps", query, token, func(app oktaApp) bool {
		if app.Credentials.OAuthClient.ClientID != clientID {
			return true
		}
		found = &app
		return false
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, &ProvisioningError{Operation: "find_app", OrgName: orgNameFromURL(baseURL), Err: errAppNotFound}
	}
	if !oktaIDRE.MatchString(found.ID) {
		return nil, &ProvisioningError{Operation: "find_app", OrgName: orgNameFromURL(baseURL), Err: fmt.Errorf("app has no valid ID: %q", found.ID)}
	}
	return found, nil
}

// deleteAccessPolicy deletes the access policy onboarding made for the app
// labelled appLabel; a policy that is already gone is no error.
func (p *Provisioner) deleteAccessPolicy(ctx context.Context, baseURL, token, appLabel string) error {
	const path = "/api/v1/authorizationServers/default/policies"
	var ids []string
	err := listAll(ctx, p, "list_policies", baseURL, path, nil, token, func(pol policyResponse) bool {
		if pol.Name == accessPolicyName(appLabel) {
			ids = append(ids, pol.ID)
		}
		return true
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !oktaIDRE.MatchString(id) {
			return &ProvisioningError{Operation: "delete_policy", OrgName: orgNameFromURL(baseURL), Err: fmt.Errorf("policy has no valid ID: %q", id)}
		}
		if err := p.send(ctx, "delete_policy", http.MethodDelete, baseURL, baseURL+path+"/"+id, token); err != nil && !isNotFound(err) {
			return err
		}
	}
	return nil
}

// deleteUnsharedGroup deletes the group unless an app other than appID is
// assigned to it; a group that is already gone is no error.
func (p *Provisioner) deleteUnsharedGroup(ctx context.Context, baseURL, token, appID, groupID string) error {
	path := "/api/v1/groups/" + groupID
	shared := false
	err := listAll(ctx, p, "list_group_apps", baseURL, path+"/apps", url.Values{"limit": {"200"}}, token, func(app oktaApp) bool {
		shared = app.ID != appID
		return !shared
	})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if shared {
		p.logger.WarnContext(ctx, "okta group kept: another app uses it", "org", orgNameFromURL(baseURL), "group_id", groupID)
		return nil
	}
	if err := p.send(ctx, "delete_group", http.MethodDelete, baseURL, baseURL+path, token); err != nil && !isNotFound(err) {
		return err
	}
	return nil
}

// send makes a request whose answer carries nothing the caller needs. Any
// status but 200 and 204 is an error.
func (p *Provisioner) send(ctx context.Context, op, method, baseURL, u, token string) error {
	resp, err := p.doRequest(ctx, method, u, token, nil)
	if err != nil {
		return &ProvisioningError{Operation: op, OrgName: orgNameFromURL(baseURL), Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return &ProvisioningError{Operation: op, OrgName: orgNameFromURL(baseURL), Err: parseError(resp)}
	}
	return nil
}

// listAll reads every page of an Okta listing and hands each item to visit,
// until visit returns false. A listing that does not end is an error, never a
// short answer.
func listAll[T any](ctx context.Context, p *Provisioner, op, baseURL, path string, query url.Values, token string, visit func(T) bool) error {
	fail := func(err error) error {
		return &ProvisioningError{Operation: op, OrgName: orgNameFromURL(baseURL), Err: err}
	}
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	for range maxListPages {
		items, after, err := listPage[T](ctx, p, baseURL+path+"?"+q.Encode(), token)
		if err != nil {
			return fail(err)
		}
		for _, item := range items {
			if !visit(item) {
				return nil
			}
		}
		if after == "" {
			return nil
		}
		q.Set("after", after)
	}
	return fail(fmt.Errorf("the listing has more than %d pages", maxListPages))
}

func listPage[T any](ctx context.Context, p *Provisioner, u, token string) ([]T, string, error) {
	resp, err := p.doRequest(ctx, http.MethodGet, u, token, nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", parseError(resp)
	}
	var items []T
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, "", fmt.Errorf("decode listing: %w", err)
	}
	after, err := nextCursor(resp.Header)
	if err != nil {
		return nil, "", err
	}
	return items, after, nil
}

// nextCursor returns the after cursor of an Okta listing's next page, or ""
// on the last page. Only the cursor is taken from the Link header: the next
// request still goes to the org's own URL, so the token goes nowhere else.
func nextCursor(h http.Header) (string, error) {
	for _, line := range h.Values("Link") {
		for _, link := range strings.Split(line, ",") {
			target, params, ok := strings.Cut(link, ";")
			if !ok || !strings.Contains(params, `rel="next"`) {
				continue
			}
			u, err := url.Parse(strings.Trim(strings.TrimSpace(target), "<>"))
			if err != nil {
				return "", fmt.Errorf("parse next page link: %w", err)
			}
			after := u.Query().Get("after")
			if after == "" {
				return "", errors.New("the next page link has no cursor")
			}
			return after, nil
		}
	}
	return "", nil
}

// isNotFound reports whether Okta answered HTTP 404.
func isNotFound(err error) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound
}
