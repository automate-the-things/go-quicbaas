//go:build mcp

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

package mcp

import (
	"context"
	"sync"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/giteafake"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/qrdbnode"
)

// The orchestrator's attention tools read and resolve the SDLC module's
// inbox, so their tests run over a real SDLC service.

// newMCPSDLCRegistry is a tool registry over a real SDLC service with one
// bindable project, "p1", whose forge is an in-memory Gitea.
func newMCPSDLCRegistry(t *testing.T) (*ToolRegistry, *giteafake.Server) {
	t.Helper()
	registry, forge, _ := newMCPSDLCRig(t)
	return registry, forge
}

// newMCPSDLCRig is newMCPSDLCRegistry plus the project store, for tests that
// read back what a bind wrote to the project.
func newMCPSDLCRig(t *testing.T) (*ToolRegistry, *giteafake.Server, *mcpSDLCProjects) {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	if err != nil {
		t.Fatal(err)
	}
	forge := giteafake.New(t, "acme", "p1")
	store, err := sdlc.NewStore(&mcpSDLCResolver{})
	if err != nil {
		t.Fatal(err)
	}
	n := qrdbnode.Shared(t)
	routes, err := sdlc.NewWebhookRouteIndex(n.Transaction, n.KV)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := sdlc.NewRepoHostGuard([]string{"forge.test"}, false)
	if err != nil {
		t.Fatal(err)
	}
	projects := &mcpSDLCProjects{projects: map[string]*orchestration.Project{"p1": {
		ID: "p1", TenantID: "tenant-a", Name: "p1",
		Git: orchestration.ProjectGit{
			RepoURL: "https://forge.test/acme/p1.git",
			Author:  orchestration.GitAuthor{Name: "agent", Email: "agent@example.test"},
			Signing: orchestration.CommitSigning{Enabled: true, Key: orchestration.KMSKeyRef{Name: "agent"}},
		},
	}}}
	svc, err := service.NewSDLCService(service.SDLCServiceConfig{
		Store: store, Routes: routes, Guard: guard, Projects: projects, ProjectWriter: projects,
		Secrets: mcpSDLCSecrets{}, WebhookPublicURL: "https://factory.test", Tasks: &mockAgentService{},
		Auditor: &mcpIssueAuditor{},
		Agents:  mcpSDLCAgents{},
	})
	if err != nil {
		t.Fatal(err)
	}
	mock := testutil.NewMockQuicBaaS()
	mock.SetSDLCService(svc)
	return NewToolRegistry(mock, log), forge, projects
}

// mcpIssueAuditor accepts every filing the MCP rig's service audits.
type mcpIssueAuditor struct{}

func (mcpIssueAuditor) RecordIssueFiled(context.Context, sdlc.IssueFiledEvent) {}

type mcpSDLCResolver struct {
	mu     sync.Mutex
	stores map[string]qrdbsdk.KVStore
}

func (r *mcpSDLCResolver) Resolve(_ context.Context, tenantID string) (qrdbsdk.KVStore, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stores == nil {
		r.stores = map[string]qrdbsdk.KVStore{}
	}
	store, ok := r.stores[tenantID]
	if !ok {
		store = qrdbsdk.NewMemoryKVStore()
		r.stores[tenantID] = store
	}
	return store, nil
}

// mcpSDLCProjects answers GetProject from a map and persists the autonomy flag
// a bind turns on.
type mcpSDLCProjects struct {
	service.ProjectService
	mu       sync.Mutex
	projects map[string]*orchestration.Project
}

func (p *mcpSDLCProjects) GetProject(_ context.Context, req *service.GetProjectRequest) (*service.GetProjectResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	project, ok := p.projects[req.ProjectID]
	if !ok {
		return nil, &service.ProjectNotFoundError{TenantID: req.TenantID, ProjectID: req.ProjectID}
	}
	return &service.GetProjectResponse{Project: project}, nil
}

func (p *mcpSDLCProjects) Update(_ context.Context, project *orchestration.Project) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.projects[project.ID] = project
	return nil
}

// mcpSDLCSecrets resolves every secret, so every reviewer token binds.
type mcpSDLCSecrets struct{ service.SecretsService }

func (mcpSDLCSecrets) GetSecret(context.Context, *service.GetSecretRequest) (*service.GetSecretResponse, error) {
	return &service.GetSecretResponse{Data: []byte("x")}, nil
}

// mcpSDLCAgents is the rig's agent catalog: the same Agents in every tenant.
type mcpSDLCAgents struct{}

func (mcpSDLCAgents) Catalogue(context.Context, string) (orchestration.AgentCatalogue, error) {
	agent := func(id, backend, model string, roles ...orchestration.AgentRole) orchestration.Agent {
		return orchestration.Agent{ID: id, Name: id, Backend: backend, Model: model, Roles: roles}
	}
	catalogue := orchestration.AgentCatalogue{Agents: map[string]orchestration.Agent{}, Pools: map[string]orchestration.AgentPool{}}
	for _, a := range []orchestration.Agent{
		agent("claude-coder", "claude", "claude-opus-5-5", orchestration.AgentRoleCoding, orchestration.AgentRoleTriage),
		agent("codex-reviewer", "codex", "gpt-5.5", orchestration.AgentRoleReview),
		agent("qwen-reviewer", "ollama-agent", "qwen3.8:27b-q4_K_M", orchestration.AgentRoleReview),
	} {
		catalogue.Agents[a.ID] = a
	}
	return catalogue, nil
}
