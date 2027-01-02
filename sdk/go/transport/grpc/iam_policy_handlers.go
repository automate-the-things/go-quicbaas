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
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	iam "github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/policyfields"
)

// grpcPolicyTransport names this transport in a policyfields refusal. The
// IAM proto carries a policy as spec_yaml or as structured rules holding a
// name, effect, priority, action and resource patterns and the when and
// unless conditions. What the engine cannot store (attribute conditions,
// targets, rule subjects, matcher negate, resource type and attributes) is
// refused instead of dropped.
const grpcPolicyTransport = "gRPC"

// handleCreatePolicy handles CreatePolicy requests.
func (h *iamHandler) handleCreatePolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleCreatePolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")
	if err := policyfields.RefuseUnstorable("handleCreatePolicy", grpcPolicyTransport, requestData); err != nil {
		return nil, err
	}
	rules, err := policyRulesToProto("handleCreatePolicy", requestData)
	if err != nil {
		return nil, err
	}

	name, _ := getString(requestData, "name")
	description, _ := getString(requestData, "description")
	labels, _ := getStringMap(requestData, "labels")
	priority, _ := getInt(requestData, "priority")
	priority32, err := toInt32("handleCreatePolicy", "priority", priority)
	if err != nil {
		return nil, err
	}
	specYAML, _ := getBytes(requestData, "spec_yaml")

	pbReq := &iampb.CreatePolicyRequest{
		TenantId:    tenantID,
		Name:        name,
		Description: description,
		Labels:      labels,
		Priority:    priority32,
		SpecYaml:    specYAML,
		Rules:       rules,
	}
	if enabled, ok := getBool(requestData, "enabled"); ok {
		pbReq.Enabled = &enabled
	}

	resp, err := client.CreatePolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleCreatePolicy")
	}

	return convertProtoPolicyToSDK(resp), nil
}

// handleGetPolicy handles GetPolicy requests.
func (h *iamHandler) handleGetPolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetPolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	policyName, _ := getString(reqMap, "policy_name")

	pbReq := &iampb.GetPolicyRequest{
		TenantId:   tenantID,
		PolicyName: policyName,
	}

	resp, err := client.GetPolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetPolicy")
	}

	return convertProtoPolicyToSDK(resp), nil
}

// handleUpdatePolicy handles UpdatePolicy requests. On the server spec_yaml
// replaces the stored spec, structured rules replace only the stored rules,
// and a request carrying both is refused.
func (h *iamHandler) handleUpdatePolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdatePolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	policyName, _ := getString(reqMap, "policy_name")
	requestData, _ := getMap(reqMap, "request")
	if err := policyfields.RefuseUnstorable("handleUpdatePolicy", grpcPolicyTransport, requestData); err != nil {
		return nil, err
	}
	rules, err := policyRulesToProto("handleUpdatePolicy", requestData)
	if err != nil {
		return nil, err
	}

	specYAML, _ := getBytes(requestData, "spec_yaml")
	pbReq := &iampb.UpdatePolicyRequest{
		TenantId:   tenantID,
		PolicyName: policyName,
		Rules:      rules,
		SpecYaml:   specYAML,
	}
	if err := setUpdatePolicyMetadata(pbReq, requestData); err != nil {
		return nil, err
	}

	resp, err := client.UpdatePolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdatePolicy")
	}

	return convertProtoPolicyToSDK(resp), nil
}

