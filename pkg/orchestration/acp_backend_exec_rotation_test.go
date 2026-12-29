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
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	sandboxpolicy "github.com/jeremyhahn/go-quicbaas/pkg/policy/sandbox"
)

// =============================================================================
// A sandboxed exec session moves to another account through a new container.
//
// Its container IS the session and the account's credential directory is
// mounted into it, so the account can only change with the container. The
// conversation lived in the outgoing directory and is replayed into the new
// one.
// =============================================================================

const (
	execRotationCodexHome = "/home/agent/.codex"
	execRotationThreadID  = "01a09c13-a057-7ad3-b4c7-274cbc93c4d0"
	execRotationQuestion  = "what did we decide?"
)

// errNotAnExecPath is what an interactive launch answers: an exec session that
// takes that path fails with an error rather than on a nil process.
var errNotAnExecPath = errors.New("an exec session must not start an interactive container")

// execRotationRuntime is mockContainerRuntime plus a record of the containers
// that were removed.
type execRotationRuntime struct {
	*mockContainerRuntime

	removedMu sync.Mutex
	removed   []string
}

func (r *execRotationRuntime) Remove(ctx context.Context, containerID string) error {
	r.removedMu.Lock()
	r.removed = append(r.removed, containerID)
	r.removedMu.Unlock()
	return r.mockContainerRuntime.Remove(ctx, containerID)
}

func (r *execRotationRuntime) removedIDs() []string {
	r.removedMu.Lock()
	defer r.removedMu.Unlock()
	return slices.Clone(r.removed)
}

func (r *execRotationRuntime) runs() []mockContainerCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.runCalls)
}

func (r *execRotationRuntime) interactiveRuns() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.runInteractiveCalls)
}

func (r *execRotationRuntime) execs() []mockExecCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.execCalls)
}

// script sets the id the next container gets and what its commands answer.
func (r *execRotationRuntime) script(runID string, result *container.ExecResult, execErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runID, r.execResult, r.execErr = runID, result, execErr
}

// newSandboxedExecAccountBackend wires a codex-style exec backend with a
// two-account pool of file credentials.
func newSandboxedExecAccountBackend(t *testing.T, cfg ACPBackendConfig) (*ACPBackend, *execRotationRuntime) {
	t.Helper()
	runtime := &execRotationRuntime{mockContainerRuntime: &mockContainerRuntime{
		available:         true,
		runID:             "ctr-1",
		runInteractiveErr: errNotAnExecPath,
		execResult:        &container.ExecResult{Stdout: codexRealStream},
	}}
	cfg.CredentialDir = CredentialDirSpec{Rel: ".codex", Target: execRotationCodexHome, HomeEnv: "CODEX_HOME"}
	backend := NewACPBackend(cfg)
	backend.SetContainerRuntime(runtime)

	store := NewInMemoryAccountStore()
	secrets := newTestAccountSecretStore(t)
	ctx := ContextWithTenant(context.Background(), "system")
	for _, id := range []string{"acct-a", "acct-b"} {
		if err := store.Create(ctx, &Account{ID: id, TenantID: "system", Provider: AccountProviderCodex}); err != nil {
			t.Fatalf("Create(%s): %v", id, err)
		}
		if err := secrets.Put(ctx, "system", id, &AccountCredential{
			Files: map[string][]byte{".codex/auth.json": []byte(`{"key":"` + id + `-key"}`)},
		}); err != nil {
			t.Fatalf("Put(%s): %v", id, err)
		}
	}
	backend.SetAccountResolver(NewAccountResolver(store,
		NewAccountTokenManager(secrets, store, 60*time.Second), NewAccountStrategyRegistry(nil)))
	return backend, runtime
}

