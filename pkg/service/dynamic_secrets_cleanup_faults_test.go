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

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// cleanupFaultFixture is a material fixture over a fault-injecting store,
// with one minted credential and its cleanup record seeded in the system
// namespace.
type cleanupFaultFixture struct {
	*materialFixture
	fault *faultDSStore
	bg    context.Context
}

func newCleanupFaultFixture(t *testing.T) *cleanupFaultFixture {
	t.Helper()
	fault := newFaultDSStore()
	return &cleanupFaultFixture{
		materialFixture: newMaterialFixtureOver(t, fault),
		fault:           fault,
		bg:              tenantctx.WithSystem(context.Background()),
	}
}

// seed stores material under id and writes task as its cleanup record,
// returning the record's bytes.
func (f *cleanupFaultFixture) seed(t *testing.T, id string, task *mintCleanup) []byte {
	t.Helper()
	st, err := f.stores.storeFor(f.bg)
	require.NoError(t, err)
	require.NoError(t, st.Put(f.bg, credstore.ReferenceName(id), []byte("v")))
	if task.GeneratorType == "" {
		task.GeneratorType = credstore.GeneratorType
	}
	task.Credential = &credentials.Credential{CredentialID: id}
	raw, err := json.Marshal(task)
	require.NoError(t, err)
	require.NoError(t, f.fault.inner.Put(f.bg, MintCleanupPrefix+id, raw))
	return raw
}

// record reads the cleanup record of id, or nil when it is gone.
func (f *cleanupFaultFixture) record(t *testing.T, id string) *mintCleanup {
	t.Helper()
	raw, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+id)
	if err != nil {
		return nil
	}
	task := &mintCleanup{}
	require.NoError(t, json.Unmarshal(raw, task))
	return task
}

// failCleanupWritesFrom fails every write to a cleanup record from the n-th
// one on (1-based); earlier writes land.
func (f *cleanupFaultFixture) failCleanupWritesFrom(n int32, err error) {
	var writes atomic.Int32
	f.fault.putErr = func(key string) error {
		if !strings.HasPrefix(key, MintCleanupPrefix) {
			return nil
		}
		if writes.Add(1) >= n {
			return err
		}
		return nil
	}
}

func (f *cleanupFaultFixture) hasMaterial(id string) bool {
	return f.stores.has("", credstore.ReferenceName(id))
}

// A record the scan cannot decode, or one with no credential, is skipped:
// nothing is settled and the record stays for an operator.
func TestRetryMintCleanups_SkipsAnUndecodableRecord(t *testing.T) {
	f := newCleanupFaultFixture(t)
	require.NoError(t, f.fault.inner.Put(f.bg, MintCleanupPrefix+"garbled", []byte("{not json")))
	noCred, err := json.Marshal(&mintCleanup{GeneratorType: credstore.GeneratorType})
	require.NoError(t, err)
	require.NoError(t, f.fault.inner.Put(f.bg, MintCleanupPrefix+"nocred", noCred))

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Zero(t, settled)
	for _, key := range []string{"garbled", "nocred"} {
		_, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+key)
		require.NoError(t, err, "record %s was removed", key)
	}
}

// A scan the store fails is an error, never a pass that found nothing.
func TestRetryMintCleanups_ScanFailureIsAnError(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{})
	f.fault.scanErr = errors.New("scan unavailable")

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "scan unavailable")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
}

// A record naming a generator this node does not have revokes nothing and
// is kept.
func TestRetryMintCleanups_UnknownGeneratorKeepsTheRecord(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{GeneratorType: "no-such-generator"})

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "cred-1")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	require.NotNil(t, f.record(t, "cred-1"))
}

// A claim the store fails revokes nothing: the material and the record stay
// as the scan read them.
func TestRetryMintCleanups_FailedClaimRevokesNothing(t *testing.T) {
	f := newCleanupFaultFixture(t)
	raw := f.seed(t, "cred-1", &mintCleanup{})
	f.failCleanupWritesFrom(1, errors.New("write unavailable"))

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "write unavailable")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"), "a pass that never owned the record revoked it")
	got, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+"cred-1")
	require.NoError(t, err)
	require.Equal(t, raw, got)
}

// A record another pass owns, its ownership still live, is left to it.
func TestRetryMintCleanups_LiveOwnerIsLeftAlone(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{ReclaimingAt: time.Now().UTC(), ReclaimToken: "other"})

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	require.Equal(t, "other", f.record(t, "cred-1").ReclaimToken)
}