// setUpdatePolicyMetadata sends the metadata keys the request carries: a
// present description or priority is sent also when empty or zero, so it
// replaces the stored value, and present empty labels send clear_labels.
// An absent key is not sent, so the server keeps the stored value.
func setUpdatePolicyMetadata(pbReq *iampb.UpdatePolicyRequest, requestData map[string]interface{}) error {
	const op = "handleUpdatePolicy"
	if v, ok := requestData["description"]; ok && v != nil {
		description, ok := getString(requestData, "description")
		if !ok {
			return errors.NewInvalidInput(op, "description must be a string")
		}
		pbReq.Description = &description
	}
	if v, ok := requestData["priority"]; ok && v != nil {
		priority, ok := getInt(requestData, "priority")
		if !ok {
			return errors.NewInvalidInput(op, "priority must be a number")
		}
		priority32, err := toInt32(op, "priority", priority)
		if err != nil {
			return err
		}
		pbReq.Priority = &priority32
	}
	if v, ok := requestData["labels"]; ok && v != nil {
		labels, ok := getStringMap(requestData, "labels")
		if !ok {
			return errors.NewInvalidInput(op, "labels must be a string map")
		}
		if len(labels) == 0 {
			pbReq.ClearLabels = true
		} else {
			pbReq.Labels = labels
		}
	}
	return nil
}

// policyRulesToProto maps a policy request's structured rules to the proto
// rules, or returns nil when the request carries none. Call it after
// policyfields.RefuseUnstorable: what the engine cannot store is refused
// there, so only names, effects, priorities, patterns and the when and unless
// conditions are left to map.
func policyRulesToProto(op string, requestData map[string]interface{}) ([]*iampb.PolicyRule, error) {
	raw, ok := requestData["rules"]
	if !ok || raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, op, "policy rules are not JSON-encodable")
	}
	var sdkRules []iam.Rule
	if err := json.Unmarshal(data, &sdkRules); err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, op, "policy rules are not valid rules")
	}
	if len(sdkRules) == 0 {
		return nil, nil
	}
	rules := make([]*iampb.PolicyRule, 0, len(sdkRules))
	for i, r := range sdkRules {
		var effect string
		switch r.Effect {
		case iam.EffectAllow:
			effect = "allow"
		case iam.EffectDeny:
			effect = "deny"
		default:
			return nil, errors.NewInvalidInput(op, "rules["+strconv.Itoa(i)+"].effect must be allow or deny")
		}
		actions := make([]string, 0, len(r.Actions))
		for _, a := range r.Actions {
			actions = append(actions, a.Pattern)
		}
		resources := make([]string, 0, len(r.Resources))
		for _, res := range r.Resources {
			resources = append(resources, res.Pattern)
		}
		priority, err := toInt32(op, "rules["+strconv.Itoa(i)+"].priority", r.Priority)
		if err != nil {
			return nil, err
		}
		rules = append(rules, &iampb.PolicyRule{
			Name:      r.Name,
			Effect:    effect,
			Priority:  priority,
			Actions:   actions,
			Resources: resources,
			When:      ruleConditionsToProto(r.When),
			Unless:    ruleConditionsToProto(r.Unless),
		})
	}
	return rules, nil
}

// ruleConditionsToProto maps a rule's when or unless list whole. A nested or
// empty condition is sent as it is, for the server to refuse.
func ruleConditionsToProto(conditions []iam.RuleCondition) []*iampb.PolicyCondition {
	if len(conditions) == 0 {
		return nil
	}
	out := make([]*iampb.PolicyCondition, 0, len(conditions))
	for _, c := range conditions {
		pb := &iampb.PolicyCondition{
			Expression: c.Expression,
			And:        ruleConditionsToProto(c.And),
			Or:         ruleConditionsToProto(c.Or),
		}
		if c.Not != nil {
			pb.Not = ruleConditionsToProto([]iam.RuleCondition{*c.Not})[0]
		}
		out = append(out, pb)
	}
	return out
}

// toInt32 narrows a priority to the proto's int32. A value outside the
// int32 range is refused, so the server never sees a wrapped number.
func toInt32(op, field string, v int) (int32, error) {
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, errors.NewInvalidInput(op, field+" is outside the int32 range")
	}
	return int32(v), nil
}