// execRotationContext is a tenant context bounded well below the test timeout.
func execRotationContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(ContextWithTenant(context.Background(), "system"), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// spawnExecSessionOnA starts a sandboxed exec session on acct-a and returns its
// id with the credential directory mounted into its container.
func spawnExecSessionOnA(
	ctx context.Context, t *testing.T, backend *ACPBackend, runtime *execRotationRuntime, persistent bool,
) (sessionID, credentialDir string) {
	t.Helper()
	sess, err := backend.Spawn(ctx, &SpawnRequest{
		WorkDir:        "/tmp",
		Persistent:     persistent,
		SandboxMode:    sandboxpolicy.SandboxModeRequired,
		ContainerImage: "codex:test",
		AccountID:      "acct-a",
	})
	if err != nil {
		t.Fatalf("Spawn(): %v", err)
	}
	if sess.AccountID != "acct-a" {
		t.Fatalf("Spawn().AccountID = %q, want acct-a", sess.AccountID)
	}
	credentialDir = execCredentialDir(t, runtime, 0)
	assertOnlyCredential(t, credentialDir, "acct-a")
	return sess.ID, credentialDir
}

// execCredentialDir returns the host directory that container number i has
// mounted as its CODEX_HOME.
func execCredentialDir(t *testing.T, runtime *execRotationRuntime, i int) string {
	t.Helper()
	runs := runtime.runs()
	if len(runs) <= i {
		t.Fatalf("container runs = %d, want at least %d", len(runs), i+1)
	}
	source, ok := mountTarget(runs[i].Spec, execRotationCodexHome)
	if !ok {
		t.Fatalf("container %d has no credential mount: %+v", i, runs[i].Spec.Mounts)
	}
	return source
}

// assertOnlyCredential fails unless dir holds accountID's file and nothing
// else.
func assertOnlyCredential(t *testing.T, dir, accountID string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	if len(entries) != 1 || entries[0].Name() != "auth.json" {
		t.Fatalf("credential directory holds %v, want auth.json alone", entries)
	}
	data, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil {
		t.Fatalf("ReadFile(auth.json): %v", err)
	}
	if want := `{"key":"` + accountID + `-key"}`; string(data) != want {
		t.Fatalf("auth.json = %s, want %s", data, want)
	}
}

// assertDirGone fails while dir is still on disk.
func assertDirGone(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("credential directory %s is still on disk (stat: %v)", dir, err)
	}
}

// execRotationSpawn is the request the orchestrator builds to move the session
// off acct-a.
func execRotationSpawn(sessionID string, persistent bool) *SpawnRequest {
	return rotationSpawnRequestFromRecord(&SessionRecord{
		SessionID: sessionID, WorkDir: "/tmp", Persistent: persistent,
		SandboxMode: sandboxpolicy.SandboxModeRequired, ContainerImage: "codex:test",
		AccountID: "acct-a", AccountAuto: true,
	}, "acct-a")
}

// execRotationTranscript is a conversation of one question.
func execRotationTranscript(sessionID string) *ReplayTranscript {
	return &ReplayTranscript{
		SessionID: sessionID,
		Turns:     []ReplayTurn{{Role: ReplayRoleUser, Text: execRotationQuestion}},
	}
}

// closeOnA closes the session and checks that acct-a's directory went with it.
func closeOnA(ctx context.Context, t *testing.T, backend *ACPBackend, sessionID, credentialDir string) {
	t.Helper()
	if err := backend.Close(ctx, sessionID); err != nil {
		t.Fatalf("Close(): %v", err)
	}
	assertDirGone(t, credentialDir)
}

func TestACPBackend_ResumeExecContainer_ReplaysIntoAFreshContainer(t *testing.T) {
	backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
	ctx := execRotationContext(t)
	sessionID, firstDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)
	closeOnA(ctx, t, backend, sessionID, firstDir)

	runtime.script("ctr-2", &container.ExecResult{Stdout: codexRealStream}, nil)
	result, err := backend.Resume(ctx, &ResumeRequest{
		SessionID:  sessionID,
		Spawn:      execRotationSpawn(sessionID, true),
		Transcript: execRotationTranscript(sessionID),
	})
	if err != nil {
		t.Fatalf("Resume(): %v", err)
	}
	if result.Session.ID != sessionID {
		t.Fatalf("resumed session ID = %q, want the original %q", result.Session.ID, sessionID)
	}
	if result.Mode != ResumeModeReplay {
		t.Fatalf("Mode = %q, want replay", result.Mode)
	}
	if result.Session.AccountID != "acct-b" {
		t.Fatalf("resumed AccountID = %q, want acct-b", result.Session.AccountID)
	}
	if got := len(runtime.runs()); got != 2 {
		t.Fatalf("container runs = %d, want 2", got)
	}
	if got := runtime.interactiveRuns(); got != 0 {
		t.Fatalf("interactive container runs = %d, want none", got)
	}

	secondDir := execCredentialDir(t, runtime, 1)
	if secondDir == firstDir {
		t.Fatalf("the new container reuses the outgoing directory %s", secondDir)
	}
	assertOnlyCredential(t, secondDir, "acct-b")

	execs := runtime.execs()
	if len(execs) != 1 {
		t.Fatalf("exec calls = %d, want the one replay turn", len(execs))
	}
	if execs[0].ContainerID != "ctr-2" {
		t.Fatalf("the replay ran in %q, want the new container", execs[0].ContainerID)
	}
	if got := string(execs[0].Spec.Stdin); !strings.Contains(got, execRotationQuestion) {
		t.Fatalf("replay stdin = %q, want the transcript in it", got)
	}

	if _, err := backend.Prompt(ctx, &PromptRequest{SessionID: sessionID, Prompt: "go on"}); err != nil {
		t.Fatalf("Prompt() after the resume: %v", err)
	}
	execs = runtime.execs()
	if len(execs) != 2 {
		t.Fatalf("exec calls = %d, want the replay and the prompt", len(execs))
	}
	if cmd := execs[1].Spec.Cmd; !slices.Contains(cmd, "resume") || !slices.Contains(cmd, execRotationThreadID) {
		t.Fatalf("next turn argv = %v, want it to resume thread %s", cmd, execRotationThreadID)
	}

	if err := backend.Close(ctx, sessionID); err != nil {
		t.Fatalf("Close() after the resume: %v", err)
	}
	assertDirGone(t, secondDir)
}

