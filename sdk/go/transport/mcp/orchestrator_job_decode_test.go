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
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/orchestrator"
)

// The spawn, start_job, get_job_status and health tool results, in the shape
// the server writes them, reach the SDK types the client asserts
// (go-quicbaas#1644). Before, the raw result came back and the client's type
// assertion failed with "invalid response type".

func TestOrchestratorSpawnSessionDecodes(t *testing.T) {
	out, err := newOrchestratorMCPHandler().transformResponse("SpawnSession",
		`{"session_id":"sess-1","backend":"claude","model":"m","tenant_id":"t1","persistent":true,`+
			`"timestamp":"2026-10-12T08:30:15Z","container_id":"ctr-1","resolved_agent_id":"agent-b",`+
			`"failovers":[{"agent_id":"agent-a","reason":"exhausted"}]}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.SpawnSessionResponse)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.SpawnSessionResponse", out)
	}
	if resp.SessionID != "sess-1" || resp.ContainerID != "ctr-1" || resp.ResolvedAgentID != "agent-b" {
		t.Fatalf("decoded %+v", resp)
	}
	if len(resp.Failovers) != 1 || resp.Failovers[0].AgentID != "agent-a" {
		t.Fatalf("failovers = %+v", resp.Failovers)
	}
}

func TestOrchestratorStartJobDecodesTheInstantInNanoseconds(t *testing.T) {
	started := time.Date(2026, 10, 12, 8, 30, 15, 123456789, time.UTC)
	out, err := newOrchestratorMCPHandler().transformResponse("StartJob",
		`{"job_id":"job-1","timestamp":"`+started.Format(time.RFC3339Nano)+`"}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.StartJobResponse)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.StartJobResponse", out)
	}
	if resp.JobID != "job-1" || resp.Timestamp != started.UnixNano() {
		t.Fatalf("decoded %+v, want job-1 at %d", resp, started.UnixNano())
	}
}

func TestOrchestratorGetJobStatusDecodes(t *testing.T) {
	out, err := newOrchestratorMCPHandler().transformResponse("GetJobStatus",
		`{"job_id":"job-1","state":"running","started_at":1760257815000000000,`+
			`"prompt_append":"job material","timestamp":"2026-10-12T08:30:15Z"}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.JobStatus)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.JobStatus", out)
	}
	if resp.JobID != "job-1" || resp.State != "running" || resp.PromptAppend != "job material" ||
		resp.StartedAt != 1760257815000000000 {
		t.Fatalf("decoded %+v", resp)
	}
}

// TestOrchestratorGetJobStatusDecodesEvents pins the audit trail on the
// GetJobStatus decode: the CLI's `job events` reads it from JobStatus.Events.
func TestOrchestratorGetJobStatusDecodesEvents(t *testing.T) {
	out, err := newOrchestratorMCPHandler().transformResponse("GetJobStatus",
		`{"job_id":"job-1","state":"completed",`+
			`"events":[{"timestamp":1700000000,"type":"job_started","details":"started"}],`+
			`"timestamp":"2026-10-12T08:30:15Z"}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.JobStatus)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.JobStatus", out)
	}
	if len(resp.Events) != 1 {
		t.Fatalf("decoded %d events, want 1: %+v", len(resp.Events), resp.Events)
	}
	ev := resp.Events[0]
	if ev.Timestamp != 1700000000 || ev.Type != "job_started" || ev.Details != "started" {
		t.Fatalf("decoded event %+v", ev)
	}
}

