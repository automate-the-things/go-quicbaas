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

package orchestration

import (
	"context"
	"errors"
	"slices"
	"testing"

	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

const (
	codexEffortArg  = `model_reasoning_effort=`
	codexContextArg = `model_context_window=`
)

// sessionOptionsFixture is an agent service with a codex Agent (effort low,
// a declared 200000-token window) and a claude-like Agent on a backend that
// cannot apply session-only options.
type sessionOptionsFixture struct {
	svc     *agentServiceImpl
	dir     *AgentDirectory
	codex   *scriptedBackend
	primary *scriptedBackend
}

func newSessionOptionsFixture(t *testing.T) *sessionOptionsFixture {
	t.Helper()
	svc, err := NewAgentService(NewInMemoryAgentStore(), nil, &agentTestLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	impl := svc.(*agentServiceImpl)
	codex := &scriptedBackend{name: "codex"}
	primary := &scriptedBackend{name: "primary"}
	impl.backends.Store("codex", codex)
	impl.backends.Store("primary", primary)

	dir, err := NewAgentDirectory(AgentDirectoryConfig{
		Store:   NewInMemoryAgentCatalogStore(),
		Models:  stubModels{"codex": {}, "primary": {}},
		Auditor: &recordingAuditor{},
	})
	if err != nil {
		t.Fatalf("NewAgentDirectory: %v", err)
	}
	coder := testAgent("coder", "codex", "gpt-5.5", AgentRoleGeneral)
	coder.ReasoningEffort = "low"
	coder.ContextTokens = 200000
	other := testAgent("other", "primary", "model-a", AgentRoleGeneral)
	for _, agent := range []*Agent{&coder, &other} {
		if _, err := dir.CreateAgent(context.Background(), SystemTenantID, agent); err != nil {
			t.Fatalf("CreateAgent: %v", err)
		}
	}
	impl.SetAgentDirectory(dir)
	return &sessionOptionsFixture{svc: impl, dir: dir, codex: codex, primary: primary}
}

// argValues returns the values of every `-c key=value` override for key.
func argValues(args []string, key string) []string {
	var values []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c" && len(args[i+1]) > len(key) && args[i+1][:len(key)] == key {
			values = append(values, args[i+1][len(key):])
		}
	}
	return values
}

func TestSpawnSession_SessionOptionsApplyToThatSessionOnly(t *testing.T) {
	f := newSessionOptionsFixture(t)
	ctx := context.Background()
	req := &SpawnSessionRequest{AgentID: "coder", ReasoningEffort: "xhigh", ContextTokens: 100000}
	if _, err := f.svc.SpawnSession(ctx, req); err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	seen := f.codex.requests()
	if len(seen) != 1 {
		t.Fatalf("the backend saw %d spawns, want 1", len(seen))
	}
	if got := argValues(seen[0].ExtraArgs, codexEffortArg); !slices.Equal(got, []string{`"xhigh"`}) {
		t.Fatalf("effort overrides = %v in %v, want the session's alone, not the agent's too", got, seen[0].ExtraArgs)
	}
	if got := argValues(seen[0].ExtraArgs, codexContextArg); !slices.Equal(got, []string{"100000"}) {
		t.Fatalf("context overrides = %v in %v, want the session's", got, seen[0].ExtraArgs)
	}
	if req.ReasoningEffort != "xhigh" || req.ContextTokens != 100000 || len(req.ExtraArgs) != 0 {
		t.Fatalf("the caller's request must be left as it was: %+v", req)
	}

	// The Agent is unchanged, and the next session without options runs at
	// the Agent's own effort with the runtime's own window.
	agent, err := f.dir.GetAgent(ctx, SystemTenantID, "coder")
	if err != nil {
		t.Fatalf("GetAgent: %v", err)
	}
	if agent.ReasoningEffort != "low" || agent.ContextTokens != 200000 {
		t.Fatalf("the agent changed: %+v", agent)
	}
	if _, err := f.svc.SpawnSession(ctx, &SpawnSessionRequest{AgentID: "coder"}); err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	next := f.codex.requests()[1]
	if got := argValues(next.ExtraArgs, codexEffortArg); !slices.Equal(got, []string{`"low"`}) {
		t.Fatalf("effort overrides = %v, want the agent's own", got)
	}
	if got := argValues(next.ExtraArgs, codexContextArg); len(got) != 0 {
		t.Fatalf("context overrides = %v, want none", got)
	}
}