func TestACPBackend_ResumeExecContainer_EmptyTranscriptRunsNoTurn(t *testing.T) {
	backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
	ctx := execRotationContext(t)
	sessionID, firstDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)
	closeOnA(ctx, t, backend, sessionID, firstDir)

	result, err := backend.Resume(ctx, &ResumeRequest{
		SessionID:  sessionID,
		Spawn:      execRotationSpawn(sessionID, true),
		Transcript: &ReplayTranscript{SessionID: sessionID},
	})
	if err != nil {
		t.Fatalf("Resume(): %v", err)
	}
	if result.Session.AccountID != "acct-b" {
		t.Fatalf("resumed AccountID = %q, want acct-b", result.Session.AccountID)
	}
	if got := len(runtime.execs()); got != 0 {
		t.Fatalf("exec calls = %d, want none: there is no conversation to replay", got)
	}
	if err := backend.Close(ctx, sessionID); err != nil {
		t.Fatalf("Close() after the resume: %v", err)
	}
}

func TestACPBackend_ResumeExecContainer_WithoutResumeArgsRunsNoTurn(t *testing.T) {
	cfg := codexExecConfig()
	cfg.ExecResumeArgs = nil
	backend, runtime := newSandboxedExecAccountBackend(t, cfg)
	ctx := execRotationContext(t)
	sessionID, firstDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)
	closeOnA(ctx, t, backend, sessionID, firstDir)

	result, err := backend.Resume(ctx, &ResumeRequest{
		SessionID:  sessionID,
		Spawn:      execRotationSpawn(sessionID, true),
		Transcript: execRotationTranscript(sessionID),
	})
	if err != nil {
		t.Fatalf("Resume(): %v", err)
	}
	if result.Session.ID != sessionID {
		t.Fatalf("resumed session ID = %q, want the original %q", result.Session.ID, sessionID)
	}
	if got := len(runtime.execs()); got != 0 {
		t.Fatalf("exec calls = %d, want none: the CLI cannot continue a replayed thread", got)
	}
	if err := backend.Close(ctx, sessionID); err != nil {
		t.Fatalf("Close() after the resume: %v", err)
	}
}

func TestACPBackend_ResumeExecContainer_FailedReplayLeavesNothing(t *testing.T) {
	errExec := errors.New("the runtime refused the command")
	const noThreadStream = `{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OK"}}
{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`

	cases := []struct {
		name    string
		result  *container.ExecResult
		execErr error
		cause   func(error) bool
	}{
		{
			name:    "the turn fails",
			execErr: errExec,
			cause:   func(err error) bool { return errors.Is(err, errExec) },
		},
		{
			name:   "the turn names no thread",
			result: &container.ExecResult{Stdout: noThreadStream},
			cause: func(err error) bool {
				var protocol *ProtocolError
				return errors.As(err, &protocol)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
			ctx := execRotationContext(t)
			sessionID, firstDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)
			closeOnA(ctx, t, backend, sessionID, firstDir)

			runtime.script("ctr-2", tc.result, tc.execErr)
			_, err := backend.Resume(ctx, &ResumeRequest{
				SessionID:  sessionID,
				Spawn:      execRotationSpawn(sessionID, true),
				Transcript: execRotationTranscript(sessionID),
			})
			if !errors.Is(err, ErrSpawnFailed) {
				t.Fatalf("Resume() = %v, want ErrSpawnFailed", err)
			}
			if !tc.cause(err) {
				t.Fatalf("Resume() = %v, want it to carry the cause of the failed replay", err)
			}
			if got := runtime.removedIDs(); !slices.Contains(got, "ctr-2") {
				t.Fatalf("removed containers = %v, want ctr-2 among them", got)
			}
			if _, live := backend.sessions.Load(sessionID); live {
				t.Fatal("a session whose replay failed is registered")
			}
			assertDirGone(t, execCredentialDir(t, runtime, 1))
		})
	}
}

