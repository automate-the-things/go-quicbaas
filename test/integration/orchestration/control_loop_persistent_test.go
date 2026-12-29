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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleetregistry"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// These tests drive a scripted agent process that speaks the stream-json
// protocol. They do not start the real Claude or Codex program, which needs
// credentials. What they cover is the service and the persistent command-line
// backend: starting one process, prompting it, and closing it.

// persistentAgentReply is the text the scripted agent answers every message with.
const persistentAgentReply = "hello"

// persistentAgentScript is the scripted agent. It ignores its arguments, sends
// its init record after the first message, as the real program does, answers
// every message with one assistant and one result record, and exits when its
// input ends. It is plain sh because the test image has no bash.
const persistentAgentScript = `#!/bin/sh
started=0
while IFS= read -r line; do
	if [ "$started" -eq 0 ]; then
		started=1
		printf '%s\n' '{"type":"system","subtype":"init","model":"scripted"}'
	fi
	printf '%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + persistentAgentReply + `"}],"stop_reason":"end_turn","model":"scripted"}}'
	printf '%s\n' '{"type":"result","subtype":"success","result":"` + persistentAgentReply + `"}'
done
`

// newPersistentAgentScript writes the scripted agent to an executable file and
// returns its path.
func newPersistentAgentScript(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "scripted-agent")
	require.NoError(t, os.WriteFile(path, []byte(persistentAgentScript), 0o700),
		"failed to write the scripted agent")
	return path
}

// newPersistentAgentService creates a fully wired AgentService whose claude and
// codex backends both run the scripted agent.
func newPersistentAgentService(t *testing.T) orchestration.AgentService {
	t.Helper()

	script := newPersistentAgentScript(t)
	backends := make(map[string]orchestration.AgentBackend)
	for _, name := range []string{"claude", "codex"} {
		backends[name] = orchestration.NewACPBackend(orchestration.ACPBackendConfig{
			Command:      script,
			DefaultModel: "scripted",
			CLIMode:      true,
		})
	}

	logger := &testLogger{t: t}
	svc, err := orchestration.NewAgentService(orchestration.NewInMemoryAgentStore(), backends, logger)
	require.NoError(t, err, "failed to create agent service")

	wirer, ok := svc.(agentServiceWirer)
	require.True(t, ok, "AgentService must implement agentServiceWirer for test setup")
	wirer.SetTaskStore(orchestration.NewInMemoryTaskStore())
	wirer.SetTenantGuard(orchestration.NewTenantGuard(logger))
	wirer.SetFleetRegistry(fleetregistry.NewInMemoryFleetRegistry())

	directory, err := orchestration.NewAgentDirectory(orchestration.AgentDirectoryConfig{
		Store:  orchestration.NewInMemoryAgentCatalogStore(),
		Models: anyModel{},
	})
	require.NoError(t, err, "failed to create the agent catalog")
	wirer.SetAgentDirectory(directory)

	return svc
}

// persistentCloseOnCleanup closes the session when the test ends, so that a
// failed check leaves no agent process. The error is ignored: the test normally
// closed the session itself.
func persistentCloseOnCleanup(ctx context.Context, t *testing.T, svc orchestration.AgentService, sessionID string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = svc.CloseSession(ctx, &orchestration.CloseSessionRequest{SessionID: sessionID})
	})
}

// persistentRequireClosed requires that the session is reported as closed.
func persistentRequireClosed(ctx context.Context, t *testing.T, svc orchestration.AgentService, sessionID string) {
	t.Helper()

	statusResp, err := svc.SessionStatus(ctx, &orchestration.SessionStatusRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "SessionStatus of a closed session should succeed")
	require.NotNil(t, statusResp)
	require.Equal(t, orchestration.SessionStateClosed, statusResp.State,
		"session should be closed")
}

// persistentRequireReply sends one prompt to the claude session and requires
// the scripted agent's answer.
func persistentRequireReply(ctx context.Context, t *testing.T, svc orchestration.AgentService, sessionID, prompt string) {
	t.Helper()

	promptCtx, promptCancel := context.WithTimeout(ctx, promptTimeout)
	defer promptCancel()

	promptResp, err := svc.PromptSession(promptCtx, &orchestration.PromptSessionRequest{
		SessionID: sessionID,
		Backend:   "claude",
		Prompt:    prompt,
	})
	require.NoError(t, err, "PromptSession should succeed")
	require.NotNil(t, promptResp)
	require.NotEmpty(t, promptResp.Content, "response content must not be empty")

	var texts []string
	for _, block := range promptResp.Content {
		if block.Type == "text" && block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	require.NotEmpty(t, texts, "response should contain at least one text block")
	require.Contains(t, texts, persistentAgentReply, "a text block should be the agent's answer")
}

// =============================================================================
// Claude Session Lifecycle
// =============================================================================

// TestControlLoop_Persistent_SpawnClaudeSession verifies that a Claude session
// can be spawned, checked for status, and closed.
func TestControlLoop_Persistent_SpawnClaudeSession(t *testing.T) {
	svc := newPersistentAgentService(t)
	tenantID := "persistent-claude-session"
	ctx := orchestration.ContextWithTenant(context.Background(), tenantID)

	// Spawn a claude session.
	spawnCtx, spawnCancel := context.WithTimeout(ctx, 60*time.Second)
	defer spawnCancel()

	resp, err := svc.SpawnSession(spawnCtx, &orchestration.SpawnSessionRequest{
		Backend:    "claude",
		Persistent: true,
	})
	require.NoError(t, err, "SpawnSession for claude should succeed")
	require.NotNil(t, resp)
	assert.NotEmpty(t, resp.SessionID, "session ID must not be empty")

	sessionID := resp.SessionID
	persistentCloseOnCleanup(ctx, t, svc, sessionID)

	// Verify the session is active.
	statusResp, err := svc.SessionStatus(ctx, &orchestration.SessionStatusRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "SessionStatus should succeed")
	require.NotNil(t, statusResp)
	assert.Equal(t, orchestration.SessionStateActive, statusResp.State,
		"session should be active")

	// Close the session.
	_, err = svc.CloseSession(ctx, &orchestration.CloseSessionRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "CloseSession should succeed")

	persistentRequireClosed(ctx, t, svc, sessionID)
}

// TestControlLoop_Persistent_SpawnClaudeSession_InvalidBackend verifies that
// spawning a session on an unknown backend is refused with ErrBackendNotFound.
func TestControlLoop_Persistent_SpawnClaudeSession_InvalidBackend(t *testing.T) {
	svc := newPersistentAgentService(t)
	tenantID := "persistent-invalid-backend"
	ctx := orchestration.ContextWithTenant(context.Background(), tenantID)

	_, err := svc.SpawnSession(ctx, &orchestration.SpawnSessionRequest{
		Backend: "nonexistent-backend",
	})
	require.ErrorIs(t, err, orchestration.ErrBackendNotFound,
		"SpawnSession with an unknown backend should be refused as such")
}

// =============================================================================
// Codex Session Lifecycle
// =============================================================================

// TestControlLoop_Persistent_SpawnCodexSession verifies that a Codex session
// can be spawned, checked for status, and closed.
func TestControlLoop_Persistent_SpawnCodexSession(t *testing.T) {
	svc := newPersistentAgentService(t)
	tenantID := "persistent-codex-session"
	ctx := orchestration.ContextWithTenant(context.Background(), tenantID)

	spawnCtx, spawnCancel := context.WithTimeout(ctx, 60*time.Second)
	defer spawnCancel()

	resp, err := svc.SpawnSession(spawnCtx, &orchestration.SpawnSessionRequest{
		Backend:    "codex",
		Persistent: true,
	})
	require.NoError(t, err, "SpawnSession for codex should succeed")
	require.NotNil(t, resp)
	assert.NotEmpty(t, resp.SessionID, "session ID must not be empty")

	sessionID := resp.SessionID
	persistentCloseOnCleanup(ctx, t, svc, sessionID)

	// Verify the session is active.
	statusResp, err := svc.SessionStatus(ctx, &orchestration.SessionStatusRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "SessionStatus should succeed")
	require.NotNil(t, statusResp)
	assert.Equal(t, orchestration.SessionStateActive, statusResp.State,
		"session should be active")

	// Close the session.
	_, err = svc.CloseSession(ctx, &orchestration.CloseSessionRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "CloseSession should succeed")

	persistentRequireClosed(ctx, t, svc, sessionID)
}

// =============================================================================
// Simple Prompt
// =============================================================================

// TestControlLoop_Persistent_SimplePrompt verifies that a spawned Claude session
// answers a prompt, and then answers a second one on the same process.
func TestControlLoop_Persistent_SimplePrompt(t *testing.T) {
	svc := newPersistentAgentService(t)
	tenantID := "persistent-simple-prompt"
	ctx := orchestration.ContextWithTenant(context.Background(), tenantID)

	// Spawn a claude session.
	spawnCtx, spawnCancel := context.WithTimeout(ctx, 60*time.Second)
	defer spawnCancel()

	spawnResp, err := svc.SpawnSession(spawnCtx, &orchestration.SpawnSessionRequest{
		Backend:    "claude",
		Persistent: true,
	})
	require.NoError(t, err, "SpawnSession should succeed")
	require.NotNil(t, spawnResp)

	sessionID := spawnResp.SessionID
	persistentCloseOnCleanup(ctx, t, svc, sessionID)

	persistentRequireReply(ctx, t, svc, sessionID, "respond with hello")

	// The same process answers again: that is what persistent means.
	persistentRequireReply(ctx, t, svc, sessionID, "respond with hello again")

	// Clean up - close the session.
	_, err = svc.CloseSession(ctx, &orchestration.CloseSessionRequest{
		SessionID: sessionID,
	})
	require.NoError(t, err, "CloseSession should succeed")
}

// TestControlLoop_Persistent_SimplePrompt_NoSession verifies that prompting
// a non-existent session is refused with ErrSessionNotFound.
func TestControlLoop_Persistent_SimplePrompt_NoSession(t *testing.T) {
	svc := newPersistentAgentService(t)
	tenantID := "persistent-prompt-no-session"
	ctx := orchestration.ContextWithTenant(context.Background(), tenantID)

	_, err := svc.PromptSession(ctx, &orchestration.PromptSessionRequest{
		SessionID: "nonexistent-session-id",
		Backend:   "claude",
		Prompt:    "this should fail",
	})
	require.ErrorIs(t, err, orchestration.ErrSessionNotFound,
		"PromptSession on an unknown session should be refused as such")
}
