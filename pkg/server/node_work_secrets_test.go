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

//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// renewedTokenRefresher answers every refresh grant with one token.
type renewedTokenRefresher struct{}

// Refresh implements orchestration.TokenRefresher.
func (renewedTokenRefresher) Refresh(_ context.Context, cred *orchestration.AccountCredential) (*orchestration.AccountCredential, error) {
	renewed := *cred
	renewed.AccessToken = "renewed"
	renewed.ExpiresAt = time.Now().Add(time.Hour)
	return &renewed, nil
}

// contextRecorder records the context of the last secret read.
type contextRecorder struct {
	interfaces.SecretsManager
	last context.Context
}

// Get implements interfaces.SecretsManager.
func (r *contextRecorder) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	r.last = ctx
	return r.SecretsManager.Get(ctx, path)
}

// pooledAccounts is the node's pooled account wiring over its real secrets
// store, with one static account and one whose token has run out.
type pooledAccounts struct {
	tokens   *orchestration.AccountTokenManager
	store    *orchestration.AccountSecretStore
	recorder *contextRecorder
	static   *orchestration.Account
	expired  *orchestration.Account
}

func newPooledAccounts(t *testing.T) *pooledAccounts {
	t.Helper()
	srv := newEnforcingNode(t)
	manager, err := secrets.NewManager(&secrets.ManagerOptions{
		Backend: secrets.NewKVBackend(srv.newTenantSecretsKVStore()), Logger: logger.NewAdapter(srv.logger),
		AtRestEncrypted: true,
	})
	require.NoError(t, err)
	recorder := &contextRecorder{SecretsManager: manager}
	secretStore := newPooledAccountSecrets(recorder)
	accounts := orchestration.NewInMemoryAccountStore()
	p := &pooledAccounts{
		store: secretStore, recorder: recorder,
		tokens: orchestration.NewAccountTokenManager(secretStore, accounts, time.Minute),
		static: &orchestration.Account{
			ID: "static", TenantID: aliceTenant, DisplayName: "static", Provider: orchestration.AccountProviderClaude,
			Status:        orchestration.AccountStatusActive,
			RefreshPolicy: orchestration.AccountCredentialModeStaticToken,
		},
		expired: &orchestration.Account{
			ID: "expired", TenantID: aliceTenant, DisplayName: "expired", Provider: orchestration.AccountProviderClaude,
			Status:        orchestration.AccountStatusActive,
			RefreshPolicy: orchestration.AccountCredentialModeOAuthRefresh,
		},
	}
	p.tokens.RegisterRefresher(orchestration.AccountProviderClaude, renewedTokenRefresher{})
	owner := callerIn(aliceTenant)
	require.NoError(t, accounts.Create(owner, p.static))
	require.NoError(t, accounts.Create(owner, p.expired))
	require.NoError(t, secretStore.Put(owner, aliceTenant, p.static.ID, &orchestration.AccountCredential{AccessToken: "kept"}))
	require.NoError(t, secretStore.Put(owner, aliceTenant, p.expired.ID, &orchestration.AccountCredential{
		AccessToken: "old", RefreshToken: "refresh", TokenEndpoint: "https://provider.test/token",
		ExpiresAt: time.Now().Add(-time.Hour),
	}))
	return p
}

// TestNodeWork_ReachesPooledCredentials proves the node's own work reads,
// renews and checks a pooled credential, whether its context names the
// account's tenant or none.
func TestNodeWork_ReachesPooledCredentials(t *testing.T) {
	for name, parent := range map[string]context.Context{
		"no tenant": context.Background(),
		"a tenant":  tenantctx.WithTenant(context.Background(), aliceTenant),
	} {
		t.Run(name, func(t *testing.T) {
			p := newPooledAccounts(t)
			ctx := nodeWorkContext(parent)

			cred, err := p.tokens.Resolve(ctx, p.static)
			require.NoError(t, err)
			assert.Equal(t, "kept", cred.AccessToken)
			generation, err := p.tokens.CredentialGeneration(ctx, p.static)
			require.NoError(t, err)
			assert.Equal(t, cred.Generation, generation)

			// The account's own record is read in its tenant, as a spawn does.
			renewed, err := p.tokens.Resolve(orchestration.ContextWithTenant(ctx, aliceTenant), p.expired)
			require.NoError(t, err)
			assert.Equal(t, "renewed", renewed.AccessToken)
			kept, err := p.store.Get(callerIn(aliceTenant), aliceTenant, p.expired.ID)
			require.NoError(t, err)
			assert.Equal(t, "renewed", kept.AccessToken, "the renewal is stored")

			require.NoError(t, p.store.Delete(ctx, aliceTenant, p.static.ID))
		})
	}
}

