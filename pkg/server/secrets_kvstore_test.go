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

//go:build !integration && raft && local && timeseries

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbtenant "github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	schedulerhandlers "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/handlers"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// secretsServiceOver builds the service as the daemon does, with its secrets
// kept in store.
func secretsServiceOver(t *testing.T, srv *Server, store secrets.KVStoreWriter) service.QuicBaaS {
	t.Helper()
	manager, err := secrets.NewManager(&secrets.ManagerOptions{
		Backend: secrets.NewKVBackend(store), Logger: logger.NewAdapter(srv.logger),
		AtRestEncrypted: true,
	})
	require.NoError(t, err)
	svc, err := service.NewServiceBuilder().
		WithLogger(logger.NewAdapter(srv.logger)).
		WithConfig(&service.ServiceConfig{NodeID: 1, Version: "test", Shards: []uint64{qbshards.PlatformShardID}}).
		WithQRDBClient(srv.qrdbClient).
		WithSecretsManager(manager).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, svc.Close()) })
	require.NotNil(t, svc.Secrets())
	return svc
}

// storeSecret stores value at id as ctx's caller.
func storeSecret(ctx context.Context, svc service.SecretsService, id, value string) error {
	_, err := svc.StoreSecret(ctx, &service.StoreSecretRequest{SecretID: id, Name: id, Data: []byte(value)})
	return err
}

// secretValue reads the secret id as ctx's caller.
func secretValue(ctx context.Context, svc service.SecretsService, id string) (string, error) {
	resp, err := svc.GetSecret(ctx, &service.GetSecretRequest{SecretID: id})
	if err != nil {
		return "", err
	}
	return string(resp.Data), nil
}

// secretIDs lists the secrets ctx's caller sees.
func secretIDs(ctx context.Context, t *testing.T, svc service.SecretsService) []string {
	t.Helper()
	resp, err := svc.ListSecrets(ctx, &service.ListSecretsRequest{Limit: 100})
	require.NoError(t, err)
	ids := make([]string, 0, len(resp.Secrets))
	for _, secret := range resp.Secrets {
		ids = append(ids, secret.SecretID)
	}
	return ids
}

// nodeSecretKeys returns every secret key in the stores of the test's tenants
// and of the system tenant.
func nodeSecretKeys(t *testing.T, srv *Server) []string {
	t.Helper()
	return ownStoreKeys(t, srv, secretsKeyRoot)
}

// everySecretVerb calls each verb of the secrets service on id.
func everySecretVerb(ctx context.Context, svc service.SecretsService, id string) map[string]error {
	verbs := map[string]error{"store": storeSecret(ctx, svc, id, "v")}
	_, verbs["get"] = secretValue(ctx, svc, id)
	_, verbs["list"] = svc.ListSecrets(ctx, &service.ListSecretsRequest{Limit: 10})
	_, verbs["rotate"] = svc.RotateSecret(ctx, &service.RotateSecretRequest{SecretID: id, NewData: []byte("w")})
	_, verbs["versions"] = svc.ListSecretVersions(ctx, &service.ListSecretVersionsRequest{SecretID: id, Limit: 10})
	_, verbs["delete"] = svc.DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: id, PermanentlyDelete: true, AllVersions: true})
	return verbs
}

