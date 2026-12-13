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

package main

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	orchestratorSDK "github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// This file extends mockOrchestratorClient (defined in orchestrator_test.go)
// with the session history / subscription methods added in Phase 4. Keeping
// the extension here avoids disturbing the primary mock definition while
// ensuring the test build compiles against the full OrchestratorClient
// interface.

// mockSessionOverrides holds the optional overrides for session subscription
// and history. Because a Go struct can't be re-opened across files, the
// overrides live in a package-level map keyed by the mock pointer. Tests
// attach a callback via setSessionHistoryFn / setSubscribeSessionEventsFn
// and it is invoked from the method implementations below.
type mockSessionOverrides struct {
	history      func(ctx context.Context, req *orchestratorSDK.GetSessionHistoryRequest) (*orchestratorSDK.GetSessionHistoryResponse, error)
	conversation func(ctx context.Context, req *orchestratorSDK.GetSessionConversationRequest) (*orchestratorSDK.GetSessionConversationResponse, error)
	subscribe    func(ctx context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error)
	spend        func(ctx context.Context, req *orchestratorSDK.GetSpendReportRequest) (*orchestratorSDK.GetSpendReportResponse, error)
	getPolicy    func(ctx context.Context, req *orchestratorSDK.GetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error)
	setPolicy    func(ctx context.Context, req *orchestratorSDK.SetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error)
}

// overridesFor returns the mock's override set, creating it on first use.
func overridesFor(m *mockOrchestratorClient) *mockSessionOverrides {
	o, ok := mockSessionOverrideRegistry[m]
	if !ok {
		o = &mockSessionOverrides{}
		mockSessionOverrideRegistry[m] = o
	}
	return o
}

var mockSessionOverrideRegistry = map[*mockOrchestratorClient]*mockSessionOverrides{}

// setSessionHistoryFn installs a history override for the given mock.
func setSessionHistoryFn(m *mockOrchestratorClient, fn func(ctx context.Context, req *orchestratorSDK.GetSessionHistoryRequest) (*orchestratorSDK.GetSessionHistoryResponse, error)) {
	o, ok := mockSessionOverrideRegistry[m]
	if !ok {
		o = &mockSessionOverrides{}
		mockSessionOverrideRegistry[m] = o
	}
	o.history = fn
}

// setSessionConversationFn installs a conversation override for the given mock.
func setSessionConversationFn(m *mockOrchestratorClient, fn func(ctx context.Context, req *orchestratorSDK.GetSessionConversationRequest) (*orchestratorSDK.GetSessionConversationResponse, error)) {
	o, ok := mockSessionOverrideRegistry[m]
	if !ok {
		o = &mockSessionOverrides{}
		mockSessionOverrideRegistry[m] = o
	}
	o.conversation = fn
}

// setSpendReportFn installs a spend-report override for the given mock.
func setSpendReportFn(m *mockOrchestratorClient, fn func(ctx context.Context, req *orchestratorSDK.GetSpendReportRequest) (*orchestratorSDK.GetSpendReportResponse, error)) {
	o, ok := mockSessionOverrideRegistry[m]
	if !ok {
		o = &mockSessionOverrides{}
		mockSessionOverrideRegistry[m] = o
	}
	o.spend = fn
}

// setSubscribeSessionEventsFn installs a subscribe override for the given mock.
func setSubscribeSessionEventsFn(m *mockOrchestratorClient, fn func(ctx context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error)) {
	o, ok := mockSessionOverrideRegistry[m]
	if !ok {
		o = &mockSessionOverrides{}
		mockSessionOverrideRegistry[m] = o
	}
	o.subscribe = fn
}

// clearSessionOverrides removes any overrides attached to the mock. Tests
// should call this in t.Cleanup to avoid leaking entries across runs.
func clearSessionOverrides(m *mockOrchestratorClient) {
	delete(mockSessionOverrideRegistry, m)
}

