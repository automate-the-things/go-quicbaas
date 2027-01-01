package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// tenantCtx1655 is a request context of the named tenant.
func tenantCtx1655(tenantID string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenantID)
}

// TestRollbackSecret_ReportsTheVersionARead_Returns rolls version 5 back to 2:
// the answer names the version a following read returns, with version 2's value.
func TestRollbackSecret_ReportsTheVersionARead_Returns(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	for i := 1; i <= 5; i++ {
		_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte(fmt.Sprintf("v%d", i))})
		require.NoError(t, err)
	}

	rolled, err := svc.RollbackSecret(ctx, &RollbackSecretRequest{SecretID: "app/key", TargetVersion: 2})
	require.NoError(t, err)
	read, err := svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.Equal(t, uint64(6), rolled.NewVersion)
	assert.Equal(t, read.Version, rolled.NewVersion)
	assert.Equal(t, "v2", string(read.Data))
}

// storePages stores readable, disabled and expired secrets and another
// tenant's, and returns the paths tenant-a may see.
func storePages(t *testing.T, svc *secretsService, ctx context.Context) []string {
	t.Helper()
	var want []string
	past := time.Now().Add(-time.Hour)
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("app/s%d", i)
		_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: id, Data: []byte(id)})
		require.NoError(t, err)
		want = append(want, id)
		gone := fmt.Sprintf("app/s%d-expired", i)
		_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: gone, Data: []byte("x"), ExpiresAt: &past})
		require.NoError(t, err)
	}
	_, err := svc.StoreSecret(tenantCtx1655("tenant-b"), &StoreSecretRequest{SecretID: "app/s0-other", Data: []byte("b")})
	require.NoError(t, err)
	return want
}

// TestListSecrets_PagesReturnEachSecretOnce walks the pages by cursor.
func TestListSecrets_PagesReturnEachSecretOnce(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	want := storePages(t, svc, ctx)

	var got []string
	cursor := ""
	for page := 0; ; page++ {
		require.Less(t, page, 10, "paging does not end")
		resp, err := svc.ListSecrets(ctx, &ListSecretsRequest{Prefix: "app/", Limit: 3, Cursor: cursor})
		require.NoError(t, err)
		assert.LessOrEqual(t, len(resp.Secrets), 3)
		assert.Equal(t, len(want), resp.TotalCount)
		assert.Equal(t, resp.NextCursor != "", resp.HasMore)
		for _, secret := range resp.Secrets {
			got = append(got, secret.SecretID)
		}
		if !resp.HasMore {
			break
		}
		cursor = resp.NextCursor
	}
	assert.Equal(t, want, got)
}

// TestListSecrets_PrefixFromTheFilter: gRPC and MCP carry the prefix in the
// filter, and the list keeps to it.
func TestListSecrets_PrefixFromTheFilter(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	for _, id := range []string{"app/a", "db/b"} {
		_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: id, Data: []byte("v")})
		require.NoError(t, err)
	}

	resp, err := svc.ListSecrets(ctx, &ListSecretsRequest{Filter: map[string]string{ListSecretsFilterPrefix: "db/"}})
	require.NoError(t, err)
	require.Len(t, resp.Secrets, 1)
	assert.Equal(t, "db/b", resp.Secrets[0].SecretID)
}

// TestGetSecretsByPrefix_PagesReturnEachSecretOnce does the same for the
// prefix read, whose limit counts only secrets the caller may see.
func TestGetSecretsByPrefix_PagesReturnEachSecretOnce(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	want := storePages(t, svc, ctx)
	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/disabled", Data: []byte("x")})
	require.NoError(t, err)
	_, err = svc.UpdateSecretStatus(ctx, &UpdateSecretStatusRequest{SecretID: "app/disabled", Status: SecretStatusDisabled})
	require.NoError(t, err)

	seen := map[string]int{}
	cursor := ""
	for page := 0; ; page++ {
		require.Less(t, page, 10, "paging does not end")
		resp, err := svc.GetSecretsByPrefix(ctx, &GetSecretsByPrefixRequest{Prefix: "app/", IncludeData: true, Limit: 3, Cursor: cursor})
		require.NoError(t, err)
		assert.Equal(t, len(want), resp.TotalCount)
		if resp.HasMore {
			assert.Len(t, resp.Metadata, 3, "a page before the last is full")
		}
		for path := range resp.Metadata {
			seen[path]++
			assert.Equal(t, path, string(resp.Secrets[path]["data"]))
		}
		if !resp.HasMore {
			break
		}
		cursor = resp.NextCursor
	}
	assert.Len(t, seen, len(want))
	for _, id := range want {
		assert.Equal(t, 1, seen[id], id)
	}
}

// TestSecretsPaging_ForeignCursorRefused shows a cursor the service did not
// make is an error, not a restart from the first page.
func TestSecretsPaging_ForeignCursorRefused(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	_, err := svc.ListSecrets(ctx, &ListSecretsRequest{Cursor: "not a cursor!"})
	assert.Equal(t, errors.ErrInvalidInput, errors.Code(err))
	_, err = svc.GetSecretsByPrefix(ctx, &GetSecretsByPrefixRequest{Prefix: "app/", Cursor: "not a cursor!"})
	assert.Equal(t, errors.ErrInvalidInput, errors.Code(err))
}

