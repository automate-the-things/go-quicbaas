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

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Mock Agent Admin Service
// =============================================================================

type mockFleetAdminService struct {
	disableFunc func(context.Context, *service.DisableFleetNodeRequest) (*service.DisableFleetNodeResponse, error)
	enableFunc  func(context.Context, *service.EnableFleetNodeRequest) (*service.EnableFleetNodeResponse, error)
}

func (m *mockFleetAdminService) DisableFleetNode(ctx context.Context, req *service.DisableFleetNodeRequest) (*service.DisableFleetNodeResponse, error) {
	if m.disableFunc != nil {
		return m.disableFunc(ctx, req)
	}
	return &service.DisableFleetNodeResponse{NodeID: req.NodeID, Disabled: true}, nil
}

func (m *mockFleetAdminService) EnableFleetNode(ctx context.Context, req *service.EnableFleetNodeRequest) (*service.EnableFleetNodeResponse, error) {
	if m.enableFunc != nil {
		return m.enableFunc(ctx, req)
	}
	return &service.EnableFleetNodeResponse{}, nil
}

func (m *mockFleetAdminService) GetFleetNodeRegistration(ctx context.Context, req *service.GetFleetNodeRegistrationRequest) (*service.GetFleetNodeRegistrationResponse, error) {
	return &service.GetFleetNodeRegistrationResponse{}, nil
}

func (m *mockFleetAdminService) ListFleetNodeRegistrations(ctx context.Context, req *service.ListFleetNodeRegistrationsRequest) (*service.ListFleetNodeRegistrationsResponse, error) {
	return &service.ListFleetNodeRegistrationsResponse{}, nil
}

// =============================================================================
// Mock QuicBaaS service wiring Project + FleetAdmin
// =============================================================================

type projectAdminMockQuicBaaS struct {
	mockService
	projectSvc service.ProjectService
	adminSvc   service.FleetAdminService
}

func (m *projectAdminMockQuicBaaS) Project() service.ProjectService {
	return m.projectSvc
}

func (m *projectAdminMockQuicBaaS) FleetAdmin() service.FleetAdminService {
	return m.adminSvc
}

func newProjectAdminRegistry(t *testing.T, projectSvc service.ProjectService, adminSvc service.FleetAdminService) *ToolRegistry {
	t.Helper()
	log, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
	svc := &projectAdminMockQuicBaaS{projectSvc: projectSvc, adminSvc: adminSvc}
	return NewToolRegistry(svc, log)
}

// =============================================================================
// Agent Admin Tool Tests
// =============================================================================

func TestExecuteAgentAdminTool_HappyPaths(t *testing.T) {
	reg := newProjectAdminRegistry(t, nil, &mockFleetAdminService{})
	ctx := context.Background()

	cases := []struct {
		name string
		args map[string]interface{}
	}{
		{"quicbaas_fleet_disable", map[string]interface{}{"tenant_id": "t1", "node_id": "a1"}},
		{"quicbaas_fleet_enable", map[string]interface{}{"tenant_id": "t1", "node_id": "a1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := reg.executeFleetAdminTool(ctx, tc.name, tc.args)
			require.NoError(t, err)
			require.NotNil(t, result)
		})
	}
}

func TestExecuteAgentAdminTool_AdminServiceUnavailable(t *testing.T) {
	// FleetAdmin() returns nil -> disable/enable should fail.
	reg := newProjectAdminRegistry(t, nil, nil)
	ctx := context.Background()

	for _, name := range []string{"quicbaas_fleet_disable", "quicbaas_fleet_enable"} {
		t.Run(name, func(t *testing.T) {
			_, err := reg.executeFleetAdminTool(ctx, name, map[string]interface{}{})
			require.Error(t, err)
		})
	}
}

func TestExecuteAgentAdminTool_ServiceError(t *testing.T) {
	sentinel := errors.New("admin boom")
	adminSvc := &mockFleetAdminService{
		disableFunc: func(context.Context, *service.DisableFleetNodeRequest) (*service.DisableFleetNodeResponse, error) {
			return nil, sentinel
		},
		enableFunc: func(context.Context, *service.EnableFleetNodeRequest) (*service.EnableFleetNodeResponse, error) {
			return nil, sentinel
		},
	}
	reg := newProjectAdminRegistry(t, nil, adminSvc)
	ctx := context.Background()

	for _, name := range []string{"quicbaas_fleet_disable", "quicbaas_fleet_enable"} {
		t.Run(name, func(t *testing.T) {
			_, err := reg.executeFleetAdminTool(ctx, name, map[string]interface{}{})
			require.ErrorIs(t, err, sentinel)
		})
	}
}

func TestExecuteAgentAdminTool_UnknownTool(t *testing.T) {
	reg := newProjectAdminRegistry(t, nil, &mockFleetAdminService{})
	_, err := reg.executeFleetAdminTool(context.Background(), "agent_unknown", map[string]interface{}{})
	require.Error(t, err)
}

func TestIsAgentAdminTool(t *testing.T) {
	assert.True(t, isFleetAdminTool("quicbaas_fleet_disable"))
	assert.False(t, isFleetAdminTool("project_grant_fleet_node"))
	assert.False(t, isFleetAdminTool(""))
}
