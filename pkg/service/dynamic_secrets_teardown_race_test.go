package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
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
// reports a retryable conflict and does not delete the replacement; its
// retry finds the record gone and succeeds, still sparing the replacement.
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

	err = f.svc.destroyExpiredCredential(ctx, resp.Lease)
	requireConflict(t, err)
	assert.True(t, f.stores.has("", name), "the slower teardown deleted the replacement")
	require.NoError(t, f.svc.destroyExpiredCredential(ctx, resp.Lease), "the retry finds the teardown done")
	assert.True(t, f.stores.has("", name), "the retried teardown deleted the replacement")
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

	hold, err := f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	require.NotNil(t, hold, "the record read is claimed")
	assert.True(t, hold.until.After(time.Now()), "the claim holds into the future")
	hold, err = f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	require.Nil(t, hold, "a second teardown holding the same read loses")

	record, err := f.svc.loadCredential(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, record, "the claimed record still decodes as the credential")
	assert.Equal(t, id, record.CredentialID)

	require.NoError(t, f.kv.Delete(ctx, CredentialPrefix+id))
	hold, err = f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	assert.Nil(t, hold, "a deleted record is not claimed")
}

// TestDynamicSecrets_TeardownClaimIsExclusive: a second teardown that reads
// the record after the first claimed it is refused with a retryable
// conflict; it neither takes the claim over nor revokes the material, and
// the lease it was revoking stays active.
func TestDynamicSecrets_TeardownClaimIsExclusive(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID
	name := credstore.ReferenceName(id)

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	hold, err := f.svc.claimCredentialTeardown(ctx, id, raw)
	require.NoError(t, err)
	require.NotNil(t, hold)

	_, claimedRaw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	hold, err = f.svc.claimCredentialTeardown(ctx, id, claimedRaw)
	requireConflict(t, err)
	assert.Nil(t, hold, "a live claim is not taken over")
	_, after, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, claimedRaw, after, "the refused teardown left the claim as it was")

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	requireConflict(t, err)
	assert.True(t, f.stores.has("", name), "the refused teardown revoked the material")
	held, err := f.svc.leaseManager.GetLease(ctx, resp.LeaseID)
	require.NoError(t, err)
	assert.Nil(t, held.RevokedAt, "the lease was revoked while another teardown holds the claim")
}

// TestDynamicSecrets_LapsedTeardownClaimIsTakenOver: a claim whose holder
// stopped is taken over once it has lapsed past the skew margin, and the
// revoke then destroys the material and revokes the lease.
func TestDynamicSecrets_LapsedTeardownClaimIsTakenOver(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID
	name := credstore.ReferenceName(id)

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &fields))
	lapsed, err := json.Marshal(teardownClaim{
		Token: "stopped",
		Until: time.Now().Add(-credentialTeardownClaimSkew - time.Second),
	})
	require.NoError(t, err)
	fields[credentialTeardownClaimField] = lapsed
	stale, err := json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(ctx, CredentialPrefix+id, stale))

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	assert.False(t, f.stores.has("", name), "the material outlived the takeover")
	held, err := f.svc.leaseManager.GetLease(ctx, resp.LeaseID)
	require.NoError(t, err)
	assert.NotNil(t, held.RevokedAt)
}

func requireConflict(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb), "want a QBError, got %v", err)
	assert.Equal(t, errors.ErrConflict, qb.Code, "want a retryable conflict, got %v", err)
}
