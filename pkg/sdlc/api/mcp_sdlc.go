//go:build mcp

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

package api

import (
	"context"
	"encoding/json"

	coreapi "github.com/jeremyhahn/go-quicbaas/pkg/api"
	mcpapi "github.com/jeremyhahn/go-quicbaas/pkg/api/mcp"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// The Software Factory's MCP tools. Their definitions and permissions are in
// pkg/api/mcp; the server start injects these handlers into its tool registry.
// =============================================================================

// MCPHandlers answers the factory's MCP tools.
type MCPHandlers struct {
	provider SDLCServiceProvider
}

// NewMCPHandlers returns the factory's MCP tool handlers over provider, whose
// service is looked up per call.
func NewMCPHandlers(provider SDLCServiceProvider) *MCPHandlers {
	return &MCPHandlers{provider: provider}
}

// Tools maps each of the factory's MCP tools to its handler.
func (h *MCPHandlers) Tools() map[string]mcpapi.ModuleToolHandler {
	return map[string]mcpapi.ModuleToolHandler{
		"sdlc_bind":                               h.bind,
		"sdlc_unbind":                             h.unbind,
		"sdlc_binding":                            h.binding,
		"sdlc_delivery":                           h.delivery,
		"sdlc_forges":                             h.forges,
		"sdlc_onboard":                            h.onboard,
		"sdlc_project_onboard":                    h.projectOnboard,
		"sdlc_conformance":                        h.conformance,
		"sdlc_open_work":                          h.openWork,
		"sdlc_reviewer":                           h.reviewer,
		"sdlc_reviewer_set":                       h.reviewerSet,
		"sdlc_reviewer_clear":                     h.reviewerClear,
		"sdlc_issue_create":                       h.issueCreate,
		"sdlc_collaborators":                      h.collaborators,
		"sdlc_adopt_issue":                        h.adoptIssue,
		"quicbaas_sdlc_worker_image":              h.workerImage,
		"quicbaas_sdlc_worker_image_refresh":      h.workerImageRefresh,
		"quicbaas_orchestrator_attention_list":    h.attentionList,
		"quicbaas_orchestrator_attention_resolve": h.attentionResolve,
	}
}

// sdlcService resolves the factory's service, refusing on a node that does not
// run it.
func (h *MCPHandlers) sdlcService() (*service.SDLCService, error) {
	if h.provider == nil {
		return nil, coreapi.NewServiceUnavailableError("sdlc")
	}
	svc := h.provider.SDLC()
	if svc == nil {
		return nil, coreapi.NewServiceUnavailableError("sdlc")
	}
	return svc, nil
}

func (h *MCPHandlers) bind(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	raw, ok := args["binding"]
	if !ok || raw == nil {
		return nil, &sdlc.InvalidInputError{Field: "binding", Message: "is required"}
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, &sdlc.InvalidInputError{Field: "binding", Message: err.Error()}
	}
	var binding sdlc.ProjectBinding
	if err := json.Unmarshal(data, &binding); err != nil {
		return nil, &sdlc.InvalidInputError{Field: "binding", Message: err.Error()}
	}
	if binding.ProjectID == "" {
		binding.ProjectID = mcpapi.ToolString(args, "project_id")
	}
	paused := false
	if raw, present := args["paused"]; present {
		if paused, ok = raw.(bool); !ok {
			return nil, &sdlc.InvalidInputError{Field: "paused", Message: "must be a boolean"}
		}
	}
	return svc.Bind(ctx, mcpapi.ToolString(args, "tenant_id"), &binding, service.BindOptions{LeavePaused: paused})
}

func (h *MCPHandlers) unbind(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	projectID := mcpapi.ToolString(args, "project_id")
	if err := svc.Unbind(ctx, mcpapi.ToolString(args, "tenant_id"), projectID); err != nil {
		return nil, err
	}
	return map[string]interface{}{"project_id": projectID, "unbound": true}, nil
}

func (h *MCPHandlers) binding(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.Binding(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"))
}

func (h *MCPHandlers) delivery(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.Delivery(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "task_id"))
}

// onboard answers sdlc_onboard: the explicit repair verb.
func (h *MCPHandlers) onboard(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.Onboard(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"))
}

// projectOnboard answers sdlc_project_onboard: a repository
// onboarded like a bound project.
func (h *MCPHandlers) projectOnboard(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(args)
	if err != nil {
		return nil, &sdlc.InvalidInputError{Field: "arguments", Message: err.Error()}
	}
	var req sdlc.RepoOnboardRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return nil, &sdlc.InvalidInputError{Field: "arguments", Message: err.Error()}
	}
	return svc.OnboardRepo(ctx, mcpapi.ToolString(args, "tenant_id"), req)
}

// conformance answers sdlc_conformance and changes nothing.
func (h *MCPHandlers) conformance(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.Conformance(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"))
}

// openWork answers sdlc_open_work and changes nothing.
func (h *MCPHandlers) openWork(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.OpenWork(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"))
}

// forges answers sdlc_forges: the forge adapters this build
// carries.
//
// BUILD capability, not tenant data, so no tenant is derived — matching the
// REST, gRPC and embedded handlers. It is still gated on the module running,
// so a node without it answers unavailable rather than an empty list.
func (h *MCPHandlers) forges(_ context.Context, _ map[string]interface{}) (interface{}, error) {
	if _, err := h.sdlcService(); err != nil {
		return nil, err
	}
	// RegisteredForgeTypes returns its types sorted, so two reads serialize
	// identically without a second sort here.
	registered := sdlc.RegisteredForgeTypes()
	forges := make([]string, 0, len(registered))
	for _, forgeType := range registered {
		forges = append(forges, string(forgeType))
	}
	return map[string]interface{}{"forges": forges, "count": len(forges)}, nil
}

// reviewer answers sdlc_reviewer: which profile reviews one pull
// request. It changes nothing.
func (h *MCPHandlers) reviewer(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.ReviewerSelection(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"), mcpapi.ToolInt(args, "pull_request"))
}

// reviewerSet answers sdlc_reviewer_set: an operator choosing the
// reviewer profile for one pull request.
func (h *MCPHandlers) reviewerSet(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.SetReviewerOverride(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"),
		mcpapi.ToolInt(args, "pull_request"), mcpapi.ToolString(args, "profile"))
}

// reviewerClear answers sdlc_reviewer_clear: the binding's default
// reviews the pull request again.
func (h *MCPHandlers) reviewerClear(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.ClearReviewerOverride(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"), mcpapi.ToolInt(args, "pull_request"))
}

// adoptIssue answers sdlc_adopt_issue: the issue's task is created
// and the issue handed back to the factory.
func (h *MCPHandlers) adoptIssue(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.AdoptIssue(ctx, mcpapi.ToolString(args, "tenant_id"), sdlc.AdoptIssueRequest{
		ProjectID:   mcpapi.ToolString(args, "project_id"),
		Issue:       mcpapi.ToolInt(args, "issue"),
		PullRequest: mcpapi.ToolInt(args, "pull_request"),
		Ruling:      mcpapi.ToolString(args, "ruling"),
	})
}

// workerImage answers quicbaas_sdlc_worker_image: the refresh loop's state
// and its last pass. A host verb, so no tenant is derived.
func (h *MCPHandlers) workerImage(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.WorkerImageStatus(ctx)
}

// workerImageRefresh answers quicbaas_sdlc_worker_image_refresh: queue a
// pass and report the status it left behind.
func (h *MCPHandlers) workerImageRefresh(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	return svc.RefreshWorkerImage(ctx)
}

// issueCreate answers sdlc_issue_create: an operator filing an
// issue on the project's bound repository.
func (h *MCPHandlers) issueCreate(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	labels, err := sdlcStringList(args, "labels")
	if err != nil {
		return nil, err
	}
	return svc.FileIssue(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"), sdlc.IssueFiling{
		Title: mcpapi.ToolString(args, "title"), Body: mcpapi.ToolString(args, "body"), Labels: labels, Parent: mcpapi.ToolInt(args, "parent"),
	})
}

// collaborators answers sdlc_collaborators and changes nothing.
func (h *MCPHandlers) collaborators(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	users, err := svc.Collaborators(ctx, mcpapi.ToolString(args, "tenant_id"), mcpapi.ToolString(args, "project_id"))
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"users": users, "count": len(users)}, nil
}

// sdlcStringList reads an optional list of strings, refusing any other shape
// rather than dropping what it cannot read.
func sdlcStringList(args map[string]interface{}, key string) ([]string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]interface{})
	if !ok {
		return nil, &sdlc.InvalidInputError{Field: key, Message: "must be a list of strings"}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok {
			return nil, &sdlc.InvalidInputError{Field: key, Message: "must be a list of strings"}
		}
		out = append(out, value)
	}
	return out, nil
}

// attentionList handles the
// quicbaas_orchestrator_attention_list tool.
func (h *MCPHandlers) attentionList(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	attention := svc.Attention()
	if attention == nil {
		return nil, coreapi.NewServiceUnavailableError("sdlc")
	}

	ctx, tenantID, err := mcpapi.OrchestratorTenantContext(ctx, args)
	if err != nil {
		return nil, err
	}
	filter := sdlc.AttentionFilter{
		ProjectID: mcpapi.ToolString(args, "project_id"),
		Kind:      sdlc.AttentionKind(mcpapi.ToolString(args, "kind")),
	}
	page := &orchestration.Page{
		Limit: mcpapi.ToolInt(args, "limit"), Offset: mcpapi.ToolInt(args, "offset"),
		Sort: mcpapi.ToolString(args, "sort"), Query: mcpapi.ToolString(args, "q"),
	}

	result, err := attention.List(ctx, tenantID, filter, page)
	if err != nil {
		return nil, err
	}
	envelope := result.Envelope("items")
	envelope["count"] = len(result.Items)
	return mcpapi.MarshalToolResult(envelope)
}

// attentionResolve handles the
// quicbaas_orchestrator_attention_resolve tool.
func (h *MCPHandlers) attentionResolve(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	svc, err := h.sdlcService()
	if err != nil {
		return nil, err
	}
	attention := svc.Attention()
	if attention == nil {
		return nil, coreapi.NewServiceUnavailableError("sdlc")
	}

	taskID := mcpapi.ToolString(args, "task_id")
	if taskID == "" {
		return nil, coreapi.NewRequiredFieldError("task_id")
	}
	action := mcpapi.ToolString(args, "action")
	if action == "" {
		return nil, coreapi.NewRequiredFieldError("action")
	}

	ctx, tenantID, err := mcpapi.OrchestratorTenantContext(ctx, args)
	if err != nil {
		return nil, err
	}
	item, err := attention.Resolve(ctx, tenantID, taskID, sdlc.AttentionResolution{
		Action: sdlc.AttentionAction(action), Answer: mcpapi.ToolString(args, "answer"),
	})
	if err != nil {
		return nil, err
	}
	return mcpapi.MarshalToolResult(item)
}
