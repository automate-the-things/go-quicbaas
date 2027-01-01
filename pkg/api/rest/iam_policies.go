//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// PolicyDocumentEncodeError reports a stored policy that does not encode as
// the spec_yaml document of a read.
type PolicyDocumentEncodeError struct {
	Name  string
	Cause error
}

// Error implements the error interface.
func (e *PolicyDocumentEncodeError) Error() string {
	return "iam.policy.encode: spec_yaml of policy " + e.Name + ": " + e.Cause.Error()
}

// Unwrap returns the YAML encoder's error.
func (e *PolicyDocumentEncodeError) Unwrap() error { return e.Cause }

// policyReadView is the answer of a policy read, and of a create or update,
// which answer with the read-back policy: the policy view plus spec_yaml, the complete stored policy as gRPC and the embedded transport
// return it, in the encoding the create and update bodies take. A client
// edits that document and stores it again.
type policyReadView struct {
	iam.PolicyView
	SpecYAML []byte `json:"spec_yaml"`
}

// newPolicyReadView wraps a policy for a read. A record that failed to load
// is encoded too: its document holds what the strict load kept, never the
// refused values.
func newPolicyReadView(policy *iam.Policy) (policyReadView, error) {
	specYAML, err := yaml.Marshal(policy)
	if err != nil {
		return policyReadView{}, &PolicyDocumentEncodeError{Name: policy.Metadata.Name, Cause: err}
	}
	return policyReadView{PolicyView: iam.NewPolicyView(policy), SpecYAML: specYAML}, nil
}

// ListPolicies handles GET /api/v1/tenants/{tenant_id}/policies - List policies in a tenant.
func (h *IAMHandler) ListPolicies(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Parse query parameters
	limit := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 1000 {
			limit = l
		}
	}

	offset := 0
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			offset = o
		}
	}

	// Get policy engine from service
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// List policies
	opts := iam.ListPoliciesOptions{
		Limit:  limit,
		Offset: offset,
	}

	policies, err := engine.ListPolicies(ctx, tenantID, opts)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Build response
	views := make([]policyReadView, len(policies))
	for i, policy := range policies {
		if views[i], err = newPolicyReadView(policy); err != nil {
			h.server.handleServiceError(w, r, err)
			return
		}
	}
	resp := map[string]interface{}{
		"policies": views,
		"limit":    limit,
		"offset":   offset,
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// parsePolicyFromBody parses a policy from the request body. It supports two formats:
//  1. Direct iam.Policy JSON (with apiVersion, kind, metadata, spec)
//  2. SDK CreatePolicyRequest JSON (with name, spec_yaml, etc.) - the spec_yaml
//     field contains raw YAML that is parsed into a full policy document.
func parsePolicyFromBody(body []byte, tenantID string) (*iam.Policy, error) {
	// Policies are not versioned: refuse a version rather than drop it.
	var doc map[string]interface{}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, &PolicyParseError{Reason: "invalid JSON body", Cause: err}
	}
	if err := iam.RefusePolicyVersionIn(doc); err != nil {
		return nil, err
	}

	// First, try to parse as a full policy document
	var policy iam.Policy
	if err := json.Unmarshal(body, &policy); err == nil && policy.APIVersion != "" {
		policy.Metadata.Tenant = tenantID
		return &policy, nil
	}

	// Try SDK CreatePolicyRequest format with spec_yaml
	var createReq struct {
		Name        string            `json:"name"`
		Description string            `json:"description,omitempty"`
		Enabled     bool              `json:"enabled,omitempty"`
		Priority    int               `json:"priority,omitempty"`
		Labels      map[string]string `json:"labels,omitempty"`
		SpecYAML    []byte            `json:"spec_yaml,omitempty"`
	}

	if err := json.Unmarshal(body, &createReq); err != nil {
		return nil, &PolicyParseError{Reason: "invalid JSON body", Cause: err}
	}

	if len(createReq.SpecYAML) > 0 {
		parsed, err := iam.ParsePolicyYAML(createReq.SpecYAML, iam.PolicyMetadata{
			Name:        createReq.Name,
			Tenant:      tenantID,
			Description: createReq.Description,
			Labels:      createReq.Labels,
			Priority:    createReq.Priority,
		})
		if err != nil {
			return nil, &PolicyParseError{Reason: "invalid spec_yaml", Cause: err}
		}
		return parsed, nil
	}

	// Fallback: try direct iam.Policy unmarshal with relaxed validation
	if err := json.Unmarshal(body, &policy); err != nil {
		return nil, &PolicyParseError{Reason: "invalid policy format", Cause: err}
	}
	policy.Metadata.Tenant = tenantID
	return &policy, nil
}