// TestExpiredSecret_IsNotReturned drives every read of a secret whose current
// version has expired, the older unexpired version included.
func TestExpiredSecret_IsNotReturned(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("v1"), ExpiresAt: &future})
	require.NoError(t, err)
	_, err = svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	require.NoError(t, err, "a secret before its expiry is returned")
	_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("v2"), ExpiresAt: &past})
	require.NoError(t, err)

	_, err = svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))
	var expired *SecretExpiredError
	assert.ErrorAs(t, err, &expired)
	_, err = svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key", Version: 1})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))
	_, err = svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "app/key", Version: 1})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))
	_, err = svc.RotateSecret(ctx, &RotateSecretRequest{SecretID: "app/key", NewData: []byte("v3")})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))

	// A new value with no expiry is readable again; the expired version is not.
	_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("v3")})
	require.NoError(t, err)
	read, err := svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.Equal(t, "v3", string(read.Data))
	_, err = svc.GetSecretVersion(ctx, &GetSecretVersionRequest{SecretID: "app/key", Version: 2})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))
}

// TestStoreSecret_UnreadableExpiryRefused refuses an expires_at set through
// the metadata that is not a time, and stores nothing.
func TestStoreSecret_UnreadableExpiryRefused(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	_, err := svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("v1"), Metadata: map[string]string{"expires_at": "soon"}})
	assert.Equal(t, errors.ErrInvalidInput, errors.Code(err))
	_, err = svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	assert.Equal(t, errors.ErrNotFound, errors.Code(err))
	assert.True(t, secretExpired(map[string]string{"expires_at": "soon"}, time.Now()), "a stored value that is no time fails closed")
}

// TestWatchSecretsByPrefix_StartVersionRefused refuses the field instead of
// ignoring it.
func TestWatchSecretsByPrefix_StartVersionRefused(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx, cancel := context.WithCancel(tenantCtx1655("tenant-a"))
	defer cancel()
	for _, v := range []int64{7, -1} {
		changes, err := svc.WatchSecretsByPrefix(ctx, &WatchSecretsRequest{Prefix: "app/", StartVersion: v})
		assert.Equal(t, errors.ErrInvalidInput, errors.Code(err))
		assert.Nil(t, changes)
	}
}

// TestStoreSecret_KeepsTheRotationPolicy stores a new value over a secret with
// a policy: the policy stands, and the scan still performs it.
func TestStoreSecret_KeepsTheRotationPolicy(t *testing.T) {
	svc, _ := newRotationTestService(t)
	ctx := tenantCtx1655("tenant-a")
	next := time.Now().Add(time.Hour).UTC()
	storeWithPolicy(t, svc, ctx, "app/key", &SecretRotationPolicy{Enabled: true, Interval: time.Hour, NextRotation: next, RetainVersions: 3})
	before, err := svc.GetRotationPolicy(ctx, &GetRotationPolicyRequest{SecretID: "app/key"})
	require.NoError(t, err)

	// The caller's metadata cannot replace the stored policy either.
	_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("new"), Metadata: map[string]string{"rotation_enabled": "false", "owner": "ops"}})
	require.NoError(t, err)

	after, err := svc.GetRotationPolicy(ctx, &GetRotationPolicyRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.Equal(t, before.Policy, after.Policy)
	read, err := svc.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.Equal(t, "new", string(read.Data))
	assert.Equal(t, "ops", read.Metadata["owner"])

	_, metadata, err := svc.secretsManager.Get(ctx, secretsTenantScopedID("tenant-a", "app/key"))
	require.NoError(t, err)
	_, _, err = secretRotationSpec("app/key", map[string][]byte{"data": read.Data}, metadata)
	assert.NoError(t, err, "the spec the policy needs is kept with it")
}

// TestStoreSecret_PolicySetDuringTheStoreIsKept sets a policy between the
// store's read and its write: the write is retried on the record that has it.
func TestStoreSecret_PolicySetDuringTheStoreIsKept(t *testing.T) {
	base, err := secrets.NewManager(&secrets.ManagerOptions{Backend: secrets.NewMemoryBackend(), AtRestEncrypted: true})
	require.NoError(t, err)
	direct := newSecretsService(base, newMockLogger())
	ctx := tenantCtx1655("tenant-a")
	storeWithPolicy(t, direct, ctx, "app/key", nil)

	raced := false
	mgr := &interleavingSecretsManager{Manager: base, before: func() {
		if raced {
			return
		}
		raced = true
		_, err := direct.SetRotationPolicy(ctx, &SetRotationPolicyRequest{SecretID: "app/key", Policy: &SecretRotationPolicy{Enabled: true, Interval: time.Hour}})
		require.NoError(t, err)
	}}
	svc := newSecretsService(mgr, newMockLogger())
	_, err = svc.StoreSecret(ctx, &StoreSecretRequest{SecretID: "app/key", Data: []byte("new")})
	require.NoError(t, err)
	require.True(t, raced)

	policy, err := direct.GetRotationPolicy(ctx, &GetRotationPolicyRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.True(t, policy.Policy.Enabled)
	read, err := direct.GetSecret(ctx, &GetSecretRequest{SecretID: "app/key"})
	require.NoError(t, err)
	assert.Equal(t, "new", string(read.Data))
}
