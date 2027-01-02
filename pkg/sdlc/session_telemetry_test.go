//go:build codec_json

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

package sdlc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

const testCollector = "https://otel.example.test:4318"

// telemetryEnvNames are every variable session telemetry sets.
var telemetryEnvNames = []string{
	"CLAUDE_CODE_ENABLE_TELEMETRY", "OTEL_METRICS_EXPORTER", "OTEL_LOGS_EXPORTER",
	"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_RESOURCE_ATTRIBUTES",
	"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_TOOL_DETAILS", "OTEL_LOG_TOOL_CONTENT", "OTEL_LOG_RAW_API_BODIES",
}

// contentSwitchNames are the switches that put prompt text, tool input, tool
// output and whole API bodies in the exported events.
var contentSwitchNames = []string{
	"OTEL_LOG_USER_PROMPTS", "OTEL_LOG_TOOL_DETAILS", "OTEL_LOG_TOOL_CONTENT", "OTEL_LOG_RAW_API_BODIES",
}

// TestSessionTelemetryPolicy_Validate: off needs nothing; on needs a bare
// https collector and an OTLP protocol, because the spawn environment is
// recorded with the session and a token in the URL would be recorded with it.
func TestSessionTelemetryPolicy_Validate(t *testing.T) {
	cases := map[string]struct {
		policy SessionTelemetryPolicy
		field  string
	}{
		"off":                {SessionTelemetryPolicy{}, ""},
		"https default":      {SessionTelemetryPolicy{Endpoint: testCollector}, ""},
		"grpc":               {SessionTelemetryPolicy{Endpoint: testCollector, Protocol: "grpc"}, ""},
		"http/json":          {SessionTelemetryPolicy{Endpoint: testCollector + "/", Protocol: "http/json"}, ""},
		"protocol, no sink":  {SessionTelemetryPolicy{Protocol: "grpc"}, "telemetry.protocol"},
		"plain http":         {SessionTelemetryPolicy{Endpoint: "http://otel.example.test:4318"}, "telemetry.endpoint"},
		"no scheme":          {SessionTelemetryPolicy{Endpoint: "otel.example.test:4318"}, "telemetry.endpoint"},
		"no host":            {SessionTelemetryPolicy{Endpoint: "https:///v1"}, "telemetry.endpoint"},
		"credentials in url": {SessionTelemetryPolicy{Endpoint: "https://user:pw@otel.example.test"}, "telemetry.endpoint"},
		"token in query":     {SessionTelemetryPolicy{Endpoint: testCollector + "?token=x"}, "telemetry.endpoint"},
		"fragment":           {SessionTelemetryPolicy{Endpoint: testCollector + "#x"}, "telemetry.endpoint"},
		"unknown protocol":   {SessionTelemetryPolicy{Endpoint: testCollector, Protocol: "zipkin"}, "telemetry.protocol"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := tc.policy.Validate()
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var invalid *InvalidInputError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("Validate = %v, want a refusal of %s", err, tc.field)
			}
		})
	}
}

// TestProjectBinding_ValidateRefusesABadTelemetryPolicy: the binding carries
// the policy's refusal, so a project cannot be bound with one.
func TestProjectBinding_ValidateRefusesABadTelemetryPolicy(t *testing.T) {
	b := testBinding()
	b.Telemetry = SessionTelemetryPolicy{Endpoint: "http://otel.example.test"}
	var invalid *InvalidInputError
	if err := b.Validate(); !errors.As(err, &invalid) || invalid.Field != "telemetry.endpoint" {
		t.Fatalf("Validate = %v, want a refusal of telemetry.endpoint", err)
	}
	b.Telemetry = SessionTelemetryPolicy{Endpoint: testCollector}
	if err := b.Validate(); err != nil {
		t.Fatalf("Validate with a collector: %v", err)
	}
}