// handleDeletePolicy handles DeletePolicy requests.
func (h *iamHandler) handleDeletePolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeletePolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	policyName, _ := getString(reqMap, "policy_name")

	pbReq := &iampb.DeletePolicyRequest{
		TenantId:   tenantID,
		PolicyName: policyName,
	}

	_, err := client.DeletePolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeletePolicy")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleListPolicies handles ListPolicies requests.
func (h *iamHandler) handleListPolicies(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListPolicies", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	limit, _ := getInt(requestData, "limit")
	offset, err := policyCursorOffset("handleListPolicies", requestData)
	if err != nil {
		return nil, err
	}

	pbReq := &iampb.ListPoliciesRequest{
		TenantId: tenantID,
		Limit:    int32(limit),
		Offset:   offset,
	}

	resp, err := client.ListPolicies(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListPolicies")
	}

	policies := make([]iam.Policy, 0, len(resp.Policies))
	for _, p := range resp.Policies {
		if converted := convertProtoPolicyToSDK(p); converted != nil {
			policies = append(policies, *converted)
		}
	}

	p := iamPagination(offset, limit, len(resp.Policies), resp.Total)
	return &iam.ListPoliciesResponse{
		Policies:   policies,
		NextCursor: p.NextPageToken,
		HasMore:    p.HasMore,
		TotalCount: int64(resp.Total),
	}, nil
}

// policyCursorOffset reads the policy list's "cursor": the decimal offset a
// previous page returned as its next cursor. Empty means the first page.
func policyCursorOffset(op string, m map[string]interface{}) (int32, error) {
	cursor, _ := getString(m, "cursor")
	if cursor == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(cursor, 10, 32)
	if err != nil || n < 0 {
		return 0, errors.NewInvalidInput(op, "invalid cursor")
	}
	return int32(n), nil
}

// handleValidatePolicy handles ValidatePolicy requests.
func (h *iamHandler) handleValidatePolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleValidatePolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")

	// Try to get spec_yaml directly.
	specYAML, _ := getBytes(reqMap, "spec_yaml")

	// If not found at root level, check in the policy object.
	if len(specYAML) == 0 {
		if policyMap, ok := getMap(reqMap, "policy"); ok {
			// Try to get spec_yaml from the policy object.
			specYAML, _ = getBytes(policyMap, "spec_yaml")

			// Set tenant_id from policy if not already set.
			if tenantID == "" {
				tenantID, _ = getString(policyMap, "tenant_id")
			}
		}
	}

	// The name the server checks against metadata.name; empty is unchecked.
	name, _ := getString(reqMap, "name")

	pbReq := &iampb.ValidatePolicyRequest{
		TenantId: tenantID,
		SpecYaml: specYAML,
		Name:     name,
	}

	resp, err := client.ValidatePolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleValidatePolicy")
	}

	var validationErrors []iam.ValidationError
	if resp.Errors != nil {
		for _, errStr := range resp.Errors {
			validationErrors = append(validationErrors, iam.ValidationError{
				Message: errStr,
			})
		}
	}

	return &iam.ValidationResult{
		Valid:  resp.Valid,
		Errors: validationErrors,
	}, nil
}

// handleTestPolicy handles TestPolicy requests.
func (h *iamHandler) handleTestPolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleTestPolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	subjectMap, _ := getMap(reqMap, "subject")
	action, _ := getString(reqMap, "action")
	resource, _ := getString(reqMap, "resource")
	contextMap, _ := getStringMap(reqMap, "context")

	var subject *iampb.Subject
	if subjectMap != nil {
		subject = extractSubjectFromMap(subjectMap)
	}

	pbReq := &iampb.TestPolicyRequest{
		TenantId: tenantID,
		Subject:  subject,
		Action:   action,
		Resource: resource,
		Context:  contextMap,
	}

	resp, err := client.TestPolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleTestPolicy")
	}

	// Map proto TestPolicy response to SDK TestPolicyResponse.
	// The proto response represents a single test case evaluation.
	passed := 0
	failed := 0
	var actualEffect iam.Effect
	if resp.Allowed {
		passed = 1
		actualEffect = iam.EffectAllow
	} else {
		failed = 1
		actualEffect = iam.EffectDeny
	}

	testResult := iam.TestCaseResult{
		Name:             "policy_test",
		Passed:           resp.Allowed,
		ActualResult:     actualEffect,
		MatchedRule:      resp.MatchedRule,
		EvaluationTimeNs: resp.EvaluationTimeNs,
	}

	return &iam.TestPolicyResponse{
		Passed:  passed,
		Failed:  failed,
		Results: []iam.TestCaseResult{testResult},
	}, nil
}

