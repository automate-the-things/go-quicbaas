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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newTestCodexExecBackendWithAccountPool builds a CodexExecBackend over a real
// resolver, store and secret store, the way newTestACPBackendForProvider does.
// The command is a path, as it often is in a deployment.
func newTestCodexExecBackendWithAccountPool(t *testing.T) (*CodexExecBackend, AccountStore, *AccountSecretStore) {
	t.Helper()
	backend := NewCodexExecBackend(CodexExecBackendConfig{Command: filepath.Join(t.TempDir(), "codex")})
	store := NewInMemoryAccountStore()
	secretStore := newTestAccountSecretStore(t)
	tokens := NewAccountTokenManager(secretStore, store, 60*time.Second)
	strategies := NewAccountStrategyRegistry(NewCostTracker(nil, nil))
	backend.SetAccountResolver(NewAccountResolver(store, tokens, strategies))
	return backend, store, secretStore
}

func codexTestSpawnContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(ContextWithTenant(context.Background(), "system"), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func codexSessionEnv(t *testing.T, b *CodexExecBackend, id string) []string {
	t.Helper()
	sess, ok := b.loadSession(id)
	if !ok {
		t.Fatalf("session %s not registered", id)
	}
	return sess.env
}

func TestCodexExecBackend_Spawn_WithoutAccountFields_IsUnaffected(t *testing.T) {
	// No resolver at all: a spawn naming no account never consults one.
	backend := NewCodexExecBackend(CodexExecBackendConfig{Command: "codex"})
	sess, err := backend.Spawn(context.Background(), &SpawnRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	defer backend.Close(context.Background(), sess.ID)
	if sess.AccountID != "" || sess.AccountStrategy != "" || sess.CredentialLeaseID != "" {
		t.Fatalf("Session account fields = %+v, want empty", sess)
	}
	if envValue(codexSessionEnv(t, backend, sess.ID), accountEnvID) != "" {
		t.Fatalf("session env carries an account id without an account request")
	}
}

func TestCodexExecBackend_Spawn_AccountRequestedButNoResolver_FailsClosed(t *testing.T) {
	backend := NewCodexExecBackend(CodexExecBackendConfig{Command: "codex"})
	_, err := backend.Spawn(context.Background(), &SpawnRequest{WorkDir: t.TempDir(), AccountAuto: true})
	var notConfigured *AccountResolverNotConfiguredError
	if !errors.As(err, &notConfigured) || notConfigured.Backend != "codex" {
		t.Fatalf("Spawn() error = %v (%T), want *AccountResolverNotConfiguredError for codex", err, err)
	}
}

func TestCodexExecBackend_Spawn_PinnedEnvAccount_InjectsEnv(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-cx", TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := secretStore.Put(ctx, "system", "acct-cx", &AccountCredential{
		AccessTokenEnvKey: "OPENAI_API_KEY", AccessToken: "sk-test",
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	sess, err := backend.Spawn(codexTestSpawnContext(t), &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-cx"})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	defer backend.Close(context.Background(), sess.ID)

	if sess.AccountID != "acct-cx" || sess.AccountStrategy != "pinned" {
		t.Fatalf("Session = {AccountID:%s Strategy:%s}, want acct-cx/pinned", sess.AccountID, sess.AccountStrategy)
	}
	env := codexSessionEnv(t, backend, sess.ID)
	if !envContains(env, "OPENAI_API_KEY=sk-test") {
		t.Fatalf("session env = %v, want OPENAI_API_KEY=sk-test", env)
	}
	if !envContains(env, accountEnvID+"=acct-cx") {
		t.Fatalf("session env = %v, want %s=acct-cx", env, accountEnvID)
	}
}

func TestCodexExecBackend_Spawn_FileAccount_SetsCodexHome(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-file", TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := secretStore.Put(ctx, "system", "acct-file", &AccountCredential{
		Files: map[string][]byte{".codex/auth.json": []byte(`{"tokens":"test"}`)},
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	sess, err := backend.Spawn(codexTestSpawnContext(t), &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-file"})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	codexHome := envValue(codexSessionEnv(t, backend, sess.ID), codexAccountHomeEnv)
	if codexHome == "" {
		t.Fatalf("session env has no %s", codexAccountHomeEnv)
	}
	if _, statErr := os.Stat(filepath.Join(codexHome, "auth.json")); statErr != nil {
		t.Fatalf("%s=%s holds no auth.json: %v", codexAccountHomeEnv, codexHome, statErr)
	}

	if err := backend.Close(context.Background(), sess.ID); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, statErr := os.Stat(codexHome); !os.IsNotExist(statErr) {
		t.Fatalf("credential directory %s survives Close (stat err = %v)", codexHome, statErr)
	}
}

func TestCodexExecBackend_Spawn_FileAccountOutsideCodexDir_IsCredentialDirMissing(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-root", TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	// Keyed at the ROOT rather than under ".codex/": codex would never find it.
	if err := secretStore.Put(ctx, "system", "acct-root", &AccountCredential{
		Files: map[string][]byte{"auth.json": []byte(`{"tokens":"test"}`)},
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	req := &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-root"}
	_, err := backend.Spawn(codexTestSpawnContext(t), req)
	var missing *CredentialDirMissingError
	if !errors.As(err, &missing) || missing.Rel != codexAccountHomeRel {
		t.Fatalf("Spawn() error = %v (%T), want *CredentialDirMissingError for %s", err, err, codexAccountHomeRel)
	}
	if req.AccountHomeDir != "" {
		if _, statErr := os.Stat(req.AccountHomeDir); !os.IsNotExist(statErr) {
			t.Fatalf("refused spawn left its credential directory %s behind", req.AccountHomeDir)
		}
	}
}

func TestCodexExecBackend_Spawn_AutoWithNoCodexAccount_IsNoAccountAvailable(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-claude", TenantID: "system", Provider: AccountProviderClaude}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := secretStore.Put(ctx, "system", "acct-claude", &AccountCredential{
		AccessTokenEnvKey: "CLAUDE_CODE_OAUTH_TOKEN", AccessToken: "sk-test",
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	_, err := backend.Spawn(codexTestSpawnContext(t), &SpawnRequest{WorkDir: t.TempDir(), AccountAuto: true})
	if !errors.Is(err, ErrNoAccountAvailable) {
		t.Fatalf("Spawn() error = %v (%T), want ErrNoAccountAvailable", err, err)
	}
}

func TestCodexExecBackend_Spawn_AccountCannotOverrideTheSpawnsEnvironment(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-cx", TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := secretStore.Put(ctx, "system", "acct-cx", &AccountCredential{
		AccessTokenEnvKey: "OPENAI_API_KEY", AccessToken: "sk-test",
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	req := &SpawnRequest{WorkDir: t.TempDir(), AccountAuto: true, Env: map[string]string{"OPENAI_API_KEY": "sk-other"}}
	_, err := backend.Spawn(codexTestSpawnContext(t), req)
	var conflict *AccountEnvConflictError
	if !errors.As(err, &conflict) || conflict.Key != "OPENAI_API_KEY" {
		t.Fatalf("Spawn() error = %v (%T), want *AccountEnvConflictError naming OPENAI_API_KEY", err, err)
	}
	if req.Env["OPENAI_API_KEY"] != "sk-other" {
		t.Fatalf("the refused spawn's environment was rewritten to %q", req.Env["OPENAI_API_KEY"])
	}
}

func TestCodexExecBackend_Spawn_StatedCodexHomeConflictsWithFileAccount(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: "acct-file", TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := secretStore.Put(ctx, "system", "acct-file", &AccountCredential{
		Files: map[string][]byte{".codex/auth.json": []byte(`{"tokens":"test"}`)},
	}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	stated := t.TempDir()
	req := &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-file", Env: map[string]string{codexAccountHomeEnv: stated}}
	_, err := backend.Spawn(codexTestSpawnContext(t), req)
	var conflict *AccountEnvConflictError
	if !errors.As(err, &conflict) || conflict.Key != codexAccountHomeEnv {
		t.Fatalf("Spawn() error = %v (%T), want *AccountEnvConflictError naming %s", err, err, codexAccountHomeEnv)
	}
	if req.Env[codexAccountHomeEnv] != stated {
		t.Fatalf("the refused spawn's %s was rewritten to %q", codexAccountHomeEnv, req.Env[codexAccountHomeEnv])
	}
}

// seedCodexEnvAccount registers a codex account under the system tenant whose
// credential is the access token token under the env key envKey.
func seedCodexEnvAccount(t *testing.T, store AccountStore, secretStore *AccountSecretStore, id, envKey, token string) {
	t.Helper()
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: id, TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create(%s) error = %v", id, err)
	}
	if err := secretStore.Put(ctx, "system", id, &AccountCredential{
		AccessTokenEnvKey: envKey, AccessToken: token,
	}); err != nil {
		t.Fatalf("Put(%s) error = %v", id, err)
	}
}

func codexEnvHas(env []string, entry string) bool {
	for _, e := range env {
		if e == entry {
			return true
		}
	}
	return false
}

func TestCodexExecBackend_RotateAccount_SwapsTheStoredEnvironment(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	seedCodexEnvAccount(t, store, secretStore, "acct-a", "OPENAI_API_KEY", "sk-a")
	seedCodexEnvAccount(t, store, secretStore, "acct-b", "OPENAI_API_KEY", "sk-b")

	ctx := codexTestSpawnContext(t)
	dir := t.TempDir()
	sess, err := backend.Spawn(ctx, &SpawnRequest{WorkDir: dir, AccountID: "acct-a", Env: map[string]string{"KEEP": "1"}})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	defer backend.Close(context.Background(), sess.ID)

	res, err := backend.RotateAccount(ctx, &RotateAccountRequest{
		SessionID: sess.ID,
		Spawn:     &SpawnRequest{WorkDir: dir, AccountAuto: true, AccountExclude: []string{"acct-a"}},
	})
	if err != nil {
		t.Fatalf("RotateAccount() error = %v", err)
	}
	if res.AccountID != "acct-b" {
		t.Fatalf("RotateAccount() AccountID = %q, want acct-b", res.AccountID)
	}
	env := codexSessionEnv(t, backend, sess.ID)
	for _, want := range []string{"OPENAI_API_KEY=sk-b", accountEnvID + "=acct-b", "KEEP=1"} {
		if !codexEnvHas(env, want) {
			t.Fatalf("session env after rotation lacks %q", want)
		}
	}
	if codexEnvHas(env, "OPENAI_API_KEY=sk-a") {
		t.Fatalf("session env after rotation still carries the outgoing account's credential")
	}
}

func TestCodexExecBackend_RotateAccount_RetractsTheOutgoingCredential(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	seedCodexEnvAccount(t, store, secretStore, "acct-a", "CODEX_API_KEY_A", "sk-a")
	seedCodexEnvAccount(t, store, secretStore, "acct-b", "OPENAI_API_KEY", "sk-b")

	ctx := codexTestSpawnContext(t)
	dir := t.TempDir()
	sess, err := backend.Spawn(ctx, &SpawnRequest{WorkDir: dir, AccountID: "acct-a"})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	defer backend.Close(context.Background(), sess.ID)

	if _, err := backend.RotateAccount(ctx, &RotateAccountRequest{
		SessionID: sess.ID,
		Spawn:     &SpawnRequest{WorkDir: dir, AccountAuto: true, AccountExclude: []string{"acct-a"}},
	}); err != nil {
		t.Fatalf("RotateAccount() error = %v", err)
	}
	for _, e := range codexSessionEnv(t, backend, sess.ID) {
		if strings.HasPrefix(e, "CODEX_API_KEY_A=") {
			t.Fatalf("session env after rotation still carries %q", e)
		}
	}
}

func TestCodexExecBackend_RotateAccount_RefusesBadInput(t *testing.T) {
	backend, _, _ := newTestCodexExecBackendWithAccountPool(t)
	ctx := codexTestSpawnContext(t)
	spawn := &SpawnRequest{WorkDir: t.TempDir(), AccountAuto: true}

	for name, req := range map[string]*RotateAccountRequest{
		"nil request":      nil,
		"empty session id": {Spawn: spawn},
		"nil spawn":        {SessionID: "codex-x"},
	} {
		_, err := backend.RotateAccount(ctx, req)
		var invalid *InputValidationError
		if !errors.As(err, &invalid) {
			t.Fatalf("%s: RotateAccount() error = %v (%T), want *InputValidationError", name, err, err)
		}
	}

	_, err := backend.RotateAccount(ctx, &RotateAccountRequest{SessionID: "codex-unknown", Spawn: spawn})
	var notFound *SessionNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("RotateAccount(unknown) error = %v (%T), want *SessionNotFoundError", err, err)
	}
}

// seedCodexFileAccount stores a codex account whose credential is a file.
func seedCodexFileAccount(t *testing.T, store AccountStore, secretStore *AccountSecretStore, id string) {
	t.Helper()
	ctx := context.Background()
	if err := store.Create(ctx, &Account{ID: id, TenantID: "system", Provider: AccountProviderCodex}); err != nil {
		t.Fatalf("Create(%s) error = %v", id, err)
	}
	if err := secretStore.Put(ctx, "system", id, &AccountCredential{
		Files: map[string][]byte{".codex/auth.json": []byte(`{"tokens":"test"}`)},
	}); err != nil {
		t.Fatalf("Put(%s) error = %v", id, err)
	}
}

// blockingCodexPrompt installs a codex stub that signals it started and then
// blocks until released, runs one Prompt on sessionID in the background, and
// returns a func that releases the stub and waits for the Prompt to return.
func blockingCodexPrompt(t *testing.T, backend *CodexExecBackend, sessionID string) func() {
	t.Helper()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	script := "#!/bin/sh\n: > '" + started + "'\nwhile [ ! -f '" + release + "' ]; do sleep 0.01; done\n"
	if err := os.WriteFile(backend.command, []byte(script), 0o755); err != nil {
		t.Fatalf("write codex stub: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = backend.Prompt(context.Background(), &PromptRequest{SessionID: sessionID, Prompt: "hi"})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("codex stub never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() {
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatalf("release codex stub: %v", err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Prompt did not return after the stub was released")
		}
	}
}

func TestCodexExecBackend_RotateAccount_KeepsTheOutgoingHomeUntilRunningPromptsReturn(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	seedCodexFileAccount(t, store, secretStore, "acct-old")
	seedCodexFileAccount(t, store, secretStore, "acct-new")

	sess, err := backend.Spawn(codexTestSpawnContext(t), &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-old"})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	oldHome := envValue(codexSessionEnv(t, backend, sess.ID), codexAccountHomeEnv)
	if oldHome == "" {
		t.Fatalf("session env has no %s", codexAccountHomeEnv)
	}

	finish := blockingCodexPrompt(t, backend, sess.ID)
	if _, err := backend.RotateAccount(codexTestSpawnContext(t), &RotateAccountRequest{
		SessionID: sess.ID,
		Spawn:     &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-new"},
	}); err != nil {
		t.Fatalf("RotateAccount() error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(oldHome, "auth.json")); statErr != nil {
		t.Fatalf("outgoing credential removed while a prompt still runs on it: %v", statErr)
	}

	finish()
	if _, statErr := os.Stat(oldHome); !os.IsNotExist(statErr) {
		t.Fatalf("outgoing credential %s survives the last prompt (stat err = %v)", oldHome, statErr)
	}
	newHome := envValue(codexSessionEnv(t, backend, sess.ID), codexAccountHomeEnv)
	if _, statErr := os.Stat(filepath.Join(newHome, "auth.json")); statErr != nil {
		t.Fatalf("incoming credential missing after rotation: %v", statErr)
	}
	if err := backend.Close(context.Background(), sess.ID); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestCodexExecBackend_Close_KeepsTheHomeUntilRunningPromptsReturn(t *testing.T) {
	backend, store, secretStore := newTestCodexExecBackendWithAccountPool(t)
	seedCodexFileAccount(t, store, secretStore, "acct-file")

	sess, err := backend.Spawn(codexTestSpawnContext(t), &SpawnRequest{WorkDir: t.TempDir(), AccountID: "acct-file"})
	if err != nil {
		t.Fatalf("Spawn() error = %v", err)
	}
	home := envValue(codexSessionEnv(t, backend, sess.ID), codexAccountHomeEnv)
	if home == "" {
		t.Fatalf("session env has no %s", codexAccountHomeEnv)
	}

	finish := blockingCodexPrompt(t, backend, sess.ID)
	if err := backend.Close(context.Background(), sess.ID); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "auth.json")); statErr != nil {
		t.Fatalf("credential removed by Close while a prompt still runs on it: %v", statErr)
	}

	finish()
	if _, statErr := os.Stat(home); !os.IsNotExist(statErr) {
		t.Fatalf("credential %s survives Close and the last prompt (stat err = %v)", home, statErr)
	}
}
