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

//go:build integration && rag

package orchestration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestE2E_OrchestratorCLI_REST exercises all orchestrator operations via the
// REST API in an end-to-end flow: create task, list, claim, complete, and
// verify the health endpoint.
func TestE2E_OrchestratorCLI_REST(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tenantID := operatorTenantID(t)
	baseURL := env.quicbaasURL + "/api/v1/orchestrator"

	// Step 1: Health check.
	t.Run("HealthCheck", func(t *testing.T) {
		var healthResult map[string]interface{}
		resp, err := getJSON(ctx, baseURL+"/health", &healthResult)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}
		require.Equal(t, http.StatusOK, resp.StatusCode, "health endpoint should return 200")
		require.Equal(t, "healthy", healthResult["status"])
	})

	// Step 2: Create a task via REST.
	var createdTaskID string
	t.Run("CreateTask", func(t *testing.T) {
		createPayload := map[string]interface{}{
			"tenant_id":   tenantID,
			"subject":     "REST multi-protocol task",
			"team_name":   "platform-team",
			"description": "Task created during multi-protocol REST test",
		}

		resp, err := postJSON(ctx, baseURL+"/tasks", createPayload)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusCreated, resp.StatusCode, "create task should return 201")

		var task orchestration.Task
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		require.NoError(t, json.Unmarshal(body, &task))
		require.NotEmpty(t, task.ID)

		createdTaskID = task.ID
	})

	// Step 3: List tasks for the tenant.
	t.Run("ListTasks", func(t *testing.T) {
		if createdTaskID == "" {
			t.Fatal("no task created in previous step")
		}

		var listResult struct {
			Tasks []*orchestration.Task `json:"tasks"`
		}
		resp, err := getJSON(ctx, baseURL+"/tasks?tenant_id="+tenantID, &listResult)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		assert.Equal(t, http.StatusOK, resp.StatusCode)
		found := false
		for _, task := range listResult.Tasks {
			if task.ID == createdTaskID {
				found = true
				assert.Equal(t, orchestration.TaskStatusPending, task.Status)
				assert.Equal(t, "platform-team", task.TeamName)
				break
			}
		}
		assert.True(t, found, "created task should appear in list")
	})

	// Step 4: Claim the task. The route is POST /tasks/{taskID}/claim with
	// agent_id in the request body and tenant_id as a query parameter.
	t.Run("ClaimTask", func(t *testing.T) {
		if createdTaskID == "" {
			t.Fatal("no task created")
		}

		claimPayload := map[string]interface{}{
			"agent_id": "rest-agent-01",
		}

		claimURL := baseURL + "/tasks/" + createdTaskID + "/claim?tenant_id=" + tenantID
		resp, err := postJSON(ctx, claimURL, claimPayload)
		require.NoError(t, err)
		defer resp.Body.Close()

		assert.Equal(t, http.StatusOK, resp.StatusCode, "claim should return 200")
	})

	// Step 5: Complete the task. The route is POST /tasks/{taskID}/complete with
	// result in the request body and tenant_id as a query parameter.
	t.Run("CompleteTask", func(t *testing.T) {
		if createdTaskID == "" {
			t.Fatal("no task created")
		}

		completePayload := map[string]interface{}{
			"result": map[string]interface{}{
				"output": "completed via REST multi-protocol test",
			},
		}

		completeURL := baseURL + "/tasks/" + createdTaskID + "/complete?tenant_id=" + tenantID
		resp, err := postJSON(ctx, completeURL, completePayload)
		require.NoError(t, err)
		defer resp.Body.Close()

		require.Equal(t, http.StatusOK, resp.StatusCode, "complete should return 200")

		requireTaskCompleted(ctx, t, tenantID, createdTaskID, "completed via REST multi-protocol test")
	})

	// Step 6: List backends. The handler returns {"backends": [...]}. Which
	// backends are registered depends on the cluster, so only the key is checked.
	t.Run("ListBackends", func(t *testing.T) {
		var backendsResult map[string]json.RawMessage
		resp, err := getJSON(ctx, baseURL+"/backends?tenant_id="+tenantID, &backendsResult)
		require.NoError(t, err)
		if resp.Body != nil {
			defer resp.Body.Close()
		}

		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Contains(t, backendsResult, "backends")
	})
}

// TestE2E_OrchestratorCLI_gRPC verifies that the gRPC orchestrator service
// answers a health check with a report and a timestamp.
func TestE2E_OrchestratorCLI_gRPC(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tlsCfg, err := helpers.IntegrationTLSConfig()
	require.NoError(t, err, "load integration TLS config")
	conn, err := grpc.NewClient(helpers.GetTestEndpoint(),
		grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		grpc.WithPerRPCCredentials(helpers.TenantOperatorGRPCCredentials(t)),
	)
	require.NoError(t, err, "create the gRPC client")
	defer conn.Close()

	t.Run("HealthCheck", func(t *testing.T) {
		// An empty tenant means the caller's own.
		resp, err := pb.NewOrchestratorServiceClient(conn).Health(ctx, &pb.OrchestratorHealthRequest{})
		require.NoError(t, err, "orchestrator health should succeed over gRPC")
		require.NotNil(t, resp.GetReport(), "the answer must hold a report")
		require.NotNil(t, resp.GetTimestamp(), "the answer must hold a timestamp")
	})
}