// TestSessionTelemetryEnv: no collector sets nothing; a collector switches
// the export on, names the transport, and labels the session with its
// tenant, project and seat, each value escaped so it cannot add a pair. The
// switches that would export content are stated off, because a session that
// is told nothing about them keeps the value it inherits.
func TestSessionTelemetryEnv(t *testing.T) {
	if env := SessionTelemetryEnv(SessionTelemetryPolicy{}, SessionTelemetryAttributes{TenantID: "t"}); env != nil {
		t.Fatalf("no collector set %v", env)
	}
	env := SessionTelemetryEnv(SessionTelemetryPolicy{Endpoint: " " + testCollector + " "}, SessionTelemetryAttributes{
		TenantID: "acme", ProjectID: "api,x=1%", Role: orchestration.AgentRoleCoding,
	})
	want := map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1",
		"OTEL_METRICS_EXPORTER":        "otlp",
		"OTEL_LOGS_EXPORTER":           "otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL":  "http/protobuf",
		"OTEL_EXPORTER_OTLP_ENDPOINT":  testCollector,
		"OTEL_RESOURCE_ATTRIBUTES":     "quicbaas.project_id=api%2Cx%3D1%25,quicbaas.session_role=coding,quicbaas.tenant_id=acme",
		"OTEL_LOG_USER_PROMPTS":        "0",
		"OTEL_LOG_TOOL_DETAILS":        "0",
		"OTEL_LOG_TOOL_CONTENT":        "0",
		"OTEL_LOG_RAW_API_BODIES":      "0",
	}
	if len(env) != len(want) {
		t.Errorf("env = %v, want %v", env, want)
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	for _, k := range contentSwitchNames {
		if v, ok := env[k]; !ok || v != "0" {
			t.Errorf("%s = %q (stated %t), want it stated as 0; content must stay out of the export", k, v, ok)
		}
	}
	grpc := SessionTelemetryEnv(SessionTelemetryPolicy{Endpoint: testCollector, Protocol: "grpc"}, SessionTelemetryAttributes{})
	if grpc["OTEL_EXPORTER_OTLP_PROTOCOL"] != "grpc" || grpc["OTEL_RESOURCE_ATTRIBUTES"] != "" {
		t.Fatalf("grpc env = %v", grpc)
	}
}

// assertSessionExports checks a spawn exports to testCollector as the given
// seat of the test tenant's project.
func assertSessionExports(t *testing.T, spawn *orchestration.SpawnSessionRequest, role orchestration.AgentRole) {
	t.Helper()
	if spawn.Env["CLAUDE_CODE_ENABLE_TELEMETRY"] != "1" || spawn.Env["OTEL_EXPORTER_OTLP_ENDPOINT"] != testCollector {
		t.Fatalf("the %s session does not export: %v", role, spawn.Env)
	}
	for _, k := range contentSwitchNames {
		if spawn.Env[k] != "0" {
			t.Errorf("the %s session runs with %s=%q, want 0", role, k, spawn.Env[k])
		}
	}
	attrs := spawn.Env["OTEL_RESOURCE_ATTRIBUTES"]
	for _, want := range []string{
		"quicbaas.tenant_id=" + percentEncode(testTenant),
		"quicbaas.project_id=" + percentEncode(spawn.ProjectID),
		"quicbaas.session_role=" + string(role),
	} {
		if !strings.Contains(attrs, want) {
			t.Errorf("resource attributes %q lack %q", attrs, want)
		}
	}
}

// assertSessionSilent checks a spawn sets none of the telemetry variables.
func assertSessionSilent(t *testing.T, spawn *orchestration.SpawnSessionRequest) {
	t.Helper()
	for _, k := range telemetryEnvNames {
		if v, ok := spawn.Env[k]; ok {
			t.Errorf("a binding naming no collector set %s=%q", k, v)
		}
	}
}