// TestTenantSecrets_CallerWithoutKVPermission proves a user who holds no kv:*
// permission uses every secrets verb on a node that decides every call.
func TestTenantSecrets_CallerWithoutKVPermission(t *testing.T) {
	srv := newEnforcingNode(t)
	svc := secretsServiceOver(t, srv, srv.newTenantSecretsKVStore()).Secrets()
	ctx := callerIn(aliceTenant)

	require.NoError(t, storeSecret(ctx, svc, "app/db", "v1"))
	require.NoError(t, storeSecret(ctx, svc, "app/api", "k1"))
	_, err := svc.RotateSecret(ctx, &service.RotateSecretRequest{SecretID: "app/db", NewData: []byte("v2")})
	require.NoError(t, err)

	got, err := secretValue(ctx, svc, "app/db")
	require.NoError(t, err)
	assert.Equal(t, "v2", got)
	versions, err := svc.ListSecretVersions(ctx, &service.ListSecretVersionsRequest{SecretID: "app/db", Limit: 10})
	require.NoError(t, err)
	assert.Len(t, versions.Versions, 2)
	assert.ElementsMatch(t, []string{"app/db", "app/api"}, secretIDs(ctx, t, svc))

	_, err = svc.DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: "app/db", PermanentlyDelete: true, AllVersions: true})
	require.NoError(t, err)
	_, err = secretValue(ctx, svc, "app/db")
	require.Error(t, err)
	assert.True(t, dberrors.IsNotFound(err), "got %v", err)
}

// TestTenantSecrets_TenantsShareNoSecret proves tenants that share one store
// each see their own secret at one path, that no listing returns another
// tenant's, and that a system caller neither lists nor names a tenant's.
func TestTenantSecrets_TenantsShareNoSecret(t *testing.T) {
	srv := newEnforcingNode(t)
	svc := secretsServiceOver(t, srv, srv.newTenantSecretsKVStore()).Secrets()
	tenants := []string{"acme", "acme-2", "acme2"}
	for _, tenantID := range tenants {
		require.NoError(t, storeSecret(callerIn(tenantID), svc, "app/shared", "of "+tenantID))
		require.NoError(t, storeSecret(callerIn(tenantID), svc, "only/"+tenantID, "x"))
	}
	system := callerIn(tenantctx.SystemTenantID)
	require.NoError(t, storeSecret(system, svc, "platform/key", "p"))

	for _, tenantID := range tenants {
		got, err := secretValue(callerIn(tenantID), svc, "app/shared")
		require.NoError(t, err)
		assert.Equal(t, "of "+tenantID, got)
		assert.ElementsMatch(t, []string{"app/shared", "only/" + tenantID}, secretIDs(callerIn(tenantID), t, svc))
	}
	assert.Equal(t, []string{"platform/key"}, secretIDs(system, t, svc))

	before := nodeSecretKeys(t, srv)
	for verb, err := range everySecretVerb(system, svc, "tenant/acme/app/shared") {
		if verb != "list" {
			require.Error(t, err, verb)
		}
	}
	assert.ElementsMatch(t, before, nodeSecretKeys(t, srv), "a refused call writes and removes nothing")

	_, err := svc.DeleteSecret(callerIn("acme"), &service.DeleteSecretRequest{SecretID: "app/shared", PermanentlyDelete: true, AllVersions: true})
	require.NoError(t, err)
	_, err = secretValue(callerIn("acme-2"), svc, "app/shared")
	require.NoError(t, err, "a delete reaches the caller's own secret only")
}

// TestTenantSecrets_CallWithoutCallerOrTenantIsRefused proves such a call is
// refused before a store is opened and leaves no record.
func TestTenantSecrets_CallWithoutCallerOrTenantIsRefused(t *testing.T) {
	srv := newEnforcingNode(t)
	resolver := &countingResolver{inner: &resolverAdapter{inner: srv.liveTenantStoreResolver()}}
	store := srv.newTenantSecretsKVStore()
	store.store = newTenantRoutingKVStore(resolver)
	svc := secretsServiceOver(t, srv, store).Secrets()

	for name, ctx := range map[string]context.Context{
		"no caller": tenantctx.WithTenant(context.Background(), aliceTenant),
		"no tenant": qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice"}),
	} {
		for verb, err := range everySecretVerb(ctx, svc, "app/db") {
			require.Error(t, err, "%s: %s", name, verb)
			if name == "no caller" {
				assert.True(t, dberrors.Is(err, dberrors.ErrUnauthorized), "%s: %v", verb, err)
			}
		}
	}
	assert.Zero(t, resolver.calls, "no store is opened")
	assert.Empty(t, nodeSecretKeys(t, srv))
}

