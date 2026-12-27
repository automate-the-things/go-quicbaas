package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"slices"
	"strings"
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

	// The takeover destroys the material, but the stopped claimer's revoke
	// may still land and deletes by name: the record keeps the name
	// reserved, and the lease stays, until that claimer reports.
	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	requireConflict(t, err)
	assert.False(t, f.stores.has("", name), "the material outlived the takeover")
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	require.NoError(t, err, "the takeover released the name while the lapsed claimer's revoke may land")
	held, err := f.svc.leaseManager.GetLease(ctx, resp.LeaseID)
	require.NoError(t, err)
	assert.Nil(t, held.RevokedAt, "the lease was revoked while a lapsed claimer's revoke may land")
	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	requireConflict(t, err)

	// The stopped claimer's revoke returns and reports: the retry deletes
	// the record and revokes the lease.
	f.svc.retireCredentialTeardown(ctx, id, "stopped")
	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	assert.True(t, errors.IsNotFound(err), "the record outlived every revoke: %v", err)
	held, err = f.svc.leaseManager.GetLease(ctx, resp.LeaseID)
	require.NoError(t, err)
	assert.NotNil(t, held.RevokedAt)
}

// TestDynamicSecrets_LapsedTeardownClaimerIsOutwaited: a lapsed claimer
// that never reports (its node died) is outwaited for the quarantine, after
// which a teardown deletes the record and revokes the lease.
func TestDynamicSecrets_LapsedTeardownClaimerIsOutwaited(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &fields))
	parked, err := json.Marshal(teardownClaim{
		Superseded:   []string{"silent"},
		SupersededAt: time.Now().Add(-mintCleanupSupersededQuarantine - time.Second),
	})
	require.NoError(t, err)
	fields[credentialTeardownClaimField] = parked
	stale, err := json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(ctx, CredentialPrefix+id, stale))

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	assert.True(t, errors.IsNotFound(err), "the record outlived the quarantine: %v", err)
}

// credentialPutHookStore runs hook once, right before the first write of a
// credential record, so a test can land a teardown between the issuer's
// lease creation and its credential record write.
// parkHookStore runs hook once, right before the compare-and-swap that
// parks a teardown (the claim given up, its superseded claimers kept), so a
// test can move the record between the teardown's claim and its parking.
type parkHookStore struct {
	*dsGuardedStore
	mu   sync.Mutex
	hook func()
}

func (s *parkHookStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	hook := s.hook
	fire := hook != nil && parksATeardown(next)
	if fire {
		s.hook = nil
	}
	s.mu.Unlock()
	if fire {
		hook()
	}
	return s.dsGuardedStore.CompareAndSwap(ctx, key, expected, next)
}

// parksATeardown reports whether record carries a teardown claim with no
// claimer and superseded claimers held: a parked teardown.
func parksATeardown(record []byte) bool {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(record, &fields) != nil {
		return false
	}
	claim := teardownClaim{}
	held, ok := fields[credentialTeardownClaimField]
	if !ok || json.Unmarshal(held, &claim) != nil {
		return false
	}
	return claim.Token == "" && len(claim.Superseded) > 0
}

// TestDynamicSecrets_LostParkingGivesUpTheClaim (finding 6 of #3126): a
// teardown that took a lapsed claim over destroys the material and parks
// the record, but the stopped claimer reports first, so the parking
// compare-and-swap loses. The teardown re-reads the record and gives up its
// claim anyway, keeping the report: the retry, with no claimer and no
// superseded claimer left, deletes the record and revokes the lease at once
// instead of waiting out a finished teardown's claim.
func TestDynamicSecrets_LostParkingGivesUpTheClaim(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	kv := &parkHookStore{dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()}}
	f := newMaterialFixtureOver(t, kv)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID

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

	kv.mu.Lock()
	kv.hook = func() { f.svc.retireCredentialTeardown(ctx, id, "stopped") }
	kv.mu.Unlock()
	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	requireConflict(t, err)
	kv.mu.Lock()
	require.Nil(t, kv.hook, "the teardown never parked the record")
	kv.mu.Unlock()

	_, after, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	claim := teardownClaim{}
	require.NoError(t, json.Unmarshal(mustFields(t, after)[credentialTeardownClaimField], &claim))
	assert.Empty(t, claim.Token, "the finished teardown still holds the claim")
	assert.Empty(t, claim.Superseded, "the stopped claimer's report was lost")

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	assert.True(t, errors.IsNotFound(err), "the record outlived every revoke: %v", err)
}