// rotateOffA asks the backend to move the session to another account in place.
func rotateOffA(ctx context.Context, backend *ACPBackend, sessionID string, persistent bool) error {
	_, err := backend.RotateAccount(ctx, &RotateAccountRequest{
		SessionID: sessionID,
		Spawn: &SpawnRequest{
			WorkDir:        "/tmp",
			Persistent:     persistent,
			SandboxMode:    sandboxpolicy.SandboxModeRequired,
			ContainerImage: "codex:test",
			AccountAuto:    true,
			AccountExclude: []string{"acct-a"},
		},
	})
	return err
}

// assertStillOnA fails unless the live session is still on acct-a with the
// environment it had, and its mounted credential is still on disk.
func assertStillOnA(t *testing.T, backend *ACPBackend, sessionID, credentialDir string, env map[string]string) {
	t.Helper()
	assertOnlyCredential(t, credentialDir, "acct-a")
	live := liveACPSession(t, backend, sessionID)
	if live.accountID != "acct-a" {
		t.Fatalf("live accountID = %q, want acct-a", live.accountID)
	}
	if !maps.Equal(live.env, env) {
		t.Fatalf("live environment = %v, want it unchanged: %v", live.env, env)
	}
}

func TestACPBackend_RotateAccount_RefusesSandboxedExecSession(t *testing.T) {
	backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
	ctx := execRotationContext(t)
	sessionID, credentialDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)
	env := maps.Clone(liveACPSession(t, backend, sessionID).env)

	err := rotateOffA(ctx, backend, sessionID, true)
	var unsupported *SessionRotateUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("RotateAccount() = %v, want SessionRotateUnsupportedError", err)
	}
	if !strings.Contains(unsupported.Reason, "mounted into the running container") {
		t.Fatalf("Reason = %q, want it to name the mounted credential", unsupported.Reason)
	}
	assertStillOnA(t, backend, sessionID, credentialDir, env)
}

// A session that cannot be resumed must not be closed for a rotation, so the
// answer is not the one that routes the caller to close and resume.
func TestACPBackend_RotateAccount_NonPersistentSandboxedSessionKeepsItsAccount(t *testing.T) {
	backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
	ctx := execRotationContext(t)
	sessionID, credentialDir := spawnExecSessionOnA(ctx, t, backend, runtime, false)
	env := maps.Clone(liveACPSession(t, backend, sessionID).env)

	err := rotateOffA(ctx, backend, sessionID, false)
	var notRotatable *SessionNotRotatableError
	if !errors.As(err, &notRotatable) {
		t.Fatalf("RotateAccount() = %v, want SessionNotRotatableError", err)
	}
	var unsupported *SessionRotateUnsupportedError
	if errors.As(err, &unsupported) {
		t.Fatalf("RotateAccount() = %v, which would close a session that cannot be resumed", err)
	}
	assertStillOnA(t, backend, sessionID, credentialDir, env)
	if got := runtime.removedIDs(); len(got) != 0 {
		t.Fatalf("removed containers = %v, want none", got)
	}
}

func TestACPBackend_RotateAccount_SandboxedExecSessionMovesByResume(t *testing.T) {
	backend, runtime := newSandboxedExecAccountBackend(t, codexExecConfig())
	ctx := execRotationContext(t)
	sessionID, firstDir := spawnExecSessionOnA(ctx, t, backend, runtime, true)

	spawn := execRotationSpawn(sessionID, true)
	_, err := backend.RotateAccount(ctx, &RotateAccountRequest{SessionID: sessionID, Spawn: spawn})
	var unsupported *SessionRotateUnsupportedError
	if !errors.As(err, &unsupported) {
		t.Fatalf("RotateAccount() = %v, want SessionRotateUnsupportedError", err)
	}
	closeOnA(ctx, t, backend, sessionID, firstDir)

	runtime.script("ctr-2", &container.ExecResult{Stdout: codexRealStream}, nil)
	if _, err := backend.Resume(ctx, &ResumeRequest{
		SessionID:  sessionID,
		Spawn:      spawn,
		Transcript: execRotationTranscript(sessionID),
	}); err != nil {
		t.Fatalf("Resume() with the declined request: %v", err)
	}
	assertOnlyCredential(t, execCredentialDir(t, runtime, 1), "acct-b")

	if _, err := backend.Prompt(ctx, &PromptRequest{SessionID: sessionID, Prompt: "go on"}); err != nil {
		t.Fatalf("Prompt() on the new account: %v", err)
	}
	execs := runtime.execs()
	if last := execs[len(execs)-1]; last.ContainerID != "ctr-2" {
		t.Fatalf("the prompt ran in %q, want the new container", last.ContainerID)
	}
	if err := backend.Close(ctx, sessionID); err != nil {
		t.Fatalf("Close() after the resume: %v", err)
	}
}