// TestTenantSecretsKVStore_KeyOfAnotherTenantIsRefused proves every verb
// checks the key's tenant against the call's, and a tenant's key against a
// call with no caller, before a store is opened.
func TestTenantSecretsKVStore_KeyOfAnotherTenantIsRefused(t *testing.T) {
	resolver := &countingResolver{inner: newFakeStoreResolver(qrdbsdk.NewMemoryKVStore())}
	store := &tenantSecretsKVStore{store: newTenantRoutingKVStore(resolver)}
	key := secretsKeyRoot + "tenant/acme/app/db/current"
	each := func(string, []byte) error { return nil }

	for _, tc := range []struct {
		name string
		ctx  context.Context
		code dberrors.ErrorCode
	}{
		{"another tenant", callerIn("acme-2"), dberrors.ErrCrossTenantAccess},
		{"system tenant", callerIn(tenantctx.SystemTenantID), dberrors.ErrCrossTenantAccess},
		{"no caller", tenantctx.WithTenant(context.Background(), "acme"), dberrors.ErrUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verbs := map[string]error{
				"put":    store.Put(tc.ctx, key, []byte("v")),
				"delete": store.Delete(tc.ctx, key),
				"scan":   store.Scan(tc.ctx, key, each),
			}
			_, verbs["get"] = store.Get(tc.ctx, key)
			_, verbs["list"] = store.List(tc.ctx, key)
			_, verbs["put if absent"] = store.PutIfAbsent(tc.ctx, key, []byte("v"))
			_, verbs["compare and delete"] = store.CompareAndDelete(tc.ctx, key, []byte("v"))
			_, verbs["compare and swap"] = store.CompareAndSwap(tc.ctx, key, []byte("v"), []byte("w"))
			for verb, err := range verbs {
				require.Error(t, err, verb)
				assert.True(t, dberrors.Is(err, tc.code), "%s: %v", verb, err)
			}
		})
	}
	assert.Zero(t, resolver.calls, "no store is opened")
}

// unreadableSecretsStore fails every read.
type unreadableSecretsStore struct {
	*tenantSecretsKVStore
	err error
}

func (s unreadableSecretsStore) Get(context.Context, string) ([]byte, error) { return nil, s.err }

func (s unreadableSecretsStore) Scan(context.Context, string, func(string, []byte) error) error {
	return s.err
}

// TestTenantSecrets_ReadErrorWritesNothing proves a store that cannot be read
// is never taken for one that holds no secret.
func TestTenantSecrets_ReadErrorWritesNothing(t *testing.T) {
	srv := newEnforcingNode(t)
	unreadable := errors.New("store unreadable")
	svc := secretsServiceOver(t, srv, unreadableSecretsStore{srv.newTenantSecretsKVStore(), unreadable}).Secrets()
	for verb, err := range everySecretVerb(callerIn(aliceTenant), svc, "app/db") {
		require.ErrorIs(t, err, unreadable, verb)
		assert.True(t, dberrors.Is(err, dberrors.ErrInternal), "%s: %v", verb, err)
	}
	assert.Empty(t, nodeSecretKeys(t, srv))
}

// TestTenantSecrets_SealedTenantIsRefused proves a sealed tenant's secrets are
// unavailable and never reach the shared store.
func TestTenantSecrets_SealedTenantIsRefused(t *testing.T) {
	srv := newEnforcingNode(t)
	resolver := newFakeStoreResolver(srv.ownTenantStore())
	resolver.sealTenant(aliceTenant)
	store := srv.newTenantSecretsKVStore()
	store.store = newTenantRoutingKVStore(resolver)
	svc := secretsServiceOver(t, srv, store).Secrets()
	for verb, err := range everySecretVerb(callerIn(aliceTenant), svc, "app/db") {
		require.ErrorIs(t, err, qrdbsdk.ErrTenantStoreSealed, verb)
	}
	assert.Empty(t, nodeSecretKeys(t, srv))
}

