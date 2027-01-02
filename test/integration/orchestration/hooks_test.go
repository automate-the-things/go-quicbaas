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
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestE2E_HookReceiver_TaskCreated verifies that a hook event for task creation
// results in the task being stored and retrievable through the AgentService.
func TestE2E_HookReceiver_TaskCreated(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tenantID := operatorTenantID(t)

	// POST a task-created hook event to the orchestrator webhook endpoint.
	hookPayload := map[string]interface{}{
		"event_type": "task.created",
		"tenant_id":  tenantID,
		"task": map[string]interface{}{
			"subject":   "Hook-created task",
			"team_name": "backend-team",
			"metadata": map[string]string{
				"source": "webhook",
			},
		},
	}

	resp, err := postJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/hooks", hookPayload)
	require.NoError(t, err, "POST hook event should succeed")
	defer resp.Body.Close()

	require.Equal(t, http.StatusAccepted, resp.StatusCode, "hook endpoint should return 202")

	// The answer is the created task.
	var created orchestration.Task
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&created), "decode the created task")
	require.NotEmpty(t, created.ID, "created task must have an ID")

	// Verify the task was stored by listing tasks for the tenant.
	var listResult struct {
		Tasks []orchestration.Task `json:"tasks"`
	}
	listResp, err := getJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/tasks?tenant_id="+tenantID, &listResult)
	require.NoError(t, err, "GET tasks should succeed")
	require.Equal(t, http.StatusOK, listResp.StatusCode, "GET tasks should return 200")

	found := false
	for _, task := range listResult.Tasks {
		if task.ID == created.ID {
			found = true
			assert.Equal(t, "Hook-created task", task.Subject)
			assert.Equal(t, "backend-team", task.TeamName)
			assert.Equal(t, orchestration.TaskStatusPending, task.Status)
			assert.Equal(t, "webhook", task.Metadata["source"])
			break
		}
	}
	require.True(t, found, "hook-created task should be retrievable")
}

// TestE2E_HookReceiver_TaskCompleted verifies that a hook event for task
// completion updates the task state to completed.
func TestE2E_HookReceiver_TaskCompleted(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tenantID := operatorTenantID(t)

	// First create a task via the API.
	createPayload := map[string]interface{}{
		"tenant_id": tenantID,
		"subject":   "Task to complete via hook",
		"team_name": "qa-team",
	}
	createResp, err := postJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/tasks", createPayload)
	require.NoError(t, err, "create task should succeed")
	defer createResp.Body.Close()
	require.Equal(t, http.StatusCreated, createResp.StatusCode, "create task should return 201")

	var createdTask orchestration.Task
	decodeErr := json.NewDecoder(createResp.Body).Decode(&createdTask)
	require.NoError(t, decodeErr, "decode created task should succeed")
	require.NotEmpty(t, createdTask.ID, "created task must have an ID")

	// Claim the task so it can be completed. The route is
	// POST /api/v1/orchestrator/tasks/{taskID}/claim with agent_id in the body.
	claimPayload := map[string]interface{}{
		"agent_id": "agent-hook-test",
	}
	claimURL := env.quicbaasURL + "/api/v1/orchestrator/tasks/" + createdTask.ID + "/claim?tenant_id=" + tenantID
	claimResp, err := postJSON(ctx, claimURL, claimPayload)
	require.NoError(t, err, "claim task should succeed")
	defer claimResp.Body.Close()
	require.Equal(t, http.StatusOK, claimResp.StatusCode,
		"claim should return 200, got %d", claimResp.StatusCode)

	// POST a task-completed hook event.
	hookPayload := map[string]interface{}{
		"event_type": "task.completed",
		"tenant_id":  tenantID,
		"task_id":    createdTask.ID,
		"result": map[string]interface{}{
			"output": "completed via webhook hook",
		},
	}

	resp, err := postJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/hooks", hookPayload)
	require.NoError(t, err, "POST completion hook should succeed")
	defer resp.Body.Close()

	require.Equal(t, http.StatusAccepted, resp.StatusCode, "hook endpoint should return 202")

	var answer struct {
		TaskID    string `json:"task_id"`
		Completed bool   `json:"completed"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer), "decode the hook answer")
	require.Equal(t, createdTask.ID, answer.TaskID)
	require.True(t, answer.Completed, "the hook should report the task completed")

	requireTaskCompleted(ctx, t, tenantID, createdTask.ID, "completed via webhook hook")
}

// TestE2E_HookReceiver_TeammateIdle verifies that posting an idle event
// is acknowledged by the hook endpoint, which answers with the agent and the
// number of pending tasks.
func TestE2E_HookReceiver_TeammateIdle(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	hookPayload := map[string]interface{}{
		"event_type": "teammate.idle",
		"tenant_id":  operatorTenantID(t),
		"agent_id":   "agent-idle-01",
		"metadata": map[string]string{
			"capabilities": "golang,testing",
		},
	}

	resp, err := postJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/hooks", hookPayload)
	require.NoError(t, err, "POST idle hook should succeed")
	defer resp.Body.Close()

	require.Equal(t, http.StatusAccepted, resp.StatusCode, "hook endpoint should return 202 for idle event")

	var answer struct {
		AgentID      string `json:"agent_id"`
		Acknowledged bool   `json:"acknowledged"`
		PendingTasks *int   `json:"pending_tasks"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer), "decode the hook answer")
	require.Equal(t, "agent-idle-01", answer.AgentID)
	require.True(t, answer.Acknowledged, "the idle event should be acknowledged")
	require.NotNil(t, answer.PendingTasks, "the answer must hold pending_tasks")
}

// TestE2E_HookReceiver_InvalidPayload verifies that an empty request body is
// refused with 400.
func TestE2E_HookReceiver_InvalidPayload(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Send an empty body.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		env.quicbaasURL+"/api/v1/orchestrator/hooks",
		http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	// The tenant operator's bearer takes the request past the gate, so the
	// 400 below is the handler's answer to the payload and not a 401.
	client := helpers.NewTenantOperatorHTTPClient(t, 10*time.Second)
	resp, err := client.Do(req)
	require.NoError(t, err, "POST with empty body should complete")
	defer resp.Body.Close()

	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "an empty body should return 400")
}

// TestE2E_HookReceiver_MissingFields verifies that a hook event without the
// required event_type is refused with 400.
func TestE2E_HookReceiver_MissingFields(t *testing.T) {
	requireQuicBaaS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Send a hook event missing the required event_type field.
	hookPayload := map[string]interface{}{
		"tenant_id": operatorTenantID(t),
		// event_type is intentionally omitted.
	}

	resp, err := postJSON(ctx, env.quicbaasURL+"/api/v1/orchestrator/hooks", hookPayload)
	require.NoError(t, err, "POST hook with missing fields should complete")
	defer resp.Body.Close()

	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "a missing event_type should return 400")
}