// GetSessionHistory satisfies orchestratorSDK.Client. Returns an empty page
// by default; tests install overrides via setSessionHistoryFn.
func (m *mockOrchestratorClient) GetSessionHistory(ctx context.Context, req *orchestratorSDK.GetSessionHistoryRequest) (*orchestratorSDK.GetSessionHistoryResponse, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.history != nil {
		return o.history(ctx, req)
	}
	return &orchestratorSDK.GetSessionHistoryResponse{
		Events:  []*orchestratorSDK.SessionEventEnvelope{},
		NextSeq: 0,
	}, nil
}

// GetSessionConversation satisfies orchestratorSDK.Client. Returns an empty
// page by default; tests install overrides via setSessionConversationFn.
func (m *mockOrchestratorClient) GetSessionConversation(ctx context.Context, req *orchestratorSDK.GetSessionConversationRequest) (*orchestratorSDK.GetSessionConversationResponse, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.conversation != nil {
		return o.conversation(ctx, req)
	}
	return &orchestratorSDK.GetSessionConversationResponse{
		SessionID: req.SessionID,
		Turns:     []*orchestratorSDK.SessionTurn{},
	}, nil
}

// GetSpendReport satisfies orchestratorSDK.Client. Returns an empty tenant
// report by default; tests install overrides via setSpendReportFn.
func (m *mockOrchestratorClient) GetSpendReport(ctx context.Context, req *orchestratorSDK.GetSpendReportRequest) (*orchestratorSDK.GetSpendReportResponse, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.spend != nil {
		return o.spend(ctx, req)
	}
	return &orchestratorSDK.GetSpendReportResponse{
		Level:    orchestratorSDK.SpendLevelTenant,
		TenantID: req.TenantID,
	}, nil
}

// GetTenantSpendPolicy satisfies orchestratorSDK.Client. It answers an
// unmetered tenant unless a test installed an override.
func (m *mockOrchestratorClient) GetTenantSpendPolicy(ctx context.Context, req *orchestratorSDK.GetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.getPolicy != nil {
		return o.getPolicy(ctx, req)
	}
	return &orchestratorSDK.TenantSpendPolicy{TenantID: req.TenantID}, nil
}

// SetTenantSpendPolicy satisfies orchestratorSDK.Client. It echoes the limits
// unless a test installed an override.
func (m *mockOrchestratorClient) SetTenantSpendPolicy(ctx context.Context, req *orchestratorSDK.SetTenantSpendPolicyRequest) (*orchestratorSDK.TenantSpendPolicy, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.setPolicy != nil {
		return o.setPolicy(ctx, req)
	}
	return &orchestratorSDK.TenantSpendPolicy{TenantID: req.TenantID, Limits: req.Limits}, nil
}

// SubscribeSessionEvents satisfies orchestratorSDK.Client. Returns an error
// by default to simulate a transport that does not support streaming; tests
// install overrides via setSubscribeSessionEventsFn.
func (m *mockOrchestratorClient) SubscribeSessionEvents(ctx context.Context, req *orchestratorSDK.SubscribeSessionEventsRequest) (<-chan *orchestratorSDK.SessionEventEnvelope, error) {
	if o, ok := mockSessionOverrideRegistry[m]; ok && o.subscribe != nil {
		return o.subscribe(ctx, req)
	}
	return nil, errors.New(errors.ErrUnavailable, "orchestrator.SubscribeSessionEvents", "streaming not supported")
}

// Inference satisfies OrchestratorClient. Delegates to inferenceFn when set.
func (m *mockOrchestratorClient) Inference(ctx context.Context, req *orchestratorSDK.InferenceRequest) (*orchestratorSDK.InferenceResponse, error) {
	if m.inferenceFn != nil {
		return m.inferenceFn(ctx, req)
	}
	return &orchestratorSDK.InferenceResponse{}, nil
}

// InferenceStream satisfies OrchestratorClient. Delegates to inferenceStreamFn when set.
func (m *mockOrchestratorClient) InferenceStream(ctx context.Context, req *orchestratorSDK.InferenceRequest) (<-chan *orchestratorSDK.InferenceChunk, error) {
	if m.inferenceStreamFn != nil {
		return m.inferenceStreamFn(ctx, req)
	}
	ch := make(chan *orchestratorSDK.InferenceChunk)
	close(ch)
	return ch, nil
}

