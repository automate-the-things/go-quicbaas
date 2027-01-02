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
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// settingsOf is a managed settings document of exactly size bytes.
func settingsOf(size int) json.RawMessage {
	const head, tail = `{"permissions":{"deny":["Bash(`, `)"]}}`
	return json.RawMessage(head + strings.Repeat("x", size-len(head)-len(tail)) + tail)
}

// assertSettingsRefused checks a refusal is typed, names the size and the
// limit, and repeats no rule.
func assertSettingsRefused(t *testing.T, err error, size int) {
	t.Helper()
	var invalid *InputValidationError
	if !errors.As(err, &invalid) || invalid.Field != "managed_settings.deny" || !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a document of %d bytes: %v, want a refusal of managed_settings.deny", size, err)
	}
	for _, want := range []string{strconv.Itoa(size), strconv.Itoa(MaxManagedSettingsBytes)} {
		if !strings.Contains(invalid.Message, want) {
			t.Errorf("the refusal %q does not say %s", invalid.Message, want)
		}
	}
	if strings.Contains(err.Error(), "Bash") {
		t.Error("the refusal repeats a rule")
	}
}

// TestMaxManagedSettingsBytes_StartsAProcess: a process starts with an
// argument of exactly the limit.
func TestMaxManagedSettingsBytes_StartsAProcess(t *testing.T) {
	t.Parallel()
	args := ManagedSettingsArgs("claude", settingsOf(MaxManagedSettingsBytes))
	if err := exec.CommandContext(t.Context(), "true", args...).Run(); err != nil {
		t.Fatalf("a document of %d bytes does not start: %v", MaxManagedSettingsBytes, err)
	}
}

// TestApplyWorkerSpawnEnvironment_RefusesSettingsTooLongToStart: a document
// one byte over the limit is refused for the backends that are handed it, and
// the request is left alone; the limit itself is handed over, and a backend
// that never sees the document is not refused for it.
func TestApplyWorkerSpawnEnvironment_RefusesSettingsTooLongToStart(t *testing.T) {
	t.Parallel()
	const over = MaxManagedSettingsBytes + 1
	for _, backend := range []string{"claude", "claude-code"} {
		req := &SpawnSessionRequest{Backend: backend, ManagedSettings: settingsOf(over)}
		assertSettingsRefused(t, ApplyWorkerSpawnEnvironment(req, "/cfg"), over)
		if len(req.ExtraArgs) != 0 || len(req.Env) != 0 {
			t.Errorf("%s: a refused request was changed: %d args, %d variables", backend, len(req.ExtraArgs), len(req.Env))
		}
		fits := &SpawnSessionRequest{Backend: backend, ManagedSettings: settingsOf(MaxManagedSettingsBytes)}
		if err := ApplyWorkerSpawnEnvironment(fits, "/cfg"); err != nil {
			t.Fatalf("%s: a document of exactly the limit: %v", backend, err)
		}
		if !slices.Contains(fits.ExtraArgs, "--settings") {
			t.Errorf("%s: a document of exactly the limit was not handed over", backend)
		}
	}
	other := &SpawnSessionRequest{Backend: "codex", ManagedSettings: settingsOf(over)}
	if err := ApplyWorkerSpawnEnvironment(other, "/cfg"); err != nil {
		t.Errorf("codex is never handed the document and was refused for it: %v", err)
	}
}

// spawnCountingAgents records the spawns that reach the agent service.
type spawnCountingAgents struct {
	AgentService

	spawns []*SpawnSessionRequest
}

func (a *spawnCountingAgents) SpawnSession(_ context.Context, req *SpawnSessionRequest) (*SpawnSessionResponse, error) {
	a.spawns = append(a.spawns, req)
	return &SpawnSessionResponse{}, nil
}

// secretWorkspace is a workspace whose spec carries a credential.
func secretWorkspace() *SessionWorkspace {
	return &SessionWorkspace{Key: "k", Spec: &WorkspaceSpecFiles{Files: map[string][]byte{"token": []byte("secret")}}}
}

// TestJobRun_SpawnRefusesSettingsTooLongToStart: a job whose policy cannot be
// started is refused before the agent service is asked, and the credentials
// its workspace carried are wiped as they are after any other spawn.
func TestJobRun_SpawnRefusesSettingsTooLongToStart(t *testing.T) {
	t.Parallel()
	const over = MaxManagedSettingsBytes + 1
	agents := &spawnCountingAgents{}
	run := &JobRun{JobID: "job-long", Agents: agents}
	req := &SpawnSessionRequest{Backend: "claude", ManagedSettings: settingsOf(over), Workspace: secretWorkspace()}
	_, err := run.Spawn(t.Context(), req)
	assertSettingsRefused(t, err, over)
	if len(agents.spawns) != 0 {
		t.Error("a refused spawn reached the agent service")
	}
	if len(req.Workspace.Spec.Files) != 0 {
		t.Error("a refused spawn kept the workspace's credentials")
	}
}

// TestJobRun_SpawnByAgentRefusesSettingsTooLongToStart: a spawn naming an
// Agent learns its backend later, and is refused once that backend is one the
// document is handed to. The original spec is kept for the caller to wipe.
func TestJobRun_SpawnByAgentRefusesSettingsTooLongToStart(t *testing.T) {
	t.Parallel()
	const over = MaxManagedSettingsBytes + 1
	agents := &spawnCountingAgents{}
	run := &JobRun{JobID: "job-long", Agents: agents}
	req := &SpawnSessionRequest{AgentID: "a", ManagedSettings: settingsOf(over), Workspace: secretWorkspace()}
	if _, err := run.Spawn(t.Context(), req); err != nil || len(agents.spawns) != 1 {
		t.Fatalf("Spawn = %v with %d spawns, want the reference passed on", err, len(agents.spawns))
	}
	candidate, err := agents.spawns[0].forAgent(testAgent("a", "claude", "model-a", AgentRoleGeneral))
	assertSettingsRefused(t, err, over)
	if candidate != nil {
		t.Error("a refused candidate was returned")
	}
	if string(req.Workspace.Spec.Files["token"]) != "secret" {
		t.Error("refusing a candidate wiped the original spec")
	}
	if _, failover := AgentFailoverReason(err); failover {
		t.Error("a pool must not pass over a policy that cannot be started")
	}
	if _, err := agents.spawns[0].forAgent(testAgent("b", "codex", "gpt-5.5", AgentRoleGeneral)); err != nil {
		t.Errorf("an agent never handed the document was refused for it: %v", err)
	}
}