// handleSimulatePolicy handles SimulatePolicy requests by mapping to TestPolicy RPC.
// The SDK's Simulate method maps to the proto's TestPolicy RPC.
func (h *iamHandler) handleSimulatePolicy(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleSimulatePolicy", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")

	// The request may be nested under "request" key from SDK.
	requestData, ok := getMap(reqMap, "request")
	if !ok {
		requestData = reqMap
	}

	subjectMap, _ := getMap(requestData, "subject")
	action, _ := getString(requestData, "action")
	resource, _ := getString(requestData, "resource")
	contextMap, _ := getStringMap(requestData, "context")

	var subject *iampb.Subject
	if subjectMap != nil {
		subject = extractSubjectFromMap(subjectMap)
	}

	pbReq := &iampb.TestPolicyRequest{
		TenantId: tenantID,
		Subject:  subject,
		Action:   action,
		Resource: resource,
		Context:  contextMap,
	}

	resp, err := client.TestPolicy(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleSimulatePolicy")
	}

	effect := iam.EffectDeny
	if resp.Allowed {
		effect = iam.EffectAllow
	}

	var matchedPolicies []string
	if resp.MatchedPolicy != "" {
		matchedPolicies = []string{resp.MatchedPolicy}
	}

	var matchedRules []string
	if resp.MatchedRule != "" {
		matchedRules = []string{resp.MatchedRule}
	}

	return &iam.SimulateResponse{
		Allowed:          resp.Allowed,
		Effect:           effect,
		MatchedPolicies:  matchedPolicies,
		MatchedRules:     matchedRules,
		EvaluationTimeNs: resp.EvaluationTimeNs,
	}, nil
}

// handleRegisterApp handles RegisterApp requests.
func (h *iamHandler) handleRegisterApp(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRegisterApp", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	// SDK sends data under "app" key, check both for compatibility.
	requestData, ok := getMap(reqMap, "app")
	if !ok {
		requestData, _ = getMap(reqMap, "request")
	}

	name, _ := getString(requestData, "name")
	redirectURIs, _ := getStringSlice(requestData, "redirect_uris")
	resourcePrefix, _ := getString(requestData, "resource_prefix")
	grantTypes, _ := getStringSlice(requestData, "grant_types")
	responseTypes, _ := getStringSlice(requestData, "response_types")
	authMethod, _ := getString(requestData, "token_endpoint_auth_method")
	jwksURI, _ := getString(requestData, "jwks_uri")
	jwks, _ := getString(requestData, "jwks")

	pbReq := &iampb.RegisterAppRequest{
		TenantId:                tenantID,
		Name:                    name,
		RedirectUris:            redirectURIs,
		ResourcePrefix:          resourcePrefix,
		GrantTypes:              grantTypes,
		ResponseTypes:           responseTypes,
		TokenEndpointAuthMethod: authMethod,
		JwksUri:                 jwksURI,
		Jwks:                    jwks,
	}

	resp, err := client.RegisterApp(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleRegisterApp")
	}

	return convertProtoAppToSDK(resp), nil
}

// handleGetApp handles GetApp requests.
func (h *iamHandler) handleGetApp(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleGetApp", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	clientID, _ := getString(reqMap, "client_id")

	pbReq := &iampb.GetAppRequest{
		TenantId: tenantID,
		ClientId: clientID,
	}

	resp, err := client.GetApp(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleGetApp")
	}

	return convertProtoAppToSDK(resp), nil
}