// ---------------------------------------------------------------------------
// Remaining orchestratorSDK.Client satisfiers (workflows, artifacts, agent
// enable/disable, child jobs). The CLI surface in orchestrator_test.go does not
// exercise these, but the desktop Wails SessionBinding casts the mock to the
// full quicbaas.OrchestratorClient (= orchestratorSDK.Client) alias, so the mock
// must implement the entire interface. These return benign zero values; install
// behaviour via the override registry above if a future test needs it.
// ---------------------------------------------------------------------------

// CreateWorkflow satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) CreateWorkflow(ctx context.Context, req *orchestratorSDK.CreateWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error) {
	if m.createWorkflowFn != nil {
		return m.createWorkflowFn(ctx, req)
	}
	return &orchestratorSDK.WorkflowDefinition{}, nil
}

// ListWorkflows satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) ListWorkflows(ctx context.Context, req *orchestratorSDK.ListWorkflowsRequest) (*orchestratorSDK.ListWorkflowsResponse, error) {
	return &orchestratorSDK.ListWorkflowsResponse{Workflows: []*orchestratorSDK.WorkflowDefinition{}}, nil
}

// GetWorkflow satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) GetWorkflow(ctx context.Context, req *orchestratorSDK.GetWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error) {
	if m.getWorkflowFn != nil {
		return m.getWorkflowFn(ctx, req)
	}
	return &orchestratorSDK.WorkflowDefinition{}, nil
}

// UpdateWorkflow satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) UpdateWorkflow(ctx context.Context, req *orchestratorSDK.UpdateWorkflowRequest) (*orchestratorSDK.WorkflowDefinition, error) {
	if m.updateWorkflowFn != nil {
		return m.updateWorkflowFn(ctx, req)
	}
	return &orchestratorSDK.WorkflowDefinition{}, nil
}

// DeleteWorkflow satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) DeleteWorkflow(ctx context.Context, req *orchestratorSDK.DeleteWorkflowRequest) error {
	return nil
}

// EnableFleetNode satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) EnableFleetNode(ctx context.Context, req *orchestratorSDK.EnableFleetNodeRequest) (*orchestratorSDK.EnableFleetNodeResponse, error) {
	return &orchestratorSDK.EnableFleetNodeResponse{}, nil
}

// RotateSessionAccount satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) RotateSessionAccount(ctx context.Context, req *orchestratorSDK.RotateSessionAccountRequest) (*orchestratorSDK.RotateSessionAccountResponse, error) {
	if m.rotateAccountFn != nil {
		return m.rotateAccountFn(ctx, req)
	}
	return &orchestratorSDK.RotateSessionAccountResponse{SessionID: req.SessionID}, nil
}

// DisableFleetNode satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) DisableFleetNode(ctx context.Context, req *orchestratorSDK.DisableFleetNodeRequest) (*orchestratorSDK.DisableFleetNodeResponse, error) {
	return &orchestratorSDK.DisableFleetNodeResponse{}, nil
}

// SubmitTaskArtifacts satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) SubmitTaskArtifacts(ctx context.Context, req *orchestratorSDK.SubmitTaskArtifactsRequest) (*orchestratorSDK.SubmitTaskArtifactsResponse, error) {
	return &orchestratorSDK.SubmitTaskArtifactsResponse{}, nil
}

// GetTaskArtifact satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) GetTaskArtifact(ctx context.Context, req *orchestratorSDK.GetTaskArtifactRequest) (*orchestratorSDK.TaskArtifact, error) {
	return &orchestratorSDK.TaskArtifact{}, nil
}

// ListTaskArtifacts satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) ListTaskArtifacts(ctx context.Context, req *orchestratorSDK.ListTaskArtifactsRequest) (*orchestratorSDK.ListTaskArtifactsResponse, error) {
	return &orchestratorSDK.ListTaskArtifactsResponse{}, nil
}

// SpawnChildJob satisfies orchestratorSDK.Client.
func (m *mockOrchestratorClient) SpawnChildJob(ctx context.Context, req *orchestratorSDK.SpawnChildJobRequest) (*orchestratorSDK.SpawnChildJobResponse, error) {
	return &orchestratorSDK.SpawnChildJobResponse{}, nil
}