// retireStormStore, once a teardown parks, lands one queued superseded
// claimer's report right before each compare-and-swap of the record, so
// the parking and every retry of the finished teardown's own report lose to
// a concurrent retirement until the queue is empty.
type retireStormStore struct {
	*dsGuardedStore
	mu     sync.Mutex
	armed  bool
	nested bool
	queue  []string
	retire func(token string)
	// onArm, when set, runs once as the teardown parks the record: a caller
	// that gives up mid-teardown.
	onArm func()
}

func (s *retireStormStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	s.mu.Lock()
	var onArm func()
	if !s.armed && !s.nested && parksATeardown(next) {
		s.armed = true
		onArm, s.onArm = s.onArm, nil
	}
	var token string
	if s.armed && !s.nested && len(s.queue) > 0 {
		token, s.queue = s.queue[0], s.queue[1:]
		s.nested = true
	}
	s.mu.Unlock()
	if onArm != nil {
		onArm()
	}
	if token != "" {
		s.retire(token)
		s.mu.Lock()
		s.nested = false
		s.mu.Unlock()
	}
	return s.dsGuardedStore.CompareAndSwap(ctx, key, expected, next)
}

// TestDynamicSecrets_RetirementStormLeavesNoFinishedClaimer: a teardown
// that took a lapsed claim over destroys the material and parks the record
// while its superseded claimers report one after another, each landing
// right before the teardown's next swap: more lost swaps than a fixed retry
// count allows. The finished teardown still gives up its claim, so the retry
// deletes the record and revokes the lease at once instead of taking the
// finished teardown over as one more superseded claimer, for another
// quarantine.
func TestDynamicSecrets_RetirementStormLeavesNoFinishedClaimer(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	superseded := []string{"s1", "s2", "s3", "s4", "s5"}
	kv := &retireStormStore{
		dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()},
		queue:          append(slices.Clone(superseded), "stopped"),
	}
	f := newMaterialFixtureOver(t, kv)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID
	kv.retire = func(token string) { f.svc.retireCredentialTeardown(ctx, id, token) }

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &fields))
	lapsed, err := json.Marshal(teardownClaim{
		Token:        "stopped",
		Until:        time.Now().Add(-credentialTeardownClaimSkew - time.Second),
		Superseded:   superseded,
		SupersededAt: time.Now().Add(-mintCleanupSupersededQuarantine - time.Second),
	})
	require.NoError(t, err)
	fields[credentialTeardownClaimField] = lapsed
	stale, err := json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(ctx, CredentialPrefix+id, stale))

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	requireConflict(t, err)
	kv.mu.Lock()
	require.True(t, kv.armed, "the teardown never parked the record")
	require.Empty(t, kv.queue, "not every superseded claimer reported during the parking")
	kv.mu.Unlock()

	_, after, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	claim := teardownClaim{}
	require.NoError(t, json.Unmarshal(mustFields(t, after)[credentialTeardownClaimField], &claim))
	assert.Empty(t, claim.Token, "the finished teardown still holds the claim")
	assert.Empty(t, claim.Superseded, "a superseded claimer's report was lost")

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	assert.True(t, errors.IsNotFound(err), "the record outlived every revoke: %v", err)
}