// TestNodeWork_UnmarkedCallWithoutCallerIsRefused proves a call that has no
// caller and is not marked reads, renews, checks and removes nothing.
func TestNodeWork_UnmarkedCallWithoutCallerIsRefused(t *testing.T) {
	p := newPooledAccounts(t)
	for name, ctx := range map[string]context.Context{
		"no tenant":         context.Background(),
		"a tenant":          tenantctx.WithTenant(context.Background(), aliceTenant),
		"the system tenant": tenantctx.WithSystem(context.Background()),
	} {
		t.Run(name, func(t *testing.T) {
			_, readErr := p.tokens.Resolve(ctx, p.static)
			_, renewErr := p.tokens.Resolve(ctx, p.expired)
			_, checkErr := p.tokens.CredentialGeneration(ctx, p.static)
			for verb, err := range map[string]error{
				"read": readErr, "renew": renewErr, "check": checkErr,
				"write":  p.store.Put(ctx, aliceTenant, p.static.ID, &orchestration.AccountCredential{AccessToken: "other"}),
				"delete": p.store.Delete(ctx, aliceTenant, p.static.ID),
			} {
				var refused *SecretCallerRequiredError
				assert.ErrorAs(t, err, &refused, verb)
			}
		})
	}
	kept, err := p.store.Get(callerIn(aliceTenant), aliceTenant, p.static.ID)
	require.NoError(t, err)
	assert.Equal(t, "kept", kept.AccessToken)
	expired, err := p.store.Get(callerIn(aliceTenant), aliceTenant, p.expired.ID)
	require.NoError(t, err)
	assert.Equal(t, "old", expired.AccessToken)
}

// TestNodeWork_BoundCallerStaysTheCaller proves the mark never replaces a
// caller: the secret is read as that caller with and without it.
func TestNodeWork_BoundCallerStaysTheCaller(t *testing.T) {
	p := newPooledAccounts(t)
	for name, ctx := range map[string]context.Context{
		"unmarked": callerIn(aliceTenant),
		"marked":   nodeWorkContext(callerIn(aliceTenant)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := p.tokens.Resolve(ctx, p.static)
			require.NoError(t, err)
			seen := p.recorder.last
			identity := qrdbsdk.IdentityFromContext(seen)
			require.NotNil(t, identity)
			assert.Equal(t, "alice", identity.Subject)
			assert.False(t, auth.IsSystemContext(seen), "the call runs as its caller, not as the platform")
		})
	}
}

// contextSweeper hands the context of its first pass to the test.
type contextSweeper struct{ seen chan context.Context }

func newContextSweeper() contextSweeper { return contextSweeper{seen: make(chan context.Context, 1)} }

func (c contextSweeper) record(ctx context.Context) {
	select {
	case c.seen <- ctx:
	default:
	}
}

// requireNodeWork waits for the pass and proves its context is the node's own
// work, with no caller and no platform tenant bound to it.
func (c contextSweeper) requireNodeWork(t *testing.T) {
	t.Helper()
	select {
	case ctx := <-c.seen:
		assert.NotNil(t, ctx.Value(nodeWorkKey{}), "the pass is marked as the node's own work")
		assert.False(t, service.CallerBound(ctx), "the mark binds no caller")
		_, bound := tenantctx.Lookup(ctx)
		assert.False(t, bound, "the mark binds no tenant")
	case <-time.After(10 * time.Second):
		t.Fatal("no pass ran")
	}
}

type nodeWorkJobSweeper struct{ contextSweeper }

// Sweep implements jobSweeper.
func (s nodeWorkJobSweeper) Sweep(ctx context.Context) (orchestration.JobSweepReport, error) {
	s.record(ctx)
	return orchestration.JobSweepReport{}, nil
}

type nodeWorkBackstopSweeper struct{ contextSweeper }

// Sweep implements sdlcBackstopSweeper.
func (s nodeWorkBackstopSweeper) Sweep(ctx context.Context, _ orchestration.TenantLister) (int, error) {
	s.record(ctx)
	return 0, nil
}

// SweepFailures implements sdlcBackstopSweeper.
func (nodeWorkBackstopSweeper) SweepFailures() []error { return nil }

// TestNodeWork_SweepsAreMarked proves the passes the node starts by itself
// carry the mark and leave the tenant to the work they find.
func TestNodeWork_SweepsAreMarked(t *testing.T) {
	t.Run("job sweep", func(t *testing.T) {
		srv := withTempServer(t)
		sweeper := nodeWorkJobSweeper{newContextSweeper()}
		srv.startOrchestrationSweeps(sweeper, time.Millisecond)
		defer srv.stopOrchestrationSweeps()
		sweeper.requireNodeWork(t)
	})
	t.Run("backstop", func(t *testing.T) {
		srv := withTempServer(t)
		sweeper := nodeWorkBackstopSweeper{newContextSweeper()}
		srv.runSDLCBackstops(sdlcBackstop{what: "triage", sweeper: sweeper}, sdlcBackstop{}, sdlcBackstop{}, nil)
		defer srv.stopSDLCBackstops()
		sweeper.requireNodeWork(t)
	})
}