// sdkDocumentName returns the metadata.name the spec_yaml document of an
// SDK-format body declares, before parsePolicyFromBody overrides it with the
// body's name. It returns "" for a full policy document, a body without
// spec_yaml, a bare spec, or a body that does not parse (parsePolicyFromBody
// reports that).
func sdkDocumentName(body []byte) string {
	var sdkBody struct {
		APIVersion string `json:"apiVersion"`
		SpecYAML   []byte `json:"spec_yaml"`
	}
	if err := json.Unmarshal(body, &sdkBody); err != nil || sdkBody.APIVersion != "" || len(sdkBody.SpecYAML) == 0 {
		return ""
	}
	document, err := iam.ParsePolicyYAML(sdkBody.SpecYAML, iam.PolicyMetadata{})
	if err != nil {
		return ""
	}
	return document.Metadata.Name
}

// checkBodyPolicyName applies iam.CheckPolicyName to a parsed request body:
// first to the name an SDK-format body's spec_yaml declares (which
// parsePolicyFromBody overrode), then to the parsed policy, which then
// carries requested.
func checkBodyPolicyName(body []byte, policy *iam.Policy, requested string) error {
	if err := iam.CheckPolicyName(&iam.Policy{Metadata: iam.PolicyMetadata{Name: sdkDocumentName(body)}}, requested); err != nil {
		return err
	}
	return iam.CheckPolicyName(policy, requested)
}

// sdkPolicyUpdateKeys are the keys of the SDK's UpdatePolicyRequest, and the
// body's name.
var sdkPolicyUpdateKeys = map[string]bool{
	"name": true, "description": true, "enabled": true, "priority": true,
	"rules": true, "targets": true, "conditions": true, "effect": true,
	"labels": true, "version": true, "spec_yaml": true,
}

// sdkPolicyUpdate is an SDK-format update body: the fields of the SDK's
// UpdatePolicyRequest. A metadata field the body carries is applied after
// the spec_yaml is parsed, so a present empty value clears the stored one;
// an absent key keeps it.
type sdkPolicyUpdate struct {
	name        string
	specYAML    []byte
	description *string
	priority    *int
	labels      map[string]string
	hasLabels   bool
	raw         map[string]json.RawMessage
}

// decodeSDKPolicyUpdate decodes an update body and refuses a version in any
// form. It returns nil for a full policy document (apiVersion at the top),
// which replaces the stored policy whole, and for a body with a key the SDK
// request does not have, which parsePolicyFromBody judges as before.
func decodeSDKPolicyUpdate(body []byte) (*sdkPolicyUpdate, error) {
	var doc map[string]interface{}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, &PolicyParseError{Reason: "invalid JSON body", Cause: err}
	}
	if err := iam.RefusePolicyVersionIn(doc); err != nil {
		return nil, err
	}
	if apiVersion, _ := doc["apiVersion"].(string); apiVersion != "" {
		return nil, nil
	}
	for key := range doc {
		if !sdkPolicyUpdateKeys[key] {
			return nil, nil
		}
	}
	var fields struct {
		Name        string            `json:"name"`
		Description *string           `json:"description"`
		Priority    *int              `json:"priority"`
		Labels      map[string]string `json:"labels"`
		SpecYAML    []byte            `json:"spec_yaml"`
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, &PolicyParseError{Reason: "invalid JSON body", Cause: err}
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, &PolicyParseError{Reason: "invalid JSON body", Cause: err}
	}
	_, hasLabels := raw["labels"]
	return &sdkPolicyUpdate{
		name:        fields.Name,
		specYAML:    fields.SpecYAML,
		description: fields.Description,
		priority:    fields.Priority,
		labels:      fields.Labels,
		hasLabels:   hasLabels,
		raw:         raw,
	}, nil
}