// TestDynamicSecrets_TeardownRetiresAfterTheCallerCancels: the caller of a
// revoke gives up as the teardown parks the record, after the material is
// destroyed, while a superseded claimer's report makes the parking lose its
// swap. The teardown still gives up its claim on a context of its own, so
// the next revoke deletes the record at once instead of waiting out a
// quarantine behind a claimer that already returned.
func TestDynamicSecrets_TeardownRetiresAfterTheCallerCancels(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	superseded := []string{"s1"}
	kv := &retireStormStore{
		dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()},
		queue:          append(slices.Clone(superseded), "stopped"),
	}
	f := newMaterialFixtureOver(t, kv)
	resp := f.generate(t, ctx, time.Hour)
	id := resp.Credential.CredentialID
	kv.retire = func(token string) { f.svc.retireCredentialTeardown(ctx, id, token) }
	callerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	kv.onArm = cancel

	_, raw, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &fields))
	lapsed, err := json.Marshal(teardownClaim{
		Token:        "stopped",
		Until:        time.Now().Add(-credentialTeardownClaimSkew - time.Second),
		Superseded:   superseded,
		SupersededAt: time.Now().Add(-mintCleanupSupersededQuarantine - time.Second),
	})
	require.NoError(t, err)
	fields[credentialTeardownClaimField] = lapsed
	stale, err := json.Marshal(fields)
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(ctx, CredentialPrefix+id, stale))

	_, err = f.svc.RevokeLease(callerCtx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.Error(t, err)
	require.Error(t, callerCtx.Err(), "the caller never gave up during the teardown")
	kv.mu.Lock()
	require.True(t, kv.armed, "the teardown never parked the record")
	kv.mu.Unlock()

	_, after, err := f.svc.loadCredentialRaw(ctx, id)
	require.NoError(t, err)
	claim := teardownClaim{}
	require.NoError(t, json.Unmarshal(mustFields(t, after)[credentialTeardownClaimField], &claim))
	assert.Empty(t, claim.Token, "the teardown whose caller gave up still holds the claim")

	_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	_, err = f.kv.Get(ctx, CredentialPrefix+id)
	assert.True(t, errors.IsNotFound(err), "the record outlived every revoke: %v", err)
}

func mustFields(t *testing.T, record []byte) map[string]json.RawMessage {
	t.Helper()
	fields := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(record, &fields))
	return fields
}

type credentialPutHookStore struct {
	*dsGuardedStore
	mu   sync.Mutex
	hook func(credentialID string)
}

func (s *credentialPutHookStore) Put(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	hook := s.hook
	id, isRecord := strings.CutPrefix(key, CredentialPrefix)
	if isRecord && hook != nil {
		s.hook = nil
	}
	s.mu.Unlock()
	if isRecord && hook != nil {
		hook(id)
	}
	return s.dsGuardedStore.Put(ctx, key, value)
}

// TestDynamicSecrets_TeardownOfAPendingIssuanceFailsTheIssuer: the lease is
// revoked after it is created but before the issuer writes the credential
// record. The teardown claims the pending issuance record before it deletes
// the material, so the issuer cannot complete: it fails, and no credential
// whose material is gone is returned.
func TestDynamicSecrets_TeardownOfAPendingIssuanceFailsTheIssuer(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	kv := &credentialPutHookStore{dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()}}
	f := newMaterialFixtureOver(t, kv)

	var minted string
	kv.hook = func(id string) {
		minted = id
		require.True(t, f.stores.has("", credstore.ReferenceName(id)), "the material is minted before the record")
		leases, err := f.leases.ListLeases(ctx, "credentials/app-token/"+id)
		require.NoError(t, err)
		require.Len(t, leases, 1)
		_, err = f.svc.RevokeLease(ctx, &RevokeLeaseRequest{LeaseID: leases[0].LeaseID})
		require.NoError(t, err, "the teardown of a pending issuance")
		require.False(t, f.stores.has("", credstore.ReferenceName(id)), "the teardown destroyed the material")

		raw, err := f.kv.Get(ctx, MintCleanupPrefix+id)
		require.NoError(t, err)
		task := &mintCleanup{}
		require.NoError(t, json.Unmarshal(raw, task))
		assert.False(t, task.Pending, "the teardown left the issuance pending")
		assert.True(t, task.Cancelled, "the teardown did not claim the issuance")
	}

	resp, err := f.svc.GenerateCredential(ctx, &GenerateCredentialRequest{RoleName: "app-token", TTL: time.Hour})
	require.Error(t, err, "the issuer reported success for a credential whose material is gone")
	assert.Nil(t, resp)
	require.NotEmpty(t, minted, "the hook never ran")
	record, err := f.svc.loadCredential(ctx, minted)
	require.NoError(t, err)
	assert.Nil(t, record, "the failed issuance left its credential record")
}