func TestSpawnSession_DirectSpawnAppliesSessionOptions(t *testing.T) {
	f := newSessionOptionsFixture(t)
	req := &SpawnSessionRequest{Backend: "codex", ExtraArgs: []string{"--kept"}, ReasoningEffort: "minimal"}
	if _, err := f.svc.SpawnSession(context.Background(), req); err != nil {
		t.Fatalf("SpawnSession: %v", err)
	}
	seen := f.codex.requests()
	if len(seen) != 1 || seen[0].ExtraArgs[0] != "--kept" ||
		!slices.Equal(argValues(seen[0].ExtraArgs, codexEffortArg), []string{`"minimal"`}) {
		t.Fatalf("the backend saw %+v", seen)
	}
	if !slices.Equal(req.ExtraArgs, []string{"--kept"}) {
		t.Fatalf("the caller's args were mutated: %v", req.ExtraArgs)
	}
}

func TestSpawnSession_RefusesSessionOptionsItCannotApply(t *testing.T) {
	cases := map[string]struct {
		req   SpawnSessionRequest
		field string
	}{
		"an effort on a backend that cannot apply it":   {SpawnSessionRequest{AgentID: "other", ReasoningEffort: "high"}, "reasoning_effort"},
		"a window on a backend that cannot apply it":    {SpawnSessionRequest{AgentID: "other", ContextTokens: 1000}, "context_tokens"},
		"a direct spawn on a backend that cannot apply": {SpawnSessionRequest{Backend: "primary", ContextTokens: 1000}, "context_tokens"},
		"an effort outside the vocabulary":              {SpawnSessionRequest{AgentID: "coder", ReasoningEffort: "extreme"}, "reasoning_effort"},
		"a negative window":                             {SpawnSessionRequest{AgentID: "coder", ContextTokens: -1}, "context_tokens"},
		"a window above the agent's declared one":       {SpawnSessionRequest{AgentID: "coder", ContextTokens: 200001}, "context_tokens"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSessionOptionsFixture(t)
			req := tc.req
			_, err := f.svc.SpawnSession(context.Background(), &req)
			var invalid *InputValidationError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("SpawnSession = %v, want a refusal on %s", err, tc.field)
			}
			if n := len(f.codex.requests()) + len(f.primary.requests()); n != 0 {
				t.Fatalf("a refused option reached a backend %d times", n)
			}
		})
	}
}

func TestSpawnSessionRequest_SessionOptionsSurviveResume(t *testing.T) {
	req := &SpawnSessionRequest{Backend: "codex", ReasoningEffort: "medium", ContextTokens: 64000}
	applied, err := req.withSessionOptions()
	if err != nil {
		t.Fatalf("withSessionOptions: %v", err)
	}
	record := newDurableSessionRecord(applied, SystemTenantID, "/work", "gpt-5.5", sandboxpolicy.SandboxModeNone, container.TrustLevelDefault, "", true)
	resumed := spawnRequestFromRecord(record)
	if !slices.Equal(argValues(resumed.ExtraArgs, codexEffortArg), []string{`"medium"`}) ||
		!slices.Equal(argValues(resumed.ExtraArgs, codexContextArg), []string{"64000"}) {
		t.Fatalf("the resume replays %v, want the session's options", resumed.ExtraArgs)
	}

	// A request with no option is returned as it is.
	plain := &SpawnSessionRequest{Backend: "primary"}
	if got, err := plain.withSessionOptions(); err != nil || got != plain {
		t.Fatalf("withSessionOptions = %p, %v; want the request itself", got, err)
	}
}