// handleUpdateApp handles UpdateApp requests.
func (h *iamHandler) handleUpdateApp(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleUpdateApp", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	clientID, _ := getString(reqMap, "client_id")
	// SDK sends data under "app" key, check both for compatibility.
	requestData, ok := getMap(reqMap, "app")
	if !ok {
		requestData, _ = getMap(reqMap, "request")
	}

	name, _ := getString(requestData, "name")
	redirectURIs, _ := getStringSlice(requestData, "redirect_uris")
	resourcePrefix, _ := getString(requestData, "resource_prefix")
	grantTypes, _ := getStringSlice(requestData, "grant_types")
	responseTypes, _ := getStringSlice(requestData, "response_types")

	scopes, _ := getStringSlice(requestData, "scopes")
	postLogoutRedirectURIs, _ := getStringSlice(requestData, "post_logout_redirect_uris")
	contacts, _ := getStringSlice(requestData, "contacts")
	metadata, _ := getStringMap(requestData, "metadata")

	// Every field the SDK sends is carried; the server applies it or refuses
	// it with InvalidArgument, so none is dropped on the way.
	pbReq := &iampb.UpdateAppRequest{
		TenantId:                tenantID,
		ClientId:                clientID,
		Name:                    name,
		RedirectUris:            redirectURIs,
		ResourcePrefix:          resourcePrefix,
		GrantTypes:              grantTypes,
		ResponseTypes:           responseTypes,
		Description:             optionalString(requestData, "description"),
		PostLogoutRedirectUris:  postLogoutRedirectURIs,
		Scopes:                  scopes,
		TokenEndpointAuthMethod: optionalString(requestData, "token_endpoint_auth_method"),
		Contacts:                contacts,
		LogoUri:                 optionalString(requestData, "logo_uri"),
		PolicyUri:               optionalString(requestData, "policy_uri"),
		TosUri:                  optionalString(requestData, "tos_uri"),
		JwksUri:                 optionalString(requestData, "jwks_uri"),
		Jwks:                    optionalString(requestData, "jwks"),
		AccessTokenTtl:          optionalDuration(requestData, "access_token_ttl"),
		RefreshTokenTtl:         optionalDuration(requestData, "refresh_token_ttl"),
		IdTokenTtl:              optionalDuration(requestData, "id_token_ttl"),
		Metadata:                metadata,
		Enabled:                 optionalBool(requestData, "enabled"),
		MtlsCertThumbprint:      optionalString(requestData, "mtls_cert_thumbprint"),
	}

	resp, err := client.UpdateApp(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleUpdateApp")
	}

	return convertProtoAppToSDK(resp), nil
}

// handleDeleteApp handles DeleteApp requests.
func (h *iamHandler) handleDeleteApp(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleDeleteApp", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	clientID, _ := getString(reqMap, "client_id")

	pbReq := &iampb.DeleteAppRequest{
		TenantId: tenantID,
		ClientId: clientID,
	}

	_, err := client.DeleteApp(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleDeleteApp")
	}

	// Return nil to indicate success - the SDK client accepts nil response.
	return nil, nil
}

// handleListApps handles ListApps requests.
func (h *iamHandler) handleListApps(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleListApps", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	requestData, _ := getMap(reqMap, "request")

	pageSize, _ := getInt(requestData, "page_size")
	if pageSize <= 0 {
		return listAllApps(ctx, client, tenantID)
	}

	pbReq := &iampb.ListAppsRequest{
		TenantId: tenantID,
		Limit:    int32(pageSize),
	}

	resp, err := client.ListApps(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleListApps")
	}

	apps := make([]iam.Application, 0, len(resp.Apps))
	for _, a := range resp.Apps {
		if converted := convertProtoAppToSDK(a); converted != nil {
			apps = append(apps, *converted)
		}
	}

	return &iam.ListAppsResponse{
		Applications: apps,
		TotalCount:   int(resp.Total),
	}, nil
}