// A revoke the credential store fails hands the record back as the scan
// read it, so the next pass may claim it at once.
func TestRetryMintCleanups_FailedRevokeHandsTheRecordBack(t *testing.T) {
	f := newCleanupFaultFixture(t)
	raw := f.seed(t, "cred-1", &mintCleanup{})
	f.stores.mu.Lock()
	f.stores.failNextD = 1
	f.stores.mu.Unlock()

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "revoke minted credential")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	got, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+"cred-1")
	require.NoError(t, err)
	require.Equal(t, raw, got, "the failed pass kept its ownership")

	// The next pass claims it and settles it.
	settled, err = f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.False(t, f.hasMaterial("cred-1"))
	require.Nil(t, f.record(t, "cred-1"))
}

// A settle the store fails after the revoke is an error, and the record is
// handed back, never deleted.
func TestRetryMintCleanups_FailedSettleKeepsTheRecord(t *testing.T) {
	f := newCleanupFaultFixture(t)
	raw := f.seed(t, "cred-1", &mintCleanup{})
	// Write 1 is the claim, 2 the settle; the release lands.
	var writes atomic.Int32
	f.fault.putErr = func(key string) error {
		if strings.HasPrefix(key, MintCleanupPrefix) && writes.Add(1) == 2 {
			return errors.New("settle unavailable")
		}
		return nil
	}

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "settle unavailable")
	require.Zero(t, settled)
	require.False(t, f.hasMaterial("cred-1"), "the revoke did not run")
	got, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+"cred-1")
	require.NoError(t, err)
	require.Equal(t, raw, got, "the record was not handed back")
}

// When the settle, the hand-back and the report that the revoke returned
// all fail, the claim is left to lapse: a pass while it is live leaves the
// record alone.
func TestRetryMintCleanups_FailedHandBackLeavesTheOwnershipToLapse(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{})
	f.failCleanupWritesFrom(2, errors.New("write unavailable"))

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "write unavailable")
	require.Zero(t, settled)
	task := f.record(t, "cred-1")
	require.NotNil(t, task)
	require.NotEmpty(t, task.ReclaimToken, "the claim was not left to lapse")
	require.False(t, task.Settled)

	// A pass while the ownership is live leaves the record alone.
	f.fault.putErr = nil
	settled, err = f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Zero(t, settled)
	require.NotNil(t, f.record(t, "cred-1"))
}

// A settled record is deleted by the next pass, unless the delete fails, which
// is an error that keeps it.
func TestRetryMintCleanups_SettledRecordIsDeleted(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{Settled: true})
	f.fault.deleteErr = errors.New("delete unavailable")

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "delete unavailable")
	require.Zero(t, settled)
	require.NotNil(t, f.record(t, "cred-1"))

	f.fault.deleteErr = nil
	settled, err = f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.Nil(t, f.record(t, "cred-1"))
	require.True(t, f.hasMaterial("cred-1"), "a settled record's pass revoked again")
}

// A completed record is left for its issuer within twice the grace, and
// dropped once past it without revoking the material its lease governs.
func TestRetryMintCleanups_CompletedRecordIsDroppedPastTheGrace(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{Completed: true, ReservedAt: time.Now().UTC()})

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Zero(t, settled)
	require.NotNil(t, f.record(t, "cred-1"))

	f.svc.pendingMintGrace = 0
	settled, err = f.svc.RetryMintCleanups(f.bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.Nil(t, f.record(t, "cred-1"))
	require.True(t, f.hasMaterial("cred-1"), "a completed issuance's material was revoked")
}

// A pending record past the grace whose credential record cannot be read is
// an error: the issuance is neither completed nor cancelled.
func TestRetryMintCleanups_PendingRecordUnreadableCredentialIsAnError(t *testing.T) {
	f := newCleanupFaultFixture(t)
	raw := f.seed(t, "cred-1", &mintCleanup{Pending: true, ReservedAt: time.Now().UTC().Add(-time.Hour)})
	f.svc.pendingMintGrace = 0
	f.fault.getErr = errors.New("read unavailable")

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "read unavailable")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	got, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+"cred-1")
	require.NoError(t, err)
	require.Equal(t, raw, got)
}

// A pending record past the grace whose claim the store fails revokes
// nothing.
func TestRetryMintCleanups_PendingRecordFailedClaimRevokesNothing(t *testing.T) {
	f := newCleanupFaultFixture(t)
	raw := f.seed(t, "cred-1", &mintCleanup{Pending: true, ReservedAt: time.Now().UTC().Add(-time.Hour)})
	f.svc.pendingMintGrace = 0
	f.failCleanupWritesFrom(1, errors.New("write unavailable"))

	settled, err := f.svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "write unavailable")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	got, err := f.fault.inner.Get(f.bg, MintCleanupPrefix+"cred-1")
	require.NoError(t, err)
	require.Equal(t, raw, got)
}