// TestTenantSecrets_ScheduledRotationReachesEveryTenant proves a rotation with
// no caller behind it rotates the due secrets of the platform, of a tenant in
// the shared store and of a tenant with a store of its own, and that a sealed
// tenant is reported and stops none of them.
func TestTenantSecrets_ScheduledRotationReachesEveryTenant(t *testing.T) {
	srv := newEnforcingNode(t)
	resolver := newFakeStoreResolver(srv.ownTenantStore())
	resolver.barrierTenant("own")
	resolver.sealTenant("sealed")
	var skipped []string
	store := &tenantSecretsKVStore{
		store:   newTenantRoutingKVStore(resolver),
		tenants: func(context.Context) ([]string, error) { return []string{"sealed", "acme", "own"}, nil },
		skipped: func(tenantID string, _ error) { skipped = append(skipped, tenantID) },
	}
	svc := secretsServiceOver(t, srv, store).Secrets()
	owners := []string{tenantctx.SystemTenantID, "acme", "own"}
	for _, tenantID := range owners {
		_, err := svc.StoreSecret(callerIn(tenantID), &service.StoreSecretRequest{
			SecretID: "app/db", Name: "app/db", Data: []byte("old"),
			Metadata: map[string]string{
				secrets.MetaAutoGenerated: "true", secrets.MetaSpecLength: "32", secrets.MetaSpecEncoding: "hex",
				"rotation_enabled": "true", "rotation_interval": "1h",
			},
		})
		require.NoError(t, err)
	}

	rotator, ok := svc.(interface {
		RotateDueSecrets(ctx context.Context) (*schedulerhandlers.SecretsRotationResult, error)
	})
	require.True(t, ok)
	result, err := rotator.RotateDueSecrets(context.Background())
	require.NoError(t, err)
	assert.Equal(t, len(owners), result.Rotated, "%+v", result)
	assert.Equal(t, []string{"sealed"}, skipped)
	for _, tenantID := range owners {
		got, err := secretValue(callerIn(tenantID), svc, "app/db")
		require.NoError(t, err)
		assert.NotEqual(t, "old", got, tenantID)
	}
}

// newSealedEnforcingNode boots an embedded node that authorizes every call and
// encrypts its store, which the secrets manager requires.
func newSealedEnforcingNode(t *testing.T) *Server {
	t.Helper()
	srv := newSealedStandaloneServerWith(t, func(cfg *config.Config) { cfg.Security.RequireAuthz = true })
	srv.qrdbClient = newNodeBackedShardedClient(srv.qrdbNode)
	return srv
}

// TestTenantSecrets_NodeListsItsTenantsForTheSweep proves the sweep of a
// running node finds a registered tenant's secrets, and that no caller's
// listing does.
func TestTenantSecrets_NodeListsItsTenantsForTheSweep(t *testing.T) {
	srv := newSealedEnforcingNode(t)
	_, err := srv.rawQRDBTenantServicer().CreateTenant(context.Background(), "acme", "acme", qrdbtenant.IsolationPrefix)
	require.NoError(t, err)
	require.NoError(t, srv.startSecrets())
	require.NoError(t, srv.secretsManager.Store(callerIn("acme"), "tenant/acme/app/db", map[string][]byte{"data": []byte("v")}, nil))

	swept, err := srv.secretsManager.List(auth.NewSystemContext(context.Background()), "")
	require.NoError(t, err)
	assert.Equal(t, []string{"tenant/acme/app/db"}, swept)
	listed, err := srv.secretsManager.List(callerIn(tenantctx.SystemTenantID), "")
	require.NoError(t, err)
	assert.Empty(t, listed)
}