// appListPageSize is the page size listAllApps requests.
const appListPageSize = 1000

// listAllApps reads every page of a tenant's application list. The SDK's
// App().List has no paging parameter and promises the whole list, while the
// server returns 100 applications to a request without a limit. A page
// shorter than requested does not end the walk, since a server may cap the
// limit lower: it ends at the reply's Total, which is above the end of the
// page while more applications follow, or at a page with nothing new.
func listAllApps(ctx context.Context, client iampb.IAMServiceClient, tenantID string) (interface{}, error) {
	apps := []iam.Application{}
	seen := map[string]bool{}
	for offset := 0; ; {
		resp, err := client.ListApps(ctx, &iampb.ListAppsRequest{
			TenantId: tenantID,
			Limit:    appListPageSize,
			Offset:   int32(offset),
		})
		if err != nil {
			return nil, convertGRPCError(err, "handleListApps")
		}

		foundNew := false
		for _, a := range resp.Apps {
			app := convertProtoAppToSDK(a)
			if app == nil {
				continue
			}
			if app.ClientID != "" {
				if seen[app.ClientID] {
					continue
				}
				seen[app.ClientID] = true
				foundNew = true
			}
			apps = append(apps, *app)
		}
		offset += len(resp.Apps)
		if !foundNew || offset >= int(resp.Total) {
			break
		}
	}

	return &iam.ListAppsResponse{
		Applications: apps,
		TotalCount:   len(apps),
	}, nil
}

// handleRotateAppSecret handles RotateAppSecret requests.
func (h *iamHandler) handleRotateAppSecret(ctx context.Context, client iampb.IAMServiceClient, req interface{}) (interface{}, error) {
	reqMap, ok := toMap(req)
	if !ok {
		return nil, errors.NewInvalidInput("handleRotateAppSecret", "invalid request type")
	}

	tenantID, _ := getString(reqMap, "tenant_id")
	clientID, _ := getString(reqMap, "client_id")

	pbReq := &iampb.RotateAppSecretRequest{
		TenantId: tenantID,
		ClientId: clientID,
	}

	resp, err := client.RotateAppSecret(ctx, pbReq)
	if err != nil {
		return nil, convertGRPCError(err, "handleRotateAppSecret")
	}

	app := convertProtoAppToSDK(resp)
	if app == nil {
		return nil, errors.NewInternal("handleRotateAppSecret", "nil response from server")
	}

	return &iam.RotateSecretResponse{
		ClientID:     app.ClientID,
		ClientSecret: app.ClientSecret,
	}, nil
}

// policySpecYAML represents the top-level YAML policy spec structure
// used to extract rules from the SpecYaml field in the proto response.
type policySpecYAML struct {
	Spec struct {
		Rules   []specRuleYAML `yaml:"rules"`
		Enabled *bool          `yaml:"enabled"`
	} `yaml:"spec"`
}

// parseEnabledFromSpecYAML reports whether a YAML policy specification is
// enabled. An absent spec.enabled means enabled; only an explicit false
// disables the policy.
func parseEnabledFromSpecYAML(specYAML []byte) bool {
	var spec policySpecYAML
	if err := yaml.Unmarshal(specYAML, &spec); err != nil {
		return true
	}
	if spec.Spec.Enabled == nil {
		return true
	}
	return *spec.Spec.Enabled
}

// specRuleYAML represents a single rule in the YAML policy spec.
type specRuleYAML struct {
	Name        string              `yaml:"name"`
	Effect      string              `yaml:"effect"`
	Description string              `yaml:"description"`
	Actions     []string            `yaml:"actions"`
	Resources   []string            `yaml:"resources"`
	Priority    int                 `yaml:"priority"`
	When        []iam.RuleCondition `yaml:"when"`
	Unless      []iam.RuleCondition `yaml:"unless"`
}