// cleanupRecords returns the cleanup records left in the system namespace.
func (f *cleanupFaultFixture) cleanupRecords(t *testing.T) []*mintCleanup {
	t.Helper()
	var out []*mintCleanup
	require.NoError(t, f.fault.inner.Scan(f.bg, MintCleanupPrefix, func(_ string, value []byte) error {
		task := &mintCleanup{}
		require.NoError(t, json.Unmarshal(value, task))
		out = append(out, task)
		return nil
	}))
	return out
}

// A role the store cannot read is an error, and nothing is minted.
func TestDynamicSecrets_GenerateRoleReadFailureMintsNothing(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.fault.getErr = errors.New("read unavailable")

	_, err := f.svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.ErrorContains(t, err, "read unavailable")
	f.stores.mu.Lock()
	defer f.stores.mu.Unlock()
	require.Empty(t, f.stores.data[""])
}

// A role record that does not decode is refused, never read as no role.
func TestDynamicSecrets_GenerateUndecodableRoleIsRefused(t *testing.T) {
	f := newCleanupFaultFixture(t)
	require.NoError(t, f.fault.inner.Put(f.bg, RolePrefix+"app-token", []byte("{not json")))

	_, err := f.svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err)
	require.False(t, quicbaasErrors.IsNotFound(err), "an undecodable role read as no role: %v", err)
	f.stores.mu.Lock()
	defer f.stores.mu.Unlock()
	require.Empty(t, f.stores.data[""])
}

// An issuance whose record cannot be reserved mints nothing.
func TestDynamicSecrets_GenerateReserveFailureMintsNothing(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.fault.failWritesUnder(MintCleanupPrefix, errors.New("write unavailable"))

	_, err := f.svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.ErrorContains(t, err, "write unavailable")
	f.stores.mu.Lock()
	defer f.stores.mu.Unlock()
	require.Empty(t, f.stores.data[""])
	require.Empty(t, f.cleanupRecords(t))
}

// A failed mint whose record cannot be cancelled leaves it pending, for the
// cleanup to claim.
func TestDynamicSecrets_FailedMintUncancelledRecordStaysPending(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.stores.mu.Lock()
	f.stores.putErr = errors.New("mint unavailable")
	f.stores.mu.Unlock()
	f.failCleanupWritesFrom(2, errors.New("write unavailable"))

	_, err := f.svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.ErrorContains(t, err, "mint unavailable")
	records := f.cleanupRecords(t)
	require.Len(t, records, 1)
	require.True(t, records[0].Pending)
	require.False(t, records[0].Cancelled)
}

// A failed mint whose revoke fails keeps its cancelled record, so the
// cleanup revokes a late write.
func TestDynamicSecrets_FailedMintUnrevokedKeepsItsCancelledRecord(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.stores.mu.Lock()
	f.stores.putErr = errors.New("mint unavailable")
	f.stores.failNextD = 1
	f.stores.mu.Unlock()

	_, err := f.svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.ErrorContains(t, err, "mint unavailable")
	records := f.cleanupRecords(t)
	require.Len(t, records, 1)
	require.True(t, records[0].Cancelled)
	require.False(t, records[0].Pending)
}

// With no pending grace the issuer's mint runs on the caller's context and
// the issuance completes.
func TestDynamicSecrets_GenerateWithNoPendingGrace(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.svc.pendingMintGrace = 0

	resp := f.generate(t, f.bg, time.Hour)
	require.True(t, f.hasMaterial(resp.Credential.CredentialID))
}

// noCASStore offers only the plain KVStore methods: no compare-and-swap,
// guarded create or guarded delete.
type noCASStore struct {
	interfaces.KVStore
}

// overNoCAS builds a handler over a store without compare-and-swap, its
// lease manager over the fixture's own store.
func (f *cleanupFaultFixture) overNoCAS(t *testing.T) *dynamicSecretsHandler {
	t.Helper()
	svc, err := NewDynamicSecretsHandler(f.bg, &DynamicSecretsConfig{
		Store:             noCASStore{KVStore: f.fault.inner},
		LeaseManager:      f.leases,
		GeneratorRegistry: f.svc.generatorReg,
		Logger:            &materialLogger{log: f.log},
	})
	require.NoError(t, err)
	return svc
}

