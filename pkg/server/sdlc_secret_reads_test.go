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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	loopTokenRef   = "sdlc/forge/web/token"
	loopWebhookRef = "sdlc/forge/web/webhook"
)

// recordingSecretsStore is the node's secrets store; it keeps the context of
// the last read that reached it.
type recordingSecretsStore struct {
	secrets.KVStoreWriter
	last context.Context
}

// Get implements secrets.KVStoreWriter.
func (r *recordingSecretsStore) Get(ctx context.Context, key string) ([]byte, error) {
	r.last = ctx
	return r.KVStoreWriter.Get(ctx, key)
}

// The delivery loop's secret reads use none of these collaborators.
type (
	unusedProjects      struct{ service.ProjectService }
	unusedProjectWriter struct{ service.ProjectWriter }
	unusedTasks         struct{ orchestration.AgentService }
	unusedAgentCatalog  struct{ sdlc.AgentCatalog }
)

// newLoopSecretReader returns the delivery loop's binding service over the
// node's real secrets store, which holds a forge token and a webhook secret
// that a user of aliceTenant stored.
func newLoopSecretReader(t *testing.T) (*service.SDLCService, service.SecretsService, *recordingSecretsStore) {
	t.Helper()
	srv := newEnforcingNode(t)
	store := &recordingSecretsStore{KVStoreWriter: srv.newTenantSecretsKVStore()}
	stored := secretsServiceOver(t, srv, store).Secrets()
	require.NoError(t, storeSecret(callerIn(aliceTenant), stored, loopTokenRef, "forge-token"))
	require.NoError(t, storeSecret(callerIn(aliceTenant), stored, loopWebhookRef, "webhook-secret"))
	loop, err := service.NewSDLCService(service.SDLCServiceConfig{
		Store: &sdlc.Store{}, Routes: &sdlc.WebhookRouteIndex{}, Secrets: stored,
		Projects: unusedProjects{}, ProjectWriter: unusedProjectWriter{}, Tasks: unusedTasks{}, Agents: unusedAgentCatalog{},
	})
	require.NoError(t, err)
	return loop, stored, store
}

// loopSecretReads are the reads the delivery loop makes: the forge token of
// the runner and its sweeps, and the secret a webhook delivery is checked with.
func loopSecretReads(loop *service.SDLCService) map[string]func(ctx context.Context, tenantID string) (string, error) {
	return map[string]func(ctx context.Context, tenantID string) (string, error){
		"forge-token": func(ctx context.Context, tenantID string) (string, error) {
			token, err := loop.ForgeToken(ctx, tenantID, sdlc.ForgeConfig{Type: sdlc.ForgeGitea, TokenSecretRef: loopTokenRef})
			return string(token), err
		},
		"webhook-secret": func(ctx context.Context, tenantID string) (string, error) {
			secret, err := loop.WebhookSecret(ctx, tenantID, loopWebhookRef)
			return string(secret), err
		},
	}
}

// TestSDLCSecretReads_RunAsTheNodesWork proves the delivery loop reads its
// secrets with no request behind it: each read runs as the node's own work in
// the project's tenant.
func TestSDLCSecretReads_RunAsTheNodesWork(t *testing.T) {
	loop, _, store := newLoopSecretReader(t)
	for name, ctx := range map[string]context.Context{
		"a delivery":         context.Background(),
		"a sweep":            nodeWorkContext(context.Background()),
		"a job of a project": orchestration.ContextWithTenant(nodeWorkContext(context.Background()), aliceTenant),
	} {
		for want, read := range loopSecretReads(loop) {
			t.Run(name+"/"+want, func(t *testing.T) {
				got, err := read(ctx, aliceTenant)
				require.NoError(t, err)
				assert.Equal(t, want, got)
				assert.True(t, auth.IsSystemContext(store.last), "the read runs as the node's own work")
				tenantID, bound := tenantctx.Lookup(store.last)
				assert.True(t, bound)
				assert.Equal(t, aliceTenant, tenantID, "the read runs in the project's tenant")

				_, err = read(ctx, "acme")
				assert.Error(t, err, "the read finds no secret in another tenant")
			})
		}
	}
}

// TestSDLCSecretReads_RefusedWithoutTheBinding proves the same secrets are
// refused to a read that binds nothing, and to one that binds only the tenant.
func TestSDLCSecretReads_RefusedWithoutTheBinding(t *testing.T) {
	_, stored, _ := newLoopSecretReader(t)
	for _, ref := range []string{loopTokenRef, loopWebhookRef} {
		t.Run("bare/"+ref, func(t *testing.T) {
			got, err := secretValue(context.Background(), stored, ref)
			var noTenant *tenantctx.MissingTenantError
			require.ErrorAs(t, err, &noTenant)
			assert.Empty(t, got)
		})
	}
	for name, ctx := range map[string]context.Context{
		"the tenant only":   tenantctx.WithTenant(context.Background(), aliceTenant),
		"marked, no caller": nodeWorkContext(tenantctx.WithTenant(context.Background(), aliceTenant)),
	} {
		for _, ref := range []string{loopTokenRef, loopWebhookRef} {
			t.Run(name+"/"+ref, func(t *testing.T) {
				got, err := secretValue(ctx, stored, ref)
				var refused *SecretCallerRequiredError
				require.ErrorAs(t, err, &refused)
				assert.Empty(t, got)
			})
		}
	}
}

// TestSDLCSecretReads_StayTheCallers proves a read made for a user's call runs
// as that user.
func TestSDLCSecretReads_StayTheCallers(t *testing.T) {
	loop, _, store := newLoopSecretReader(t)
	for want, read := range loopSecretReads(loop) {
		t.Run(want, func(t *testing.T) {
			got, err := read(callerIn(aliceTenant), aliceTenant)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			identity := qrdbsdk.IdentityFromContext(store.last)
			require.NotNil(t, identity)
			assert.Equal(t, "alice", identity.Subject)
			assert.False(t, auth.IsSystemContext(store.last), "the read runs as its caller, not as the node")
		})
	}
}