// parseRulesFromSpecYAML extracts rules from a YAML policy specification.
func parseRulesFromSpecYAML(specYAML []byte) []iam.Rule {
	if len(specYAML) == 0 {
		return nil
	}

	var spec policySpecYAML
	if err := yaml.Unmarshal(specYAML, &spec); err != nil {
		return nil
	}

	if len(spec.Spec.Rules) == 0 {
		return nil
	}

	rules := make([]iam.Rule, 0, len(spec.Spec.Rules))
	for _, r := range spec.Spec.Rules {
		effect := iam.EffectDeny
		if strings.EqualFold(r.Effect, "allow") {
			effect = iam.EffectAllow
		}
		rule := iam.Rule{
			Name:        r.Name,
			Description: r.Description,
			Effect:      effect,
			Priority:    r.Priority,
			When:        r.When,
			Unless:      r.Unless,
		}
		// The stored YAML carries actions and resources as plain pattern
		// strings; each becomes one matcher so a policy read over gRPC keeps
		// what it matches.
		for _, a := range r.Actions {
			rule.Actions = append(rule.Actions, iam.ActionMatcher{Pattern: a})
		}
		for _, res := range r.Resources {
			rule.Resources = append(rule.Resources, iam.ResourceMatcher{Pattern: res})
		}
		rules = append(rules, rule)
	}

	return rules
}

// convertProtoPolicyToSDK converts a protobuf Policy to SDK Policy.
func convertProtoPolicyToSDK(p *iampb.Policy) *iam.Policy {
	if p == nil {
		return nil
	}

	resp := &iam.Policy{
		Name:        p.Name,
		TenantID:    p.TenantId,
		Description: p.Description,
		Priority:    int(p.Priority),
		Labels:      p.Labels,
		SpecYAML:    p.SpecYaml,
		Enabled:     parseEnabledFromSpecYAML(p.SpecYaml),
	}

	if p.CreatedAt != nil {
		resp.CreatedAt = p.CreatedAt.AsTime()
	}
	if p.UpdatedAt != nil {
		resp.UpdatedAt = p.UpdatedAt.AsTime()
	}

	// Parse rules from the YAML spec when available.
	if len(p.SpecYaml) > 0 {
		resp.Rules = parseRulesFromSpecYAML(p.SpecYaml)
	}

	if p.LoadError != nil {
		resp.LoadError = &iam.PolicyLoadError{
			Reason:      p.LoadError.Reason,
			UnknownKeys: p.LoadError.UnknownKeys,
		}
	}

	return resp
}

// convertProtoAppToSDK converts a protobuf Application to SDK Application.
func convertProtoAppToSDK(a *iampb.Application) *iam.Application {
	if a == nil {
		return nil
	}

	resp := &iam.Application{
		ClientID:       a.ClientId,
		ClientSecret:   a.ClientSecret,
		TenantID:       a.TenantId,
		Name:           a.Name,
		RedirectURIs:   a.RedirectUris,
		ResourcePrefix: a.ResourcePrefix,
		ResponseTypes:  a.ResponseTypes,
		JWKSURI:        a.JwksUri,
		JWKS:           a.Jwks,
	}
	resp.TokenEndpointAuthMethod = iam.ParseTokenEndpointAuthMethod(a.TokenEndpointAuthMethod)

	// Convert grant type strings to GrantType values.
	if len(a.GrantTypes) > 0 {
		grantTypes := make([]iam.GrantType, 0, len(a.GrantTypes))
		for _, gt := range a.GrantTypes {
			grantTypes = append(grantTypes, iam.ParseGrantType(gt))
		}
		resp.GrantTypes = grantTypes
	}

	if a.CreatedAt != nil {
		resp.CreatedAt = a.CreatedAt.AsTime()
	}
	if a.UpdatedAt != nil {
		resp.UpdatedAt = a.UpdatedAt.AsTime()
	}

	return resp
}