func TestOrchestratorHealthDecodesTheReport(t *testing.T) {
	at := time.Date(2026, 10, 12, 8, 30, 15, 5, time.UTC)
	out, err := newOrchestratorMCPHandler().transformResponse("Health",
		`{"total_sessions":2,"healthy":1,"unhealthy":1,"closed":0,`+
			`"results":[{"session_id":"s1","healthy":true},{"session_id":"s2","healthy":false}],`+
			`"timestamp":"`+at.Format(time.RFC3339Nano)+`"}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.HealthCheckReport)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.HealthCheckReport", out)
	}
	if resp.Healthy || resp.Status != "degraded" || resp.Timestamp != at.UnixNano() {
		t.Fatalf("decoded %+v", resp)
	}
	if resp.Components["s1"] != "healthy" || resp.Components["s2"] != "unhealthy" {
		t.Fatalf("components = %v", resp.Components)
	}
}

// A failed session lookup on the server sends no results list (null or
// absent); only an empty list is a healthy, empty inventory.
func TestOrchestratorHealthRefusesAReportWithoutResults(t *testing.T) {
	ts := time.Date(2026, 10, 12, 8, 30, 15, 5, time.UTC).Format(time.RFC3339Nano)
	for name, body := range map[string]string{
		"null":   `{"unhealthy":0,"results":null,"timestamp":"` + ts + `"}`,
		"absent": `{"unhealthy":0,"timestamp":"` + ts + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			out, err := newOrchestratorMCPHandler().transformResponse("Health", body)
			if err == nil {
				t.Fatalf("a report without results was accepted: %+v", out)
			}
		})
	}
	t.Run("empty list is healthy", func(t *testing.T) {
		out, err := newOrchestratorMCPHandler().transformResponse("Health",
			`{"unhealthy":0,"results":[],"timestamp":"`+ts+`"}`)
		if err != nil {
			t.Fatalf("transformResponse: %v", err)
		}
		resp, ok := out.(*orchestrator.HealthCheckReport)
		if !ok || !resp.Healthy || resp.Status != "healthy" {
			t.Fatalf("decoded %+v", out)
		}
	})
}

// Nanosecond instants above 2^53 must survive the transport exactly: the
// result may not pass through float64 on its way to JobStatus.
func TestMCPGetJobStatus_DecodesNanosecondsExactly(t *testing.T) {
	const started, event int64 = 1764790000000000001, 1764790000000000002
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_orchestrator_get_job_status",
		result: map[string]interface{}{
			"job_id":     "job-1",
			"state":      "running",
			"started_at": started,
			"updated_at": started,
			"events": []interface{}{
				map[string]interface{}{"timestamp": event, "type": "started", "details": "x"},
			},
		},
	})
	defer cleanup()

	out, err := tr.Request(context.Background(), "quicbaas.Orchestrator", "GetJobStatus",
		&orchestrator.GetJobStatusRequest{JobID: "job-1"})
	if err != nil {
		t.Fatalf("GetJobStatus: %v", err)
	}
	status, ok := out.(*orchestrator.JobStatus)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.JobStatus", out)
	}
	if status.StartedAt != started {
		t.Errorf("started_at = %d, want %d", status.StartedAt, started)
	}
	if len(status.Events) != 1 || status.Events[0].Timestamp != event {
		t.Fatalf("events = %+v, want one at %d", status.Events, event)
	}
	if status.StartedAt == status.Events[0].Timestamp {
		t.Errorf("adjacent instants collapsed to %d", status.StartedAt)
	}
}

func TestOrchestratorHealthRefusesAnIncompleteReport(t *testing.T) {
	stamp := `"timestamp":"` + time.Date(2026, 10, 12, 8, 30, 15, 5, time.UTC).Format(time.RFC3339Nano) + `"`
	cases := map[string]string{
		"empty object":      `{}`,
		"missing unhealthy": `{"results":[],` + stamp + `}`,
		"null unhealthy":    `{"unhealthy":null,"results":[],` + stamp + `}`,
		"negative count":    `{"unhealthy":-1,"results":[],` + stamp + `}`,
		"missing timestamp": `{"unhealthy":0,"results":[]}`,
		"null timestamp":    `{"unhealthy":0,"results":[],"timestamp":null}`,
		"empty timestamp":   `{"unhealthy":0,"results":[],"timestamp":""}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := newOrchestratorMCPHandler().transformResponse("Health", body)
			if err == nil {
				t.Fatalf("transformResponse(%s) = %+v, want an error", body, out)
			}
		})
	}
}

func TestOrchestratorHealthAcceptsAZeroSessionReport(t *testing.T) {
	at := time.Date(2026, 10, 12, 8, 30, 15, 5, time.UTC)
	out, err := newOrchestratorMCPHandler().transformResponse("Health",
		`{"total_sessions":0,"healthy":0,"unhealthy":0,"closed":0,"results":[],`+
			`"timestamp":"`+at.Format(time.RFC3339Nano)+`"}`)
	if err != nil {
		t.Fatalf("transformResponse: %v", err)
	}
	resp, ok := out.(*orchestrator.HealthCheckReport)
	if !ok {
		t.Fatalf("result is %T, want *orchestrator.HealthCheckReport", out)
	}
	if !resp.Healthy || resp.Status != "healthy" || resp.Timestamp != at.UnixNano() || len(resp.Components) != 0 {
		t.Fatalf("decoded %+v", resp)
	}
}