// apply builds the policy the update stores on top of stored. A spec_yaml
// replaces the spec; description, labels and priority come from the body
// when it carries them, else from the document's own metadata, else from
// stored. Without a spec_yaml only the metadata changes, and a record that
// failed to load is refused: only a spec_yaml can repair it. The created
// time is always the stored one.
func (u *sdkPolicyUpdate) apply(stored *iam.Policy, tenantID string) (*iam.Policy, error) {
	var policy *iam.Policy
	if len(u.specYAML) > 0 {
		// Parse without a name so a full document keeps its own
		// metadata.name for the name check.
		parsed, err := iam.ParsePolicyYAML(u.specYAML, iam.PolicyMetadata{Tenant: tenantID})
		if err != nil {
			return nil, &PolicyParseError{Reason: "invalid spec_yaml", Cause: err}
		}
		policy = parsed
		if policy.Metadata.Description == "" {
			policy.Metadata.Description = stored.Metadata.Description
		}
		if len(policy.Metadata.Labels) == 0 {
			policy.Metadata.Labels = stored.Metadata.Labels
		}
		if policy.Metadata.Priority == 0 {
			policy.Metadata.Priority = stored.Metadata.Priority
		}
	} else {
		if stored.LoadError != nil {
			return nil, &PolicyParseError{Reason: "policy " + stored.Metadata.Name +
				" failed to load; only a spec_yaml can repair it"}
		}
		if err := u.refuseContentWithoutSpec(); err != nil {
			return nil, err
		}
		copied := *stored
		policy = &copied
	}
	if u.description != nil {
		policy.Metadata.Description = *u.description
	}
	if u.priority != nil {
		policy.Metadata.Priority = *u.priority
	}
	if u.hasLabels {
		policy.Metadata.Labels = u.labels
	}
	policy.Metadata.Created = stored.Metadata.Created
	policy.Metadata.Tenant = tenantID
	return policy, nil
}

// refuseContentWithoutSpec refuses a metadata-only update that carries a key
// it could not apply: rules, targets and conditions have no form here but
// spec_yaml, and stored policies deny by default and are always enabled.
// Dropping one would store a policy other than the caller asked for.
func (u *sdkPolicyUpdate) refuseContentWithoutSpec() error {
	keys := make([]string, 0, len(u.raw))
	for key := range u.raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := strings.TrimSpace(string(u.raw[key]))
		switch key {
		case "rules", "targets", "conditions":
			if value != "null" && value != "[]" {
				return &PolicyParseError{Reason: key + " can only be sent in spec_yaml"}
			}
		case "effect":
			if value != "null" && value != "0" {
				return &PolicyParseError{Reason: "stored policies deny by default; effect cannot change"}
			}
		case "enabled":
			if value != "null" && value != "true" {
				return &PolicyParseError{Reason: "stored policies are always enabled"}
			}
		}
	}
	return nil
}

// CreatePolicy handles POST /api/v1/tenants/{tenant_id}/policies - Create a new policy.
func (h *IAMHandler) CreatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse policy from body (supports both direct Policy and CreatePolicyRequest with spec_yaml)
	policy, err := parsePolicyFromBody(body, tenantID)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	// An SDK body's name selects where the policy is stored; its
	// spec_yaml document may not name another policy.
	if err := checkBodyPolicyName(body, policy, policy.Metadata.Name); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Validate policy
	if err := policy.Validate(); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Create policy
	if err := engine.CreatePolicy(ctx, tenantID, policy); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Answer with what was stored, not the caller's input.
	created, err := engine.GetPolicy(ctx, tenantID, policy.Metadata.Name)
	if err != nil {
		// The policy is already stored, so a replay would conflict.
		h.server.handleServiceError(w, r, iam.MarkReplayUnsafe(err))
		return
	}

	view, err := newPolicyReadView(created)
	if err != nil {
		h.server.handleServiceError(w, r, iam.MarkReplayUnsafe(err))
		return
	}

	RespondJSON(w, r, http.StatusCreated, view)
}

// GetPolicy handles GET /api/v1/tenants/{tenant_id}/policies/{policy_name} - Get a specific policy.
func (h *IAMHandler) GetPolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	policyName := chi.URLParam(r, "policy_name")
	if policyName == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "policy name is required"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Get policy
	policy, err := engine.GetPolicy(ctx, tenantID, policyName)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	view, err := newPolicyReadView(policy)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, view)
}