// A cleanup pass over a store without compare-and-swap cannot own a record,
// so it revokes nothing and the record stays.
func TestRetryMintCleanups_StoreWithoutCompareAndSwapIsRefused(t *testing.T) {
	f := newCleanupFaultFixture(t)
	f.seed(t, "cred-1", &mintCleanup{})

	// The boot pass of the handler fails, and the handler still starts.
	svc := f.overNoCAS(t)
	settled, err := svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "compare-and-swap")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"))
	require.NotNil(t, f.record(t, "cred-1"))
}

// A lease revoke over a store without compare-and-swap cannot claim the
// teardown: it is refused, and the material and its credential record stay.
func TestDynamicSecrets_RevokeOverAStoreWithoutCompareAndSwapIsRefused(t *testing.T) {
	f := newCleanupFaultFixture(t)
	resp := f.generate(t, f.bg, time.Hour)
	id := resp.Credential.CredentialID

	svc := f.overNoCAS(t)
	_, err := svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.ErrorContains(t, err, "compare-and-swap")
	require.True(t, f.hasMaterial(id))
	record, err := f.svc.loadCredential(f.bg, id)
	require.NoError(t, err)
	require.NotNil(t, record)
}

// An issuance over a store without a guarded operation its teardown needs
// (compare-and-swap, or compare-and-delete on its own) is refused before it
// mints anything: the generator is never called, no material is written and
// no issuance record is reserved (findings 7 and 8 of #3126).
func TestDynamicSecrets_GenerateOverAStoreWithoutGuardedCreateMintsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		store func(t *testing.T, f *cleanupFaultFixture) interfaces.KVStore
		want  string
	}{
		"no compare-and-swap": {
			store: func(_ *testing.T, f *cleanupFaultFixture) interfaces.KVStore {
				return noCASStore{KVStore: f.fault.inner}
			},
			want: "compare-and-swap",
		},
		"no compare-and-delete": {store: newNoCADStore, want: "compare-and-delete"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFaultFixture(t)
			svc, generates := f.overStore(t, c.store(t, f))
			f.stores.mu.Lock()
			puts := f.stores.puts
			f.stores.mu.Unlock()

			_, err := svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
			require.ErrorContains(t, err, c.want)
			require.Zero(t, generates.Load(), "the generator was called")
			require.Empty(t, f.cleanupRecords(t), "an issuance record was reserved")
			f.stores.mu.Lock()
			defer f.stores.mu.Unlock()
			require.Equal(t, puts, f.stores.puts, "material was written")
			require.Empty(t, f.stores.data[""])
		})
	}

	// The same handler over the guarded store mints, and every counter above
	// sees it: the refusals are the guard's, not counters blind to a mint.
	f := newCleanupFaultFixture(t)
	svc, generates := f.overStore(t, f.fault.inner)
	f.stores.mu.Lock()
	puts := f.stores.puts
	f.stores.mu.Unlock()
	resp, err := svc.GenerateCredential(f.bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.NoError(t, err)
	require.Equal(t, int32(1), generates.Load(), "the generator call was not counted")
	require.True(t, f.hasMaterial(resp.Credential.CredentialID), "the mint was not seen in the material store")
	f.stores.mu.Lock()
	defer f.stores.mu.Unlock()
	require.Equal(t, puts+1, f.stores.puts, "the material write was not counted")
	require.NotEmpty(t, f.stores.data[""])
}

// A lease revoke, or a cleanup pass, over a store with compare-and-swap but
// no compare-and-delete is refused before it claims or destroys anything:
// the material and its record stay, the record unclaimed (finding 7 of
// #3126).
func TestDynamicSecrets_TeardownOverAStoreWithoutCompareAndDeleteIsRefused(t *testing.T) {
	f := newCleanupFaultFixture(t)
	resp := f.generate(t, f.bg, time.Hour)
	id := resp.Credential.CredentialID
	svc, _ := f.overStore(t, newNoCADStore(t, f))

	_, err := svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.ErrorContains(t, err, "compare-and-delete")
	require.True(t, f.hasMaterial(id), "the refused revoke destroyed the material")
	_, raw, err := f.svc.loadCredentialRaw(f.bg, id)
	require.NoError(t, err)
	require.NotContains(t, string(raw), credentialTeardownClaimField, "the refused revoke claimed the record")

	f.seed(t, "cred-1", &mintCleanup{})
	settled, err := svc.RetryMintCleanups(f.bg)
	require.ErrorContains(t, err, "compare-and-delete")
	require.Zero(t, settled)
	require.True(t, f.hasMaterial("cred-1"), "the refused cleanup pass destroyed the material")
	require.NotNil(t, f.record(t, "cred-1"))
}

