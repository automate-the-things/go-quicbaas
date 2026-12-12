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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// codex finds auth.json through CODEX_HOME, else $HOME/.codex (the same rule
// codexConfiguredModel follows). A pooled account's file credential is
// materialized at <per-session home>/.codex and named through CODEX_HOME;
// HOME itself is left alone.
const (
	codexAccountHomeRel = ".codex"
	codexAccountHomeEnv = "CODEX_HOME"
)

// SetAccountResolver wires the pooled provider account resolver consulted at
// Spawn when a SpawnRequest sets AccountID or AccountAuto. Leaving it unset
// preserves the pre-account-pool behavior: a spawn that names no account
// never consults it, and one that does fails closed with
// AccountResolverNotConfiguredError rather than falling back to the host's
// shared identity.
func (b *CodexExecBackend) SetAccountResolver(r AccountResolver) {
	b.accountResolver = r
}

// SetAccountCredentialLeaser wires the authority that withdraws a credential
// delivery grant. The backend needs it only for a spawn whose account
// resolution succeeded and which then failed: no Session is returned, so
// nothing downstream learns the lease ID (see ACPBackend's leaser).
func (b *CodexExecBackend) SetAccountCredentialLeaser(l AccountCredentialLeaser) {
	b.accountLeases = l
}

// resolveAccount resolves req's pooled codex account and folds it into req:
// its environment credential into req.Env and, for a file credential, the
// materialized .codex directory into CODEX_HOME. It returns nil, nil when req
// names no account.
func (b *CodexExecBackend) resolveAccount(ctx context.Context, req *SpawnRequest) (*resolvedSpawnAccount, error) {
	statedHome, homeStated := req.Env[codexAccountHomeEnv]

	// The provider is fixed: the command is often a path, never a basename
	// that names the provider.
	account, err := resolveSpawnAccount(ctx, b.accountResolver, b.Type(), AccountProviderCodex, req,
		func(a *resolvedSpawnAccount) { b.releaseAccountReservation(ctx, a) })
	if err != nil || account == nil {
		return account, err
	}
	if req.AccountHomeDir == "" {
		return account, nil
	}

	codexHome := filepath.Join(req.AccountHomeDir, codexAccountHomeRel)
	if homeStated && statedHome != codexHome {
		b.releaseResolvedAccount(ctx, account)
		return nil, &AccountEnvConflictError{AccountID: account.AccountID, Key: codexAccountHomeEnv}
	}
	if info, statErr := os.Stat(codexHome); statErr != nil || !info.IsDir() {
		b.releaseResolvedAccount(ctx, account)
		return nil, &CredentialDirMissingError{
			Backend: b.command,
			Source:  codexHome,
			Target:  codexHome,
			Rel:     codexAccountHomeRel,
		}
	}
	req.Env[codexAccountHomeEnv] = codexHome
	account.EnvKeys = append(account.EnvKeys, codexAccountHomeEnv)
	sort.Strings(account.EnvKeys)
	return account, nil
}

var _ SessionAccountRotator = (*CodexExecBackend)(nil)

// RotateAccount moves a session onto a replacement account in place. Every
// codex exec turn is a fresh process, so the next turn simply runs with the
// replacement account's environment; no resume is needed.
//
// The session value is never mutated: a new value is stored with
// CompareAndSwap, so a prompt that already loaded the old value keeps a
// consistent environment for its turn, and a session closed or rotated
// concurrently is reported as not found rather than overwritten.
func (b *CodexExecBackend) RotateAccount(ctx context.Context, req *RotateAccountRequest) (*RotateAccountResult, error) {
	if req == nil {
		return nil, &InputValidationError{Field: "request", Message: "cannot be nil"}
	}
	if req.SessionID == "" {
		return nil, &InputValidationError{Field: "session_id", Message: "cannot be empty"}
	}
	if req.Spawn == nil {
		return nil, &InputValidationError{Field: "spawn", Message: "cannot be nil"}
	}

	old, ok := b.loadSession(req.SessionID)
	if !ok {
		return nil, &SessionNotFoundError{SessionID: req.SessionID}
	}

	// Seed the resolve with the session's current environment minus the
	// outgoing account's contribution, so a credential the replacement does
	// not overwrite cannot survive the rotation.
	seed := make(map[string]string, len(old.env))
	for _, entry := range old.env {
		k, v, _ := strings.Cut(entry, "=")
		seed[k] = v
	}
	for _, key := range old.accountEnvKeys {
		delete(seed, key)
	}

	spawn := *req.Spawn
	spawn.Env = seed

	account, err := b.resolveAccount(ctx, &spawn)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, &SessionNotRotatableError{
			SessionID: req.SessionID,
			Reason:    "the rotation request asked for no account selection",
		}
	}

	next := *old
	next.env = make([]string, 0, len(spawn.Env))
	for k, v := range spawn.Env {
		next.env = append(next.env, k+"="+v)
	}
	next.accountEnvKeys = append([]string{}, account.EnvKeys...)
	next.credential = newCodexCredentialRef(account.cleanup)

	if !b.sessions.CompareAndSwap(req.SessionID, old, &next) {
		b.releaseResolvedAccount(ctx, account)
		return nil, &SessionNotFoundError{SessionID: req.SessionID}
	}
	// Retire, not remove: a Prompt that loaded the old session before the
	// swap is still running codex on its CODEX_HOME, which is removed when
	// the last such prompt returns.
	old.credential.retire()

	return &RotateAccountResult{
		AccountID:         account.AccountID,
		Strategy:          account.Strategy,
		AccountGeneration: account.Generation,
		CredentialLeaseID: account.LeaseID,
		ReservationID:     account.ReservationID,
	}, nil
}