// UpdatePolicy handles PUT /api/v1/tenants/{tenant_id}/policies/{policy_name} - Update a policy.
func (h *IAMHandler) UpdatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	policyName := chi.URLParam(r, "policy_name")
	if policyName == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "policy name is required"))
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	update, err := decodeSDKPolicyUpdate(body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	var engine *iam.PolicyEngine
	var policy *iam.Policy
	if update == nil {
		// A full policy document replaces the stored policy whole.
		policy, err = parsePolicyFromBody(body, tenantID)
		if err != nil {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, err.Error()))
			return
		}
	} else {
		// An SDK-format update changes only what it sends: read the
		// stored policy under the caller's tenant and build on it.
		if engine, ok = h.policyEngine(w, r, ctx); !ok {
			return
		}
		stored, err := engine.GetPolicy(ctx, tenantID, policyName)
		if err != nil {
			h.server.handleServiceError(w, r, err)
			return
		}
		policy, err = update.apply(stored, tenantID)
		if err != nil {
			RespondIAMError(w, r, http.StatusBadRequest,
				NewIAMAPIError(ErrBadRequest, err.Error()))
			return
		}
		// The body's own name may not redirect the update either.
		if err := iam.CheckPolicyName(&iam.Policy{Metadata: iam.PolicyMetadata{Name: update.name}}, policyName); err != nil {
			h.server.handleServiceError(w, r, err)
			return
		}
	}

	// The URL selects the target; the document may not redirect it.
	if err := checkBodyPolicyName(body, policy, policyName); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	policy.Metadata.Tenant = tenantID

	// Validate policy
	if err := policy.Validate(); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	if engine == nil {
		if engine, ok = h.policyEngine(w, r, ctx); !ok {
			return
		}
	}

	// Update policy
	if err := engine.UpdatePolicy(ctx, tenantID, policy); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Answer with what was stored, not the caller's input.
	updated, err := engine.GetPolicy(ctx, tenantID, policyName)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	view, err := newPolicyReadView(updated)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, view)
}

// policyEngine returns the service's policy engine, or answers the request
// with the reason there is none and returns false.
func (h *IAMHandler) policyEngine(w http.ResponseWriter, r *http.Request, ctx context.Context) (*iam.PolicyEngine, bool) {
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return nil, false
	}
	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return nil, false
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return nil, false
	}
	return engine, true
}

// DeletePolicy handles DELETE /api/v1/tenants/{tenant_id}/policies/{policy_name} - Delete a policy.
func (h *IAMHandler) DeletePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	policyName := chi.URLParam(r, "policy_name")
	if policyName == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "policy name is required"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Delete policy
	if err := engine.DeletePolicy(ctx, tenantID, policyName); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondNoContent(w, r)
}

// ValidatePolicy handles POST /api/v1/tenants/{tenant_id}/policies/validate - Validate a policy document.
// The optional name query parameter is the name the policy will be stored
// under; a document declaring a different metadata.name is invalid.
func (h *IAMHandler) ValidatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse policy from body (supports both formats)
	policy, err := parsePolicyFromBody(body, tenantID)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, err.Error()))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Check the document against the name it will be stored under (the
	// optional ?name= query parameter), then validate it. For an SDK-format
	// body the spec_yaml document's own metadata.name is checked too, since
	// parsePolicyFromBody overrode it with the body's name.
	requested := r.URL.Query().Get("name")
	err = checkBodyPolicyName(body, policy, requested)
	if err == nil {
		err = engine.ValidatePolicy(policy)
	}
	if err != nil {
		resp := map[string]interface{}{
			"valid":  false,
			"errors": []string{err.Error()},
		}
		RespondJSON(w, r, http.StatusOK, resp)
		return
	}

	resp := map[string]interface{}{
		"valid": true,
	}
	RespondJSON(w, r, http.StatusOK, resp)
}

// TestPolicy handles POST /api/v1/tenants/{tenant_id}/policies/test - Test policy evaluation.
func (h *IAMHandler) TestPolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse check request
	var checkReq iam.CheckRequest
	if err := json.Unmarshal(body, &checkReq); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Ensure the tenant ID is set on the subject so the policy engine
	// can locate the correct tenant policies for evaluation.
	checkReq.Subject.TenantID = tenantID
	// Perform authorization check
	checkResp, err := engine.Evaluate(ctx, &checkReq)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, checkResp)
}

// CheckAccess handles POST /api/v1/pep/check - PEP single authorization check.
func (h *IAMHandler) CheckAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse check request
	var checkReq iam.CheckRequest
	if err := json.Unmarshal(body, &checkReq); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// A check is answered only for the caller's own tenant, as over gRPC.
	if err := pepSubjectTenant(ctx, "rest.PEPCheck", &checkReq.Subject); err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	// Perform authorization check
	checkResp, err := engine.Evaluate(ctx, &checkReq)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, checkResp)
}