// TestTenantSecrets_StartupResolvesAPlatformSecret proves a kms:// reference
// resolves at start, when no caller and no tenant is bound.
func TestTenantSecrets_StartupResolvesAPlatformSecret(t *testing.T) {
	srv := newEnforcingNode(t)
	require.NoError(t, srv.startSecrets())
	srv.quicBaaSService = secretsServiceOver(t, srv, srv.newTenantSecretsKVStore())
	client := &lazyKMSSecretsClient{s: srv}

	made, err := client.EnsureSecret(context.Background(), "platform/ca-password", 32, "hex")
	require.NoError(t, err)
	require.NotEmpty(t, made)
	again, err := client.EnsureSecret(context.Background(), "platform/ca-password", 32, "hex")
	require.NoError(t, err)
	assert.Equal(t, made, again)

	require.NoError(t, storeSecret(callerIn(tenantctx.SystemTenantID), srv.quicBaaSService.Secrets(), "platform/tpm", "auth"))
	got, err := client.GetSecret(context.Background(), "platform/tpm")
	require.NoError(t, err)
	assert.Equal(t, "auth", string(got))
}

// TestNodeSecrets_WorksInThePathsTenant proves the service plane issues, reads,
// lists and removes a tenant's credential with no caller, in that tenant only.
func TestNodeSecrets_WorksInThePathsTenant(t *testing.T) {
	srv := newSealedEnforcingNode(t)
	require.NoError(t, srv.startSecrets())
	node := &nodeSecrets{manager: srv.secretsManager}
	ctx := context.Background()
	path := "tenant/acme/services/web/token"

	require.NoError(t, node.Store(ctx, path, map[string][]byte{"data": []byte("t")}, nil))
	data, _, err := node.Get(ctx, path)
	require.NoError(t, err)
	assert.Equal(t, "t", string(data["data"]))
	listed, err := node.List(ctx, "tenant/acme/")
	require.NoError(t, err)
	assert.Equal(t, []string{path}, listed)
	other, err := node.List(ctx, "tenant/acme-2/")
	require.NoError(t, err)
	assert.Empty(t, other)
	require.NoError(t, node.Destroy(ctx, path))
	assert.Empty(t, nodeSecretKeys(t, srv))
}

// TestNodeSecrets_ListWithoutATenantStaysInThePlatform proves a prefix that
// names no tenant lists the platform's secrets and never a tenant's, although
// the node's sweep over the same store finds them.
func TestNodeSecrets_ListWithoutATenantStaysInThePlatform(t *testing.T) {
	srv := newSealedEnforcingNode(t)
	_, err := srv.rawQRDBTenantServicer().CreateTenant(context.Background(), "acme", "acme", qrdbtenant.IsolationPrefix)
	require.NoError(t, err)
	require.NoError(t, srv.startSecrets())
	node := &nodeSecrets{manager: srv.secretsManager}
	ctx := context.Background()
	require.NoError(t, node.Store(ctx, "tenant/acme/app/db", map[string][]byte{"data": []byte("t")}, nil))
	require.NoError(t, node.Store(ctx, "platform/key", map[string][]byte{"data": []byte("p")}, nil))

	swept, err := srv.secretsManager.List(auth.NewSystemContext(ctx), "")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"platform/key", "tenant/acme/app/db"}, swept)
	listed, err := node.List(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"platform/key"}, listed)
	listed, err = node.List(ctx, "tenant/")
	require.NoError(t, err)
	assert.Empty(t, listed)
}

// TestTenantSecretsKVStore_SystemMarkKeepsTheKeysTenant proves the platform's
// own work still names the tenant it works in: the mark alone opens no
// tenant's key.
func TestTenantSecretsKVStore_SystemMarkKeepsTheKeysTenant(t *testing.T) {
	store := &tenantSecretsKVStore{store: newTenantRoutingKVStore(newFakeStoreResolver(qrdbsdk.NewMemoryKVStore()))}
	key := secretsKeyRoot + "tenant/acme/app/db/current"
	require.NoError(t, store.Put(auth.NewSystemContext(tenantctx.WithTenant(context.Background(), "acme")), key, []byte("v")))
	_, err := store.Get(auth.NewSystemContext(context.Background()), key)
	assert.True(t, dberrors.Is(err, dberrors.ErrCrossTenantAccess), "got %v", err)
}