// noCADStore offers compare-and-swap but no compare-and-delete.
type noCADStore struct {
	interfaces.KVStore
	cas issuanceSwapper
}

func (s noCADStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return s.cas.CompareAndSwap(ctx, key, expected, next)
}

func newNoCADStore(t *testing.T, f *cleanupFaultFixture) interfaces.KVStore {
	t.Helper()
	cas, ok := f.fault.inner.(issuanceSwapper)
	require.True(t, ok, "the fixture's store offers compare-and-swap")
	return noCADStore{KVStore: f.fault.inner, cas: cas}
}

// countingGenerator counts the Generate calls of the generator it wraps.
type countingGenerator struct {
	credentials.CredentialGenerator
	credentials.MaterialKeeper
	generates *atomic.Int32
}

func (g countingGenerator) Generate(ctx context.Context, role *credentials.Role) (*credentials.Credential, error) {
	g.generates.Add(1)
	return g.CredentialGenerator.Generate(ctx, role)
}

// overStore builds a handler over store, its lease manager over the
// fixture's own store, with the fixture's generator counting its mints.
func (f *cleanupFaultFixture) overStore(t *testing.T, store interfaces.KVStore) (*dynamicSecretsHandler, *atomic.Int32) {
	t.Helper()
	gen, err := f.svc.generatorReg.Get(credstore.GeneratorType)
	require.NoError(t, err)
	keeper, ok := gen.(credentials.MaterialKeeper)
	require.True(t, ok)
	generates := &atomic.Int32{}
	registry := credentials.NewGeneratorRegistry()
	require.NoError(t, registry.Register(countingGenerator{CredentialGenerator: gen, MaterialKeeper: keeper, generates: generates}))
	svc, err := NewDynamicSecretsHandler(f.bg, &DynamicSecretsConfig{
		Store:             store,
		LeaseManager:      f.leases,
		GeneratorRegistry: registry,
		Logger:            &materialLogger{log: f.log},
	})
	require.NoError(t, err)
	return svc, generates
}

// A revoke that finds the credential record undecodable is refused: the
// teardown never acts on a record it cannot read.
func TestDynamicSecrets_RevokeOfAnUndecodableCredentialRecordIsRefused(t *testing.T) {
	f := newCleanupFaultFixture(t)
	resp := f.generate(t, f.bg, time.Hour)
	id := resp.Credential.CredentialID
	require.NoError(t, f.fault.inner.Put(f.bg, CredentialPrefix+id, []byte("{not json")))

	_, err := f.svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.Error(t, err)
	require.True(t, f.hasMaterial(id))
}

// A revoke whose teardown claim the store fails is an error that leaves the
// material and its credential record.
func TestDynamicSecrets_RevokeWithAFailedTeardownClaimKeepsTheCredential(t *testing.T) {
	f := newCleanupFaultFixture(t)
	resp := f.generate(t, f.bg, time.Hour)
	id := resp.Credential.CredentialID
	f.fault.failWritesUnder(CredentialPrefix, errors.New("write unavailable"))

	_, err := f.svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.ErrorContains(t, err, "write unavailable")
	require.True(t, f.hasMaterial(id))
	f.fault.putErr = nil
	record, err := f.svc.loadCredential(f.bg, id)
	require.NoError(t, err)
	require.NotNil(t, record)
}

// A revoke whose generator fails hands the teardown claim back, so a retry
// claims it at once and completes.
func TestDynamicSecrets_FailedRevokeHandsTheTeardownClaimBack(t *testing.T) {
	f := newCleanupFaultFixture(t)
	resp := f.generate(t, f.bg, time.Hour)
	id := resp.Credential.CredentialID
	before, err := f.fault.inner.Get(f.bg, CredentialPrefix+id)
	require.NoError(t, err)
	f.stores.mu.Lock()
	f.stores.failNextD = 1
	f.stores.mu.Unlock()

	_, err = f.svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.Error(t, err)
	require.True(t, f.hasMaterial(id))
	after, err := f.fault.inner.Get(f.bg, CredentialPrefix+id)
	require.NoError(t, err)
	require.Equal(t, before, after, "the failed teardown kept its claim")

	_, err = f.svc.RevokeLease(f.bg, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	require.False(t, f.hasMaterial(id))
}
