package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// credentialReadHookStore runs hook once, right after the first read of
// hookKey returns, so a test can land a competing teardown between a
// teardown's read of the credential record and its revocation.
type credentialReadHookStore struct {
	*dsGuardedStore
	mu      sync.Mutex
	hookKey string
	hook    func()
}

func (s *credentialReadHookStore) Get(ctx context.Context, key string) ([]byte, error) {
	v, err := s.dsGuardedStore.Get(ctx, key)
	s.mu.Lock()
	hook := s.hook
	if key != s.hookKey || hook == nil {
		s.mu.Unlock()
		return v, err
	}
	s.hook = nil
	s.mu.Unlock()
	hook()
	return v, err
}

// TestDynamicSecrets_OverlappingTeardownSparesAReplacement: the expiry hook
// reads the credential record; before it revokes, a revoker tears the
// credential down and a caller stores a replacement under the released
// name. The slower teardown's claim on the record it read fails, so it
// does not delete the replacement by name.
func TestDynamicSecrets_OverlappingTeardownSparesAReplacement(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	kv := &credentialReadHookStore{dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()}}
	f := newMaterialFixtureOver(t, kv)
	resp := f.generate(t, ctx, time.Hour)
	name := credstore.ReferenceName(resp.Credential.CredentialID)
	require.True(t, f.stores.has("", name))

	store, err := f.stores.storeFor(ctx)
	require.NoError(t, err)
	kv.mu.Lock()
	kv.hookKey = CredentialPrefix + resp.Credential.CredentialID
	kv.hook = func() {
		_, revokeErr := f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
		require.NoError(t, revokeErr)
		require.False(t, f.stores.has("", name), "the first teardown revoked the material")
		require.NoError(t, store.Put(ctx, name, []byte("replacement")))
	}
	kv.mu.Unlock()

	require.NoError(t, f.svc.destroyExpiredCredential(ctx, resp.Lease))
	assert.True(t, f.stores.has("", name), "the slower teardown deleted the replacement")
}

// TestDynamicSecrets_TeardownClaimRefusesAStaleRecord drives the claim
// directly: a record rewritten since the teardown read it, or gone, is not
// claimed; the record read is claimed exactly once.
func TestDynamicSecrets_TeardownClaimRefusesAStaleRecord(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	require.NotEmpty(t, raw)

	claimed, err := f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	require.True(t, claimed, "the record read is claimed")
	claimed, err = f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	require.False(t, claimed, "a second teardown holding the same read loses")

	record, err := f.svc.loadCredential(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, record, "the claimed record still decodes as the credential")
	assert.Equal(t, id, record.CredentialID)

	require.NoError(t, f.kv.Delete(ctx, CredentialPrefix+id))
	claimed, err = f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	assert.False(t, claimed, "a deleted record is not claimed")
}