// TestDynamicSecrets_TeardownLosesAPendingIssuanceItDidNotClaim: an
// issuance record that changed between the teardown's read and its claim is
// a retryable conflict, never a delete by name.
func TestDynamicSecrets_TeardownLosesAPendingIssuanceItDidNotClaim(t *testing.T) {
	ctx := tenantctx.WithSystem(context.Background())
	kv := &credentialReadHookStore{dsGuardedStore: &dsGuardedStore{Store: kvstore.NewMemory()}}
	f := newMaterialFixtureOver(t, kv)
	id, key, raw, err := f.svc.reserveMint(ctx, credstore.GeneratorType)
	require.NoError(t, err)

	kv.mu.Lock()
	kv.hookKey = key
	kv.hook = func() { require.NoError(t, f.svc.completeIssuance(ctx, key, raw)) }
	kv.mu.Unlock()
	claimed, err := f.svc.claimPendingIssuance(ctx, id)
	requireConflict(t, err)
	assert.False(t, claimed)

	claimed, err = f.svc.claimPendingIssuance(ctx, id)
	require.NoError(t, err, "a completed and dropped issuance record")
	assert.False(t, claimed)
}

// TestDynamicSecrets_ExpiryTearsDownALegacyTenantLease: a tenant lease
// issued before the tenant field was written has none, and the expiry hook
// tears it down in the namespace it was found in. A lease whose field names
// another tenant is still refused, and its material is left alone.
func TestDynamicSecrets_ExpiryTearsDownALegacyTenantLease(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "tenant-a")
	f := newMaterialFixture(t)
	resp := f.generate(t, ctx, time.Hour)
	name := credstore.ReferenceName(resp.Credential.CredentialID)
	require.True(t, f.stores.has("tenant-a", name))
	require.Equal(t, "tenant-a", resp.Lease.Metadata[leaseMetaTenantID])

	foreign := *resp.Lease
	foreign.Metadata = map[string]string{}
	for k, v := range resp.Lease.Metadata {
		foreign.Metadata[k] = v
	}
	foreign.Metadata[leaseMetaTenantID] = "tenant-b"
	var cross *tenantctx.CrossTenantError
	require.ErrorAs(t, f.svc.destroyExpiredCredential(ctx, &foreign), &cross)
	require.True(t, f.stores.has("tenant-a", name), "a lease naming another tenant was torn down")

	legacy := foreign
	legacy.Metadata = map[string]string{}
	for k, v := range resp.Lease.Metadata {
		if k != leaseMetaTenantID {
			legacy.Metadata[k] = v
		}
	}
	require.NoError(t, f.svc.destroyExpiredCredential(ctx, &legacy), "a legacy tenant lease is refused")
	assert.False(t, f.stores.has("tenant-a", name), "a legacy tenant lease's material was not torn down")
}

func requireConflict(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	var qb *errors.QBError
	require.True(t, stderrors.As(err, &qb), "want a QBError, got %v", err)
	assert.Equal(t, errors.ErrConflict, qb.Code, "want a retryable conflict, got %v", err)
}
