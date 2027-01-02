package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgerrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	pkgsecrets "github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/kmstenant"
	secrets "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

const atRestSecretID = "app/db"

// secretsNode opens the real service over backend, with or without a seal, and
// returns it with an embedded client.
func secretsNode(t *testing.T, backend pkgsecrets.Backend, sealed bool) (service.QuicBaaS, secrets.Client) {
	t.Helper()
	manager, err := pkgsecrets.NewManager(&pkgsecrets.ManagerOptions{Backend: backend, AtRestEncrypted: sealed})
	require.NoError(t, err)
	svc, err := service.NewServiceBuilder().
		WithConfig(&service.ServiceConfig{NodeID: 1, RequestTimeout: 5 * time.Second}).
		WithRaftNode(&unusedRaftNode{}).
		WithKMSManager(kmstenant.NewManager()).
		WithSecretsManager(manager).
		Build()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, svc.Close()) })
	tr, err := New(svc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tr.Close() })
	return svc, secrets.NewClient(tr)
}

// secretsNodeWithoutSeal stores two versions of atRestSecretID through a sealed
// node and opens the same store through a node without a seal.
func secretsNodeWithoutSeal(t *testing.T, ctx context.Context) (service.QuicBaaS, secrets.Client) {
	t.Helper()
	backend := pkgsecrets.NewMemoryBackend()
	_, sealed := secretsNode(t, backend, true)
	_, err := sealed.Store(ctx, &secrets.StoreSecretRequest{Path: atRestSecretID, Raw: []byte("v1")})
	require.NoError(t, err)
	_, err = sealed.Rotate(ctx, &secrets.RotateSecretRequest{SecretID: atRestSecretID, NewData: []byte("v2")})
	require.NoError(t, err)
	got, err := sealed.GetVersion(ctx, &secrets.GetSecretVersionRequest{SecretID: atRestSecretID, Version: 1})
	require.NoError(t, err)
	require.Equal(t, []byte("v1"), got.Data)
	return secretsNode(t, backend, false)
}

func requireSealRequired(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, pkgsecrets.ErrAtRestEncryptionRequired)
	assert.Equal(t, sdkerrors.CodePreconditionFailed, sdkerrors.Code(err))
	assert.ErrorContains(t, err, "seal.enabled")
}

// TestSecretsClient_WithoutSealRefusesSecretValues: every operation that writes
// or reads a secret value is refused with the typed error on a node without a
// seal, also for a secret that is already stored.
func TestSecretsClient_WithoutSealRefusesSecretValues(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	svc, client := secretsNodeWithoutSeal(t, ctx)

	for _, tc := range []struct {
		name string
		call func() (any, error)
	}{
		{"rotate", func() (any, error) {
			return client.Rotate(ctx, &secrets.RotateSecretRequest{SecretID: atRestSecretID, NewData: []byte("v3")})
		}},
		{"roll back", func() (any, error) {
			return client.Rollback(ctx, &secrets.RollbackSecretRequest{SecretID: atRestSecretID, TargetVersion: 1})
		}},
		{"ensure a stored secret", func() (any, error) {
			return client.Ensure(ctx, &secrets.EnsureSecretRequest{Path: atRestSecretID, Length: 32, Encoding: "hex"})
		}},
		{"ensure a new secret", func() (any, error) {
			return client.Ensure(ctx, &secrets.EnsureSecretRequest{Path: "app/new", Length: 32, Encoding: "hex"})
		}},
		{"get a version", func() (any, error) {
			return client.GetVersion(ctx, &secrets.GetSecretVersionRequest{SecretID: atRestSecretID, Version: 1})
		}},
		{"get with a version option", func() (any, error) {
			return client.Get(ctx, atRestSecretID, secrets.WithVersion(1))
		}},
		{"borrow a version", func() (any, error) {
			var lent any // stays nil unless the callback runs
			err := client.GetWithBytes(ctx, atRestSecretID, "", func([]byte) error {
				lent = "the callback ran"
				return nil
			}, secrets.WithVersion(1))
			return lent, err
		}},
		{"list", func() (any, error) { return client.List(ctx, "app/") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.call()
			requireSealRequired(t, err)
			assert.Nil(t, got)
		})
	}
	// The client has no watch: a program that embeds the server watches
	// through the service, whose errors carry the service's own code.
	t.Run("watch", func(t *testing.T) {
		changes, err := svc.Secrets().WatchSecretsByPrefix(ctx, &service.WatchSecretsRequest{Prefix: "app/"})
		require.ErrorIs(t, err, pkgsecrets.ErrAtRestEncryptionRequired)
		assert.Equal(t, pkgerrors.ErrPreconditionFailed, pkgerrors.Code(err))
		assert.ErrorContains(t, err, "seal.enabled")
		assert.Nil(t, changes)
	})

	versions, err := client.ListVersions(ctx, atRestSecretID)
	require.NoError(t, err)
	assert.Len(t, versions.Versions, 2, "a refused call changed the stored versions")
	_, err = client.ListVersions(ctx, "app/new")
	assert.ErrorIs(t, err, pkgsecrets.ErrSecretNotFound, "a refused ensure stored a secret")
}

// TestSecretsClient_WithoutSealCleansUp: listing versions, deleting and
// destroying read no secret value, so a node without a seal allows them.
func TestSecretsClient_WithoutSealCleansUp(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())

	t.Run("list versions", func(t *testing.T) {
		_, client := secretsNodeWithoutSeal(t, ctx)
		got, err := client.ListVersions(ctx, atRestSecretID)
		require.NoError(t, err)
		require.Len(t, got.Versions, 2)
		for _, v := range got.Versions {
			assert.Empty(t, v.Data, "version %d lists its value", v.Version)
		}
	})
	t.Run("delete", func(t *testing.T) {
		svc, client := secretsNodeWithoutSeal(t, ctx)
		require.NoError(t, client.Delete(ctx, atRestSecretID))
		got, err := svc.Secrets().ListSecretVersions(ctx, &service.ListSecretVersionsRequest{SecretID: atRestSecretID})
		require.NoError(t, err, "the delete destroyed the secret")
		require.Len(t, got.Versions, 2, "the delete removed a version")
		latest := got.Versions[0]
		for _, v := range got.Versions {
			if v.Version > latest.Version {
				latest = v
			}
		}
		require.EqualValues(t, 2, latest.Version)
		require.NotNil(t, latest.DeletedAt, "the delete did not mark the latest version")
		assert.False(t, latest.DeletedAt.IsZero(), "the latest version has no deletion time")
	})
	// The client only deletes: a program that embeds the server destroys
	// through the service.
	t.Run("destroy", func(t *testing.T) {
		svc, client := secretsNodeWithoutSeal(t, ctx)
		_, err := svc.Secrets().DeleteSecret(ctx, &service.DeleteSecretRequest{SecretID: atRestSecretID, PermanentlyDelete: true})
		require.NoError(t, err)
		_, err = client.ListVersions(ctx, atRestSecretID)
		assert.ErrorIs(t, err, pkgsecrets.ErrSecretNotFound, "a destroyed secret still has versions")
	})
}