// TestSessionTelemetry_TheLaunchEnvironmentSwitchesContentOff: a request that
// arrives with every content switch on is launched with every one of them off,
// and what else it carried is kept.
func TestSessionTelemetry_TheLaunchEnvironmentSwitchesContentOff(t *testing.T) {
	req := &orchestration.SpawnSessionRequest{
		Backend:   "claude",
		ProjectID: "api",
		Role:      orchestration.AgentRoleCoding,
		Env:       map[string]string{"KEEP": "me"},
	}
	for _, k := range contentSwitchNames {
		req.Env[k] = "1"
	}
	applySessionTelemetry(req, SessionTelemetryPolicy{Endpoint: testCollector}, testTenant)
	orchestration.ApplyWorkerSpawnEnvironment(req, "/cfg")
	assertSessionExports(t, req, orchestration.AgentRoleCoding)
	if req.Env["KEEP"] != "me" {
		t.Errorf("the request's own environment was lost: %v", req.Env)
	}
}

// rebindTelemetry stores the test tenant's binding again with a collector.
func rebindTelemetry(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	b, err := store.GetBinding(ctx, testTenant, testBinding().ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	b.Telemetry = SessionTelemetryPolicy{Endpoint: testCollector}
	if _, err := store.PutBinding(ctx, testTenant, b); err != nil {
		t.Fatal(err)
	}
}

// TestRunner_TheWorkerSessionExportsToTheBindingsCollector: a binding naming
// a collector makes the worker's session export to it; one naming none
// leaves the environment as it was.
func TestRunner_TheWorkerSessionExportsToTheBindingsCollector(t *testing.T) {
	rig := newRunnerRig(t)
	if err := rig.rebind(context.Background(), func(b *ProjectBinding) {
		b.Verification = []string{"true"}
		b.Telemetry = SessionTelemetryPolicy{Endpoint: testCollector}
	}); err != nil {
		t.Fatal(err)
	}
	rig.workerWrote()
	rig.verdictOnPublish("APPROVED", "lgtm")
	if err := rig.runner.Run(context.Background(), rig.job(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertSessionExports(t, rig.agents.spawns[0], orchestration.AgentRoleCoding)

	plain := newRunnerRig(t)
	plain.rebindVerification(t, "true")
	plain.workerWrote()
	plain.verdictOnPublish("APPROVED", "lgtm")
	if err := plain.runner.Run(context.Background(), plain.job(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertSessionSilent(t, plain.agents.spawns[0])
}

// TestReviewRunner_TheReviewerSessionExportsToTheBindingsCollector: the
// reviewer's session exports as the review seat.
func TestReviewRunner_TheReviewerSessionExportsToTheBindingsCollector(t *testing.T) {
	rig := newReviewRunnerRig(t)
	rebindTelemetry(t, rig.store)
	rig.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	rig.mustRun(41)
	assertSessionExports(t, rig.agents.spawns[0], orchestration.AgentRoleReview)

	plain := newReviewRunnerRig(t)
	plain.reviewerSays(reviewSaying("fine", ReviewCodeApprove))
	plain.mustRun(41)
	assertSessionSilent(t, plain.agents.spawns[0])
}

// TestTriageRunner_TheTriageSessionExportsToTheBindingsCollector: triage's
// session exports as the triage seat.
func TestTriageRunner_TheTriageSessionExportsToTheBindingsCollector(t *testing.T) {
	rig := newTriageRig(t)
	rebindTelemetry(t, rig.store)
	rig.forge.putIssue(801, "an issue to triage")
	rig.answers("read it\n\nSDLC-TRIAGE: needs-info")
	if err := rig.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	rig.agents.mu.Lock()
	spawns := append([]*orchestration.SpawnSessionRequest(nil), rig.agents.spawns...)
	rig.agents.mu.Unlock()
	if len(spawns) != 1 {
		t.Fatalf("triage spawned %d sessions, want 1", len(spawns))
	}
	assertSessionExports(t, spawns[0], orchestration.AgentRoleTriage)
}