// releaseResolvedAccount gives back everything a resolution took for a spawn
// that did not happen: the materialized directory, the delivery grant and the
// session reservation.
func (b *CodexExecBackend) releaseResolvedAccount(ctx context.Context, account *resolvedSpawnAccount) {
	if account == nil {
		return
	}
	if account.cleanup != nil {
		account.cleanup()
	}
	b.releaseAccountLease(ctx, account.LeaseID)
	b.releaseAccountReservation(ctx, account)
}

// releaseAccountLease withdraws a delivery grant this backend took out and
// could not hand on. Best effort: the spawn has already failed.
func (b *CodexExecBackend) releaseAccountLease(ctx context.Context, leaseID string) {
	if b.accountLeases == nil || leaseID == "" {
		return
	}
	// Nothing to report to; the grant's TTL and the reaper bound a missed revoke.
	_ = b.accountLeases.Revoke(ctx, leaseID)
}

// releaseAccountReservation gives back the session slot a resolution reserved
// for a spawn that did not happen. Best effort, as releaseAccountLease.
func (b *CodexExecBackend) releaseAccountReservation(ctx context.Context, account *resolvedSpawnAccount) {
	if account == nil || account.ReservationID == "" {
		return
	}
	releaser, ok := b.accountResolver.(AccountReservationReleaser)
	if !ok {
		return
	}
	// Nothing to report to; an unreleased reservation expires on its TTL.
	_ = releaser.ReleaseReservation(ctx, account.TenantID, account.AccountID, account.ReservationID)
}

// codexCredentialRef owns a session's materialized account credential
// directory. A Prompt that loaded the session holds a use of it for as long as
// its codex process runs, so a RotateAccount or Close that retires the session
// cannot remove the CODEX_HOME a running turn still reads: the directory is
// removed exactly once, when the ref is retired and its last use is released.
type codexCredentialRef struct {
	mu      sync.Mutex
	users   int
	retired bool
	cleanup func()
}

// newCodexCredentialRef returns the owner of cleanup, or nil when there is
// nothing to clean up. Every method is safe on a nil ref.
func newCodexCredentialRef(cleanup func()) *codexCredentialRef {
	if cleanup == nil {
		return nil
	}
	return &codexCredentialRef{cleanup: cleanup}
}

// acquire records a use of the credential. It returns false when the ref is
// already retired: the session it belongs to was rotated or closed, and the
// caller must reload the session instead of running on this credential.
func (r *codexCredentialRef) acquire() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired {
		return false
	}
	r.users++
	return true
}

// release ends a use taken by acquire, and runs the cleanup when it was the
// last use of a retired ref.
func (r *codexCredentialRef) release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.users--
	run := r.takeCleanupLocked()
	r.mu.Unlock()
	if run != nil {
		run()
	}
}

// retire marks the credential as no longer the session's. The cleanup runs
// now when no prompt uses it, otherwise when the last one releases it.
func (r *codexCredentialRef) retire() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.retired = true
	run := r.takeCleanupLocked()
	r.mu.Unlock()
	if run != nil {
		run()
	}
}

func (r *codexCredentialRef) takeCleanupLocked() func() {
	if !r.retired || r.users > 0 || r.cleanup == nil {
		return nil
	}
	run := r.cleanup
	r.cleanup = nil
	return run
}