// pepSubjectTenant confines a PEP check to the caller's own tenant, as gRPC
// does: it resolves subject.TenantID and the legacy alias subject.Tenant with
// tenantctx.Target, returns the first refusal, and sets subject.TenantID to
// the resolved tenant. Checking both refuses a foreign alias beside the
// caller's own tenant_id. An empty tenant means the caller's own.
func pepSubjectTenant(ctx context.Context, op string, subject *iam.Subject) error {
	tenantID, err := tenantctx.Target(ctx, op, subject.TenantID)
	if err != nil {
		return err
	}
	if _, err := tenantctx.Target(ctx, op, subject.Tenant); err != nil {
		return err
	}
	subject.TenantID = tenantID
	return nil
}

// BatchCheckAccess handles POST /api/v1/pep/batch-check - PEP batch authorization check.
func (h *IAMHandler) BatchCheckAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse batch request
	var batchReq struct {
		Checks     []iam.CheckRequest `json:"checks"`
		StopOnDeny bool               `json:"stop_on_deny"`
	}
	if err := json.Unmarshal(body, &batchReq); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Resolve the tenant of every check before evaluating any: a check is
	// answered only for the caller's own tenant, and one foreign tenant
	// refuses the whole call.
	for i := range batchReq.Checks {
		if err := pepSubjectTenant(ctx, "rest.PEPCheckBatch", &batchReq.Checks[i].Subject); err != nil {
			h.server.handleServiceError(w, r, err)
			return
		}
	}

	// Perform batch authorization checks
	var results []*iam.CheckResponse
	for _, checkReq := range batchReq.Checks {
		checkResp, err := engine.Evaluate(ctx, &checkReq)
		if err != nil {
			// Include error in result but continue processing
			results = append(results, &iam.CheckResponse{
				Allowed: false,
				Reason:  err.Error(),
			})
			continue
		}
		results = append(results, checkResp)
		if batchReq.StopOnDeny && !checkResp.Allowed {
			break
		}
	}

	RespondJSON(w, r, http.StatusOK, map[string]interface{}{
		"results": results,
	})
}

// SimulatePolicy handles POST /api/v1/tenants/{tenant_id}/policies/simulate - Policy simulation/dry-run.
func (h *IAMHandler) SimulatePolicy(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse simulation request
	var simReq iam.PolicySimulationRequest
	if err := json.Unmarshal(body, &simReq); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Validate required fields
	if simReq.Policy == nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "policy is required"))
		return
	}
	if simReq.CheckRequest == nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "check_request is required"))
		return
	}

	// Set tenant ID on policy
	simReq.Policy.Metadata.Tenant = tenantID

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Perform policy simulation
	result, err := engine.SimulatePolicy(ctx, &simReq)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, result)
}

// GetEffectivePermissions handles POST /api/v1/tenants/{tenant_id}/policies/effective-permissions - Calculate effective permissions.
func (h *IAMHandler) GetEffectivePermissions(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tenant_id")
	if tenantID == "" {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "tenant ID is required"))
		return
	}
	ctx, tenantID, ok := h.server.urlTenant(w, r, "rest.IAM", "tenant_id")
	if !ok {
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "failed to read request body"))
		return
	}
	defer r.Body.Close()

	// Parse effective permissions request
	var permReq iam.EffectivePermissionsRequest
	if err := json.Unmarshal(body, &permReq); err != nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "invalid JSON body"))
		return
	}

	// Validate required fields
	if permReq.Subject == nil {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "subject is required"))
		return
	}
	if len(permReq.ResourcePatterns) == 0 {
		RespondIAMError(w, r, http.StatusBadRequest,
			NewIAMAPIError(ErrBadRequest, "resource_patterns is required"))
		return
	}

	// Get policy engine
	policyEngine, ok := h.server.service.(interface {
		GetPolicyEngine(ctx context.Context) (*iam.PolicyEngine, error)
	})
	if !ok {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not available"))
		return
	}

	engine, err := policyEngine.GetPolicyEngine(ctx)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}
	if engine == nil {
		RespondIAMError(w, r, http.StatusInternalServerError,
			NewIAMAPIError(ErrInternalError, "policy engine not initialized"))
		return
	}

	// Calculate effective permissions
	result, err := engine.GetEffectivePermissions(ctx, tenantID, &permReq)
	if err != nil {
		h.server.handleServiceError(w, r, err)
		return
	}

	RespondJSON(w, r, http.StatusOK, result)
}
