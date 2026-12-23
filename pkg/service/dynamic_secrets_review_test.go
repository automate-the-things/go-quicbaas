package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	quicbaasErrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// secondNode builds another dynamic-secrets handler over the same durable
// store and generators as f: a second node of the cluster, or this node
// after a restart.
func (f *materialFixture) secondNode(t *testing.T) *dynamicSecretsHandler {
	t.Helper()
	return f.secondNodeOver(t, f.kv)
}

func (f *materialFixture) secondNodeOver(t *testing.T, kv interfaces.KVStore) *dynamicSecretsHandler {
	t.Helper()
	leaseMgr, err := lease.NewManager(&lease.ManagerConfig{Store: kv, Logger: &materialLogger{log: f.log}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = leaseMgr.Close() })
	svc, err := NewDynamicSecretsHandler(tenantctx.WithSystem(context.Background()), &DynamicSecretsConfig{
		Store:             kv,
		LeaseManager:      leaseMgr,
		GeneratorRegistry: f.svc.generatorReg,
		Logger:            &materialLogger{log: f.log},
	})
	require.NoError(t, err)
	return svc
}

// A caller known only by its authenticated identity gets its own tenant's
// role, and its material, lease and credential record all land in that
// tenant, so expiry finds the material where it was written.
func TestDynamicSecrets_IdentityOnlyCallerIsScopedToItsTenant(t *testing.T) {
	routed := newTenantRoutedDSStore()
	f := newMaterialFixtureOver(t, routed)
	bg := context.Background()
	caller := qrdbsdk.WithIdentity(bg, &qrdbsdk.Identity{Subject: "app", TenantID: "tenant-a"})

	_, err := f.svc.CreateRole(caller, &CreateCredentialRoleRequest{
		Name:          "tenant-only",
		GeneratorType: credstore.GeneratorType,
		DefaultTTL:    time.Minute,
		MaxTTL:        time.Hour,
	})
	require.NoError(t, err)

	resp, err := f.svc.GenerateCredential(caller, &GenerateCredentialRequest{RoleName: "tenant-only", TTL: time.Second})
	require.NoError(t, err, "the identity's tenant role was not found")
	name := credstore.ReferenceName(resp.Credential.CredentialID)
	require.True(t, f.stores.has("tenant-a", name), "material was not written in the identity's tenant")
	require.False(t, f.stores.has("", name))
	require.Equal(t, "tenant-a", resp.Lease.Metadata[leaseMetaTenantID])

	tenantA := tenantctx.WithTenant(bg, "tenant-a")
	_, err = f.leases.Validate(tenantA, resp.LeaseID)
	require.NoError(t, err, "the lease is not in the identity's tenant")
	_, err = f.leases.Validate(tenantctx.WithSystem(bg), resp.LeaseID)
	require.Error(t, err, "the lease landed in the system namespace")

	require.NoError(t, f.svc.ValidateCredentialLease(caller, resp.Credential.CredentialID))

	waitExpired(t, resp.Lease)
	n, _, err := f.leases.ReapExpired(tenantA)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, f.stores.has("tenant-a", name), "expiry did not find the material")
}

// A call with no tenant at all, neither bound nor carried by an identity, is
// refused at every public entry point, so it never reaches the system-scoped
// roles and leases; a caller that binds system scope explicitly reaches them.
func TestDynamicSecrets_UnboundCallerIsRefused(t *testing.T) {
	f := newMaterialFixtureOver(t, newTenantRoutedDSStore())
	unbound := context.Background()
	var missing *tenantctx.MissingTenantError

	_, err := f.svc.CreateRole(unbound, &CreateCredentialRoleRequest{
		Name: "unbound", GeneratorType: credstore.GeneratorType, DefaultTTL: time.Minute, MaxTTL: time.Hour,
	})
	require.ErrorAs(t, err, &missing, "CreateRole accepted a call with no tenant")
	_, err = f.svc.ListRoles(unbound, &ListCredentialRolesRequest{})
	require.ErrorAs(t, err, &missing, "ListRoles accepted a call with no tenant")
	_, err = f.svc.ListLeases(unbound, &ListLeasesRequest{})
	require.ErrorAs(t, err, &missing, "ListLeases accepted a call with no tenant")
	_, err = f.svc.GetRole(unbound, &GetCredentialRoleRequest{Name: "unbound"})
	require.ErrorAs(t, err, &missing, "GetRole accepted a call with no tenant")
	require.ErrorAs(t, f.svc.ValidateCredentialLease(unbound, "0123456789abcdef0123456789abcdef"), &missing,
		"ValidateCredentialLease accepted a call with no tenant")
	_, err = f.svc.DeleteRole(unbound, &DeleteCredentialRoleRequest{Name: "unbound"})
	require.ErrorAs(t, err, &missing, "DeleteRole accepted a call with no tenant")
	_, err = f.svc.GenerateCredential(unbound, &GenerateCredentialRequest{RoleName: "unbound", TTL: time.Minute})
	require.ErrorAs(t, err, &missing, "GenerateCredential accepted a call with no tenant")
	_, err = f.svc.RenewLease(unbound, &RenewLeaseRequest{LeaseID: "lease_unbound", Increment: time.Minute})
	require.ErrorAs(t, err, &missing, "RenewLease accepted a call with no tenant")
	_, err = f.svc.RevokeLease(unbound, &RevokeLeaseRequest{LeaseID: "lease_unbound"})
	require.ErrorAs(t, err, &missing, "RevokeLease accepted a call with no tenant")

	system := tenantctx.WithSystem(context.Background())
	_, err = f.svc.CreateRole(system, &CreateCredentialRoleRequest{
		Name: "system-role", GeneratorType: credstore.GeneratorType, DefaultTTL: time.Minute, MaxTTL: time.Hour,
	})
	require.NoError(t, err)
	roles, err := f.svc.ListRoles(system, &ListCredentialRolesRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, roles.Roles, "an explicit system caller did not see the system role")
}

// stallingLeaseKV blocks the first lease write until released: the process
// is taken to have stopped between the mint and the lease.
type stallingLeaseKV struct {
	interfaces.KVStore
	once    sync.Once
	stalled chan struct{}
	release chan struct{}
}

func (k *stallingLeaseKV) stall(key string) error {
	if !strings.HasPrefix(key, lease.LeasePrefix) {
		return nil
	}
	stalled := false
	k.once.Do(func() { stalled = true })
	if !stalled {
		return nil
	}
	close(k.stalled)
	<-k.release
	return errors.New("process stopped")
}

func (k *stallingLeaseKV) Put(ctx context.Context, key string, value []byte) error {
	if err := k.stall(key); err != nil {
		return err
	}
	return k.KVStore.Put(ctx, key, value)
}

func (k *stallingLeaseKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if err := k.stall(key); err != nil {
		return false, err
	}
	return k.KVStore.(interface {
		CompareAndSwap(context.Context, string, []byte, []byte) (bool, error)
	}).CompareAndSwap(ctx, key, expected, next)
}

func (k *stallingLeaseKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.KVStore.(roleCreator).PutIfAbsent(ctx, key, value)
}

func (k *stallingLeaseKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return k.KVStore.(recordDeleter).CompareAndDelete(ctx, key, expected)
}

// A process that stops after the credential is minted and before its lease
// is written leaves an issuance record, written before the mint, and the
// boot cleanup revokes the material it names.
func TestDynamicSecrets_CrashBetweenMintAndLeaseIsCleanedAtBoot(t *testing.T) {
	inner := newDSStore()
	crash := &stallingLeaseKV{KVStore: inner, stalled: make(chan struct{}), release: make(chan struct{})}
	f := newMaterialFixtureOver(t, crash)
	bg := tenantctx.WithSystem(context.Background())

	done := make(chan error, 1)
	go func() {
		_, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
		done <- err
	}()
	select {
	case <-crash.stalled:
	case <-time.After(10 * time.Second):
		t.Fatal("the generate never reached its lease write")
	}

	f.stores.mu.Lock()
	var minted []string
	for name := range f.stores.data[""] {
		minted = append(minted, name)
	}
	f.stores.mu.Unlock()
	require.Len(t, minted, 1, "nothing was minted before the lease write")

	var records int
	require.NoError(t, inner.Scan(bg, MintCleanupPrefix, func(string, []byte) error { records++; return nil }))
	require.Equal(t, 1, records, "no issuance record names the minted material")

	booted := f.secondNodeOver(t, inner)
	booted.pendingMintGrace = 0
	settled, err := booted.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.False(t, f.stores.has("", minted[0]), "the boot cleanup left the minted material")

	close(crash.release)
	require.Error(t, <-done)
}

// The cleanup retry settles a record only in the tenant whose namespace
// holds it: a record naming another tenant, or a credential other than its
// key's, never revokes anything and stays where it is.
func TestRetryMintCleanups_StaysInTheScannedTenant(t *testing.T) {
	routed := newTenantRoutedDSStore()
	f := newMaterialFixtureOver(t, routed)
	bg := tenantctx.WithSystem(context.Background())
	tenantA := tenantctx.WithTenant(bg, "tenant-a")
	tenantB := tenantctx.WithTenant(bg, "tenant-b")

	putMaterial := func(ctx context.Context, id string) {
		st, err := f.stores.storeFor(ctx)
		require.NoError(t, err)
		require.NoError(t, st.Put(ctx, credstore.ReferenceName(id), []byte("v")))
	}
	putRecord := func(ctx context.Context, key, tenant, id string) {
		data, err := json.Marshal(&mintCleanup{
			GeneratorType: credstore.GeneratorType,
			Credential:    &credentials.Credential{CredentialID: id},
			TenantID:      tenant,
		})
		require.NoError(t, err)
		require.NoError(t, routed.Put(ctx, MintCleanupPrefix+key, data))
	}

	// In tenant A's namespace: a record naming tenant B, a record whose key
	// names another credential, and one record of its own.
	putMaterial(tenantB, "cred-b")
	putMaterial(tenantA, "cred-b")
	putRecord(tenantA, "cred-b", "tenant-b", "cred-b")
	putMaterial(tenantA, "cred-x")
	putRecord(tenantA, "cred-y", "tenant-a", "cred-x")
	putMaterial(tenantA, "cred-a")
	putRecord(tenantA, "cred-a", "tenant-a", "cred-a")

	settled, err := RetryTenantMintCleanups(bg, f.svc, []string{"tenant-a"})
	require.NoError(t, err)
	require.Equal(t, 1, settled)

	require.False(t, f.stores.has("tenant-a", credstore.ReferenceName("cred-a")), "tenant A's own record was not settled")
	require.True(t, f.stores.has("tenant-b", credstore.ReferenceName("cred-b")), "tenant B's credential was revoked from tenant A's scan")
	require.True(t, f.stores.has("tenant-a", credstore.ReferenceName("cred-b")))
	require.True(t, f.stores.has("tenant-a", credstore.ReferenceName("cred-x")), "a record not matching its key revoked a credential")

	for key, want := range map[string]bool{"cred-a": false, "cred-b": true, "cred-y": true} {
		_, err := routed.Get(tenantA, MintCleanupPrefix+key)
		require.Equal(t, want, err == nil, "record %s", key)
	}
}

// A role deleted on one node can no longer mint on another node that had
// cached it.
func TestDynamicSecrets_RoleDeletedOnAnotherNodeStopsMinting(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	other := f.secondNode(t)

	_, err := other.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.NoError(t, err)

	_, err = f.svc.DeleteRole(bg, &DeleteCredentialRoleRequest{Name: "app-token"})
	require.NoError(t, err)

	_, err = other.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err, "a node minted from a role deleted elsewhere")
	require.True(t, quicbaasErrors.IsNotFound(err), "%v", err)
}

// Of two nodes creating one role concurrently, exactly one wins; the other
// is told the role exists, and both serve the winner's policy.
func TestDynamicSecrets_ConcurrentRoleCreateHasOneWinner(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	nodes := []*dynamicSecretsHandler{f.svc, f.secondNode(t)}
	ttls := []time.Duration{time.Hour, 2 * time.Hour}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, len(nodes))
	for i := range nodes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = nodes[i].CreateRole(bg, &CreateCredentialRoleRequest{
				Name:          "shared",
				GeneratorType: credstore.GeneratorType,
				DefaultTTL:    ttls[i],
				MaxTTL:        ttls[i],
			})
		}(i)
	}
	close(start)
	wg.Wait()

	winner := -1
	for i, err := range errs {
		if err == nil {
			require.Equal(t, -1, winner, "both creators succeeded")
			winner = i
			continue
		}
		require.True(t, quicbaasErrors.Is(err, quicbaasErrors.ErrAlreadyExists), "%v", err)
	}
	require.NotEqual(t, -1, winner, "no creator succeeded")

	for _, n := range nodes {
		got, err := n.GetRole(bg, &GetCredentialRoleRequest{Name: "shared"})
		require.NoError(t, err)
		require.Equal(t, ttls[winner], got.Role.MaxTTL)
	}
}

// stallingPrefixKV blocks the first write to a key under prefix until
// released, then lets it through: an issuer that is slow at that step.
type stallingPrefixKV struct {
	interfaces.KVStore
	prefix  string
	skip    int // writes under prefix let through before the stall
	seen    int
	mu      sync.Mutex
	once    sync.Once
	stalled chan struct{}
	release chan struct{}
}

func newStallingPrefixKV(inner interfaces.KVStore, prefix string) *stallingPrefixKV {
	return &stallingPrefixKV{KVStore: inner, prefix: prefix, stalled: make(chan struct{}), release: make(chan struct{})}
}

func (k *stallingPrefixKV) stall(key string) {
	if !strings.HasPrefix(key, k.prefix) {
		return
	}
	k.mu.Lock()
	k.seen++
	skipped := k.seen <= k.skip
	k.mu.Unlock()
	if skipped {
		return
	}
	first := false
	k.once.Do(func() { first = true })
	if first {
		close(k.stalled)
		<-k.release
	}
}

func (k *stallingPrefixKV) Put(ctx context.Context, key string, value []byte) error {
	k.stall(key)
	return k.KVStore.Put(ctx, key, value)
}

func (k *stallingPrefixKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	k.stall(key)
	return k.KVStore.(issuanceSwapper).CompareAndSwap(ctx, key, expected, next)
}

func (k *stallingPrefixKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	k.stall(key)
	return k.KVStore.(roleCreator).PutIfAbsent(ctx, key, value)
}

func (k *stallingPrefixKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return k.KVStore.(recordDeleter).CompareAndDelete(ctx, key, expected)
}

func (k *stallingPrefixKV) waitStalled(t *testing.T) {
	t.Helper()
	select {
	case <-k.stalled:
	case <-time.After(10 * time.Second):
		t.Fatalf("no write under %s was reached", k.prefix)
	}
}

func mintedNames(f *materialFixture) []string {
	f.stores.mu.Lock()
	defer f.stores.mu.Unlock()
	var minted []string
	for name := range f.stores.data[""] {
		minted = append(minted, name)
	}
	return minted
}

// A cleanup that claims the issuance record of a slow issuer revokes its
// material, and the issuer, losing the record, fails rather than return a
// lease over material that is gone; its lease and credential record go too.
func TestDynamicSecrets_SlowIssuerLosesToTheCleanupClaim(t *testing.T) {
	inner := newDSStore()
	slow := newStallingPrefixKV(inner, CredentialPrefix)
	f := newMaterialFixtureOver(t, slow)
	bg := tenantctx.WithSystem(context.Background())

	done := make(chan error, 1)
	go func() {
		_, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
		done <- err
	}()
	slow.waitStalled(t)
	minted := mintedNames(f)
	require.Len(t, minted, 1)

	cleaner := f.secondNodeOver(t, inner)
	cleaner.pendingMintGrace = 0
	settled, err := cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.False(t, f.stores.has("", minted[0]), "the claimed mint was not revoked")

	close(slow.release)
	err = <-done
	require.Error(t, err, "the issuer returned success over revoked material")
	require.ErrorIs(t, err, errIssuanceClaimed)

	credentialID := strings.TrimPrefix(minted[0], credstore.ReferenceName(""))
	record, err := f.svc.loadCredential(bg, credentialID)
	require.NoError(t, err)
	require.Nil(t, record, "the losing issuer left its credential record")
	leases, err := f.svc.ListLeases(bg, &ListLeasesRequest{})
	require.NoError(t, err)
	require.Empty(t, leases.Leases, "the losing issuer left an active lease")
}

// A material write still in flight when the cleanup claims its issuance
// lands after the claim. The cancelled record is kept, so the name reads as
// not found and not as a credential stored by hand, and the next pass
// revokes the late material. The record goes once its retention ends.
func TestDynamicSecrets_CancelledIssuanceRevokesALateMaterialWrite(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	gate := newMaterialPutGate()
	f.stores.mu.Lock()
	f.stores.putGate = gate
	f.stores.mu.Unlock()
	resumed := false
	t.Cleanup(func() {
		if !resumed {
			close(gate.resume)
		}
	})

	errs := make(chan error, 1)
	go func() {
		_, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
		errs <- err
	}()
	select {
	case <-gate.stalled:
	case <-time.After(10 * time.Second):
		t.Fatal("the mint never wrote its material")
	}
	var credentialID string
	require.NoError(t, f.kv.Scan(bg, MintCleanupPrefix, func(key string, _ []byte) error {
		credentialID = strings.TrimPrefix(key, MintCleanupPrefix)
		return nil
	}))
	require.NotEmpty(t, credentialID)

	cleaner := f.secondNode(t)
	cleaner.pendingMintGrace = 0
	settled, err := cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	raw, err := f.kv.Get(bg, MintCleanupPrefix+credentialID)
	require.NoError(t, err, "the cleanup dropped the record of the issuance it cancelled")
	task := &mintCleanup{}
	require.NoError(t, json.Unmarshal(raw, task))
	require.True(t, task.Cancelled)
	require.False(t, task.CancelledAt.IsZero())

	close(gate.land)
	<-gate.landed
	name := credstore.ReferenceName(credentialID)
	require.True(t, f.stores.has("", name), "the late write did not land")
	err = f.svc.ValidateCredentialLease(bg, credentialID)
	require.Error(t, err, "late material passed the lease check")
	require.NotErrorIs(t, err, ErrNotGeneratedCredential, "late material read as a credential stored by hand")
	require.True(t, quicbaasErrors.IsNotFound(err), "%v", err)

	settled, err = cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Zero(t, settled, "a pass inside the retention dropped the cancelled record")
	require.False(t, f.stores.has("", name), "the next pass left the late material")
	_, err = f.kv.Get(bg, MintCleanupPrefix+credentialID)
	require.NoError(t, err, "the cancelled record went before its retention ended")

	cleaner.cancelledMintRetention = 0
	settled, err = cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	_, err = f.kv.Get(bg, MintCleanupPrefix+credentialID)
	require.True(t, quicbaasErrors.IsNotFound(err), "the cancelled record outlived its retention: %v", err)

	resumed = true
	close(gate.resume)
	require.ErrorIs(t, <-errs, errIssuanceClaimed)
}

// A mint whose material write fails with an outcome the issuer cannot see
// cancels its issuance record and keeps it: a write that commits after the
// failed mint's revoke reads as not found, never as a credential stored by
// hand, and the next cleanup pass revokes it.
func TestDynamicSecrets_FailedMintKeepsItsCancelledRecordForALateWrite(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	f.stores.mu.Lock()
	f.stores.putErr = context.DeadlineExceeded
	f.stores.mu.Unlock()

	_, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.Error(t, err)
	var credentialID string
	require.NoError(t, f.kv.Scan(bg, MintCleanupPrefix, func(key string, _ []byte) error {
		credentialID = strings.TrimPrefix(key, MintCleanupPrefix)
		return nil
	}))
	require.NotEmpty(t, credentialID, "the failed mint dropped its issuance record")
	raw, err := f.kv.Get(bg, MintCleanupPrefix+credentialID)
	require.NoError(t, err)
	task := &mintCleanup{}
	require.NoError(t, json.Unmarshal(raw, task))
	require.True(t, task.Cancelled, "the failed mint left its record pending")
	require.False(t, task.Pending)
	require.False(t, task.CancelledAt.IsZero())

	name := credstore.ReferenceName(credentialID)
	store, err := f.stores.storeFor(bg)
	require.NoError(t, err)
	require.NoError(t, store.Put(bg, name, []byte("late")))
	err = f.svc.ValidateCredentialLease(bg, credentialID)
	require.Error(t, err, "late material passed the lease check")
	require.NotErrorIs(t, err, ErrNotGeneratedCredential, "late material read as a credential stored by hand")

	settled, err := f.svc.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Zero(t, settled, "a pass inside the retention dropped the cancelled record")
	require.False(t, f.stores.has("", name), "the cleanup pass left the late material")
}

// An issuer that recorded its credential before the cleanup reached its
// record wins: the cleanup marks the issuance completed and revokes nothing,
// and the issuer returns material that is still there.
func TestDynamicSecrets_CleanupLeavesAnIssuanceThatRecordedItsCredential(t *testing.T) {
	inner := newDSStore()
	gate := newStallingPrefixKV(inner, MintCleanupPrefix)
	// The reservation is the first write under the prefix: it goes
	// through, and the completion stalls.
	gate.skip = 1
	f := newMaterialFixtureOver(t, gate)
	bg := tenantctx.WithSystem(context.Background())

	done := make(chan *GenerateCredentialResponse, 1)
	errs := make(chan error, 1)
	go func() {
		resp, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
		errs <- err
		done <- resp
	}()
	gate.waitStalled(t)

	cleaner := f.secondNodeOver(t, inner)
	cleaner.pendingMintGrace = 0
	_, err := cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	minted := mintedNames(f)
	require.Len(t, minted, 1)
	require.True(t, f.stores.has("", minted[0]), "the cleanup revoked an issuance that recorded its credential")

	close(gate.release)
	require.NoError(t, <-errs)
	resp := <-done
	require.True(t, f.stores.has("", credstore.ReferenceName(resp.Credential.CredentialID)))
	require.NoError(t, f.svc.ValidateCredentialLease(tenantctx.WithSystem(bg), resp.Credential.CredentialID))
}

// A cancelled cleanup pass takes no record: the worker stopping never starts
// a revoke against a store shutdown is about to close.
func TestRetryMintCleanups_CancelledPassTakesNoRecord(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	st, err := f.stores.storeFor(bg)
	require.NoError(t, err)
	require.NoError(t, st.Put(bg, credstore.ReferenceName("cred-c"), []byte("v")))
	data, err := json.Marshal(&mintCleanup{GeneratorType: credstore.GeneratorType, Credential: &credentials.Credential{CredentialID: "cred-c"}})
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, MintCleanupPrefix+"cred-c", data))

	cancelled, cancel := context.WithCancel(bg)
	cancel()
	settled, err := f.svc.RetryMintCleanups(cancelled)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, settled)
	settled, err = RetryTenantMintCleanups(cancelled, f.svc, []string{"tenant-a"})
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, settled)
	require.True(t, f.stores.has("", credstore.ReferenceName("cred-c")), "a cancelled pass revoked material")
	_, err = f.kv.Get(bg, MintCleanupPrefix+"cred-c")
	require.NoError(t, err, "a cancelled pass dropped a record")
}

// ListRoles serves the role as it is stored now: a role another node
// deleted and recreated with another policy is listed with the new one, and
// the node's cache follows.
func TestDynamicSecrets_ListRolesServesARoleRecreatedElsewhere(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	other := f.secondNode(t)

	listed, err := f.svc.ListRoles(bg, &ListCredentialRolesRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, listed.Roles)
	var before time.Duration
	for _, r := range listed.Roles {
		if r.Name == "app-token" {
			before = r.MaxTTL
		}
	}
	require.NotZero(t, before)

	_, err = other.DeleteRole(bg, &DeleteCredentialRoleRequest{Name: "app-token"})
	require.NoError(t, err)
	recreated := before + time.Hour
	_, err = other.CreateRole(bg, &CreateCredentialRoleRequest{
		Name: "app-token", GeneratorType: credstore.GeneratorType, DefaultTTL: time.Minute, MaxTTL: recreated,
	})
	require.NoError(t, err)

	listed, err = f.svc.ListRoles(bg, &ListCredentialRolesRequest{})
	require.NoError(t, err)
	found := false
	for _, r := range listed.Roles {
		if r.Name == "app-token" {
			found = true
			require.Equal(t, recreated, r.MaxTTL, "ListRoles served the role's obsolete policy")
		}
	}
	require.True(t, found)
}

// ValidateCredentialLease tells a name the service never minted from a
// generated credential: an ID with neither a credential nor an issuance
// record answers ErrNotGeneratedCredential, so a credential stored by hand
// under a dynamic-* name keeps resolving, while a minted credential, active,
// revoked or still being issued, is always answered on its lease.
func TestDynamicSecrets_ValidateCredentialLeaseAnswersNeverMinted(t *testing.T) {
	f := newMaterialFixture(t)
	bg := tenantctx.WithSystem(context.Background())
	sys := tenantctx.WithSystem(bg)

	require.ErrorIs(t, f.svc.ValidateCredentialLease(sys, "config"), ErrNotGeneratedCredential,
		"an ID the service never minted was answered as a generated credential")

	resp, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.NoError(t, err)
	id := resp.Credential.CredentialID
	require.NoError(t, f.svc.ValidateCredentialLease(sys, id))

	require.NoError(t, f.svc.leaseManager.RevokeLease(sys, resp.Lease.LeaseID))
	err = f.svc.ValidateCredentialLease(sys, id)
	require.Error(t, err, "a credential was valid after its lease was revoked")
	require.NotErrorIs(t, err, ErrNotGeneratedCredential, "a revoked credential was answered as never minted")

	inner := newDSStore()
	slow := newStallingPrefixKV(inner, CredentialPrefix)
	g := newMaterialFixtureOver(t, slow)
	done := make(chan error, 1)
	go func() {
		_, err := g.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
		done <- err
	}()
	slow.waitStalled(t)
	minted := mintedNames(g)
	require.Len(t, minted, 1)
	pending := strings.TrimPrefix(minted[0], credstore.ReferenceName(""))
	err = g.svc.ValidateCredentialLease(sys, pending)
	require.Error(t, err, "an issuance with no lease yet was valid")
	require.NotErrorIs(t, err, ErrNotGeneratedCredential, "an issuance in flight was answered as never minted")
	close(slow.release)
	require.NoError(t, <-done)
}

// A destroyed credential's name is never released: once its lease is
// revoked and every record of it is gone, ValidateCredentialLease still
// answers the ID as minted here, so the direct credential API keeps refusing
// to store under the name, and a superseded revoke whose delete by name
// lands after the records are gone finds nothing but the minted value's
// absence, never a replacement.
func TestDynamicSecrets_DestroyedCredentialNameStaysReserved(t *testing.T) {
	f := newMaterialFixture(t)
	sys := tenantctx.WithSystem(context.Background())
	resp := f.generate(t, sys, 0)
	id := resp.Credential.CredentialID

	_, err := f.svc.RevokeLease(sys, &RevokeLeaseRequest{LeaseID: resp.LeaseID})
	require.NoError(t, err)
	require.False(t, f.stores.has("", credstore.ReferenceName(id)), "the revoke left the material")
	record, err := f.svc.loadCredential(sys, id)
	require.NoError(t, err)
	require.Nil(t, record, "the revoke left the credential record")
	pending, err := f.kv.Get(sys, MintCleanupPrefix+id)
	require.True(t, err != nil || len(pending) == 0, "the revoke left the issuance record")

	err = f.svc.ValidateCredentialLease(sys, id)
	require.Error(t, err, "a destroyed credential was valid")
	require.NotErrorIs(t, err, ErrNotGeneratedCredential,
		"a destroyed credential's name was released as one stored by hand, so a replacement could be stored where a late revoke deletes by name")
}

// getHookKV runs onGet once, just before the first read of key, so a test
// can complete a concurrent writer between two reads of the service.
type getHookKV struct {
	interfaces.KVStore
	mu    sync.Mutex
	key   string
	onGet func()
}

func (k *getHookKV) Get(ctx context.Context, key string) ([]byte, error) {
	k.mu.Lock()
	hook := k.onGet
	if key == k.key {
		k.onGet = nil
	} else {
		hook = nil
	}
	k.mu.Unlock()
	if hook != nil {
		hook()
	}
	return k.KVStore.Get(ctx, key)
}

func (k *getHookKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return k.KVStore.(issuanceSwapper).CompareAndSwap(ctx, key, expected, next)
}

func (k *getHookKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return k.KVStore.(roleCreator).PutIfAbsent(ctx, key, value)
}

func (k *getHookKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return k.KVStore.(recordDeleter).CompareAndDelete(ctx, key, expected)
}

// An issuance that publishes its credential record and deletes its issuance
// record between ValidateCredentialLease's two reads is still answered on
// its lease: the service never classifies an active leased credential as
// one stored by hand, which would let a direct write replace it.
func TestDynamicSecrets_ValidateCredentialLeaseSeesIssuanceCompleteBetweenReads(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	kv := &getHookKV{KVStore: newDSStore()}
	f := newMaterialFixtureOver(t, kv)
	resp, err := f.svc.GenerateCredential(bg, &GenerateCredentialRequest{RoleName: "app-token"})
	require.NoError(t, err)
	id := resp.Credential.CredentialID

	// Back to the moment before the record is published: the issuance
	// record is present and the credential record is not.
	record, err := kv.KVStore.Get(bg, CredentialPrefix+id)
	require.NoError(t, err)
	require.NoError(t, kv.KVStore.Delete(bg, CredentialPrefix+id))
	require.NoError(t, kv.KVStore.Put(bg, MintCleanupPrefix+id, []byte("pending")))

	kv.mu.Lock()
	kv.key = MintCleanupPrefix + id
	kv.onGet = func() {
		require.NoError(t, kv.KVStore.Put(bg, CredentialPrefix+id, record))
		require.NoError(t, kv.KVStore.Delete(bg, MintCleanupPrefix+id))
	}
	kv.mu.Unlock()

	err = f.svc.ValidateCredentialLease(bg, id)
	require.NoError(t, err, "a credential whose issuance completed between the two reads was not answered on its lease")
}

// Two cleanup passes that scanned one cancelled issuance record past its
// retention never both revoke: the first owns the record, revokes its
// material and deletes it, releasing the name; a caller then stores a
// replacement under the name; the second pass, resumed from its scan
// snapshot, finds the record gone and leaves the replacement alone.
func TestDynamicSecrets_StaleCleanupPassSparesAReplacement(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	first := f.secondNode(t)
	first.cancelledMintRetention = time.Minute
	second := f.secondNode(t)
	second.cancelledMintRetention = time.Minute
	const id = "fedcba9876543210fedcba9876543210"
	name := credstore.ReferenceName(id)
	store, err := f.stores.storeFor(bg)
	require.NoError(t, err)
	require.NoError(t, store.Put(bg, name, []byte("late material")))
	record, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
		Cancelled:     true,
		CancelledAt:   time.Now().Add(-time.Hour).UTC(),
	})
	require.NoError(t, err)
	key := MintCleanupPrefix + id
	require.NoError(t, f.kv.Put(bg, key, record))

	// The second worker's scan reads the record, then pauses.
	raw, err := f.kv.Get(bg, key)
	require.NoError(t, err)
	snapshot := &mintCleanup{}
	require.NoError(t, json.Unmarshal(raw, snapshot))

	settled, err := first.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	require.False(t, f.stores.has("", name), "the first pass left the cancelled issuance's material")
	_, err = f.kv.Get(bg, key)
	require.True(t, quicbaasErrors.IsNotFound(err), "the first pass kept the record past its retention: %v", err)

	require.NoError(t, store.Put(bg, name, []byte("replacement")))

	done, err := second.retryMintCleanup(bg, key, raw, snapshot)
	require.NoError(t, err)
	require.False(t, done, "a stale pass settled a record another pass already settled")
	require.True(t, f.stores.has("", name), "a stale cleanup pass deleted the replacement stored under the released name")

	// A pass that owns the record keeps it reserved for its revoke: a
	// concurrent pass that reads the owned record does not revoke.
	require.NoError(t, store.Put(bg, name, []byte("late material")))
	require.NoError(t, f.kv.Put(bg, key, record))
	owned, won, err := first.claimMintCleanupRevoke(bg, key, record, snapshot)
	require.NoError(t, err)
	require.True(t, won)
	ownedTask := &mintCleanup{}
	require.NoError(t, json.Unmarshal(owned, ownedTask))
	done, err = second.retryMintCleanup(bg, key, owned, ownedTask)
	require.NoError(t, err)
	require.False(t, done)
	require.True(t, f.stores.has("", name), "a pass revoked a record another pass owns")
}

// A pass whose revoke is still in flight when another pass takes its lapsed
// ownership over leaves the record to its new owner: it neither deletes the
// record nor hands it back, so the name stays reserved for the successor's
// own revoke.
func TestDynamicSecrets_CleanupPassKeepsARecordTakenOverDuringItsRevoke(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	first := f.secondNode(t)
	first.cancelledMintRetention = 0
	second := f.secondNode(t)
	second.cancelledMintRetention = 0
	const id = "0123456789abcdef0123456789abcdef"
	name := credstore.ReferenceName(id)
	store, err := f.stores.storeFor(bg)
	require.NoError(t, err)
	require.NoError(t, store.Put(bg, name, []byte("late material")))
	record, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
		Cancelled:     true,
		CancelledAt:   time.Now().Add(-time.Hour).UTC(),
	})
	require.NoError(t, err)
	key := MintCleanupPrefix + id
	require.NoError(t, f.kv.Put(bg, key, record))

	// The first pass claims the record and stalls in its revoke, before its
	// material delete; meanwhile the second pass, whose clock finds the
	// first one's ownership lapsed, takes the record over and runs its own
	// revoke through to completion.
	var firstToken string
	f.stores.mu.Lock()
	f.stores.onDelete = func() {
		owned, err := f.kv.Get(bg, key)
		require.NoError(t, err)
		lapsed := &mintCleanup{}
		require.NoError(t, json.Unmarshal(owned, lapsed))
		require.NotEmpty(t, lapsed.ReclaimToken, "the first pass revoked before it owned the record")
		firstToken = lapsed.ReclaimToken
		lapsed.ReclaimingAt = time.Now().Add(-time.Hour).UTC()
		stale, err := json.Marshal(lapsed)
		require.NoError(t, err)
		require.NoError(t, f.kv.Put(bg, key, stale))

		settled, err := second.RetryMintCleanups(bg)
		require.NoError(t, err)
		require.Equal(t, 1, settled, "the successor's revoke did not complete")
		require.False(t, f.stores.has("", name), "the successor left the material")
		held, err := f.kv.Get(bg, key)
		require.NoError(t, err, "the successor released the name while the lapsed pass's revoke is in flight")
		kept := &mintCleanup{}
		require.NoError(t, json.Unmarshal(held, kept))
		require.True(t, kept.Settled)
		require.Equal(t, []string{firstToken}, kept.Superseded)

		// Later passes keep the name reserved too.
		settled, err = second.RetryMintCleanups(bg)
		require.NoError(t, err)
		require.Zero(t, settled)
		_, err = f.kv.Get(bg, key)
		require.NoError(t, err, "a pass released the name while the lapsed pass's revoke is in flight")
	}
	f.stores.mu.Unlock()

	snapshot := &mintCleanup{}
	require.NoError(t, json.Unmarshal(record, snapshot))
	done, err := first.retryMintCleanup(bg, key, record, snapshot)
	require.NoError(t, err)
	require.False(t, done, "a pass settled a record another pass took over during its revoke")
	require.NotEmpty(t, firstToken)

	// The lapsed pass's revoke has returned and reported so: its token has
	// left the record, which the next pass deletes.
	held, err := f.kv.Get(bg, key)
	require.NoError(t, err)
	kept := &mintCleanup{}
	require.NoError(t, json.Unmarshal(held, kept))
	require.True(t, kept.Settled)
	require.Empty(t, kept.Superseded, "the lapsed pass did not report its revoke returned")
	settled, err := second.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	_, err = f.kv.Get(bg, key)
	require.True(t, quicbaasErrors.IsNotFound(err), "the settled record outlived every revoke: %v", err)
}

// A superseded owner that never reports (its node died) is outwaited: the
// settled record is kept through the quarantine and deleted after it.
func TestDynamicSecrets_SettledRecordOutwaitsASilentSupersededOwner(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	cleaner := f.secondNode(t)
	const id = "00112233445566778899aabbccddeeff"
	key := MintCleanupPrefix + id
	put := func(at time.Time) {
		record, err := json.Marshal(&mintCleanup{
			GeneratorType: credstore.GeneratorType,
			Credential:    &credentials.Credential{CredentialID: id},
			Settled:       true,
			Superseded:    []string{"silent"},
			SupersededAt:  at.UTC(),
		})
		require.NoError(t, err)
		require.NoError(t, f.kv.Put(bg, key, record))
	}

	put(time.Now())
	settled, err := cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Zero(t, settled)
	_, err = f.kv.Get(bg, key)
	require.NoError(t, err, "a settled record was deleted inside its quarantine")

	put(time.Now().Add(-mintCleanupSupersededQuarantine - time.Second))
	settled, err = cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	_, err = f.kv.Get(bg, key)
	require.True(t, quicbaasErrors.IsNotFound(err), "a settled record outlived its quarantine: %v", err)
}

// A settled record is deleted only as the scan read it: a delayed
// issuance's cleanup obligation written over it since is kept (finding:
// settlement deletion by key).
func TestDynamicSecrets_SettledDeletionSparesANewerCleanupRecord(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	cleaner := f.secondNode(t)
	const id = "ffeeddccbbaa99887766554433221100"
	key := MintCleanupPrefix + id
	settledRaw, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
		Settled:       true,
	})
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, key, settledRaw))
	snapshot := &mintCleanup{}
	require.NoError(t, json.Unmarshal(settledRaw, snapshot))

	// A delayed issuance's cleanupMinted writes its obligation under the
	// key after the scan read the settled record.
	obligation, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
	})
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, key, obligation))

	done, err := cleaner.retryMintCleanup(bg, key, settledRaw, snapshot)
	require.NoError(t, err)
	require.False(t, done)
	held, err := f.kv.Get(bg, key)
	require.NoError(t, err, "settling a scanned record erased a newer cleanup obligation")
	require.Equal(t, obligation, held)

	// Nothing written over it: the settled record the scan read is deleted,
	// so the refusal above is the newer record's, not a pass that never
	// deletes.
	require.NoError(t, f.kv.Put(bg, key, settledRaw))
	done, err = cleaner.retryMintCleanup(bg, key, settledRaw, snapshot)
	require.NoError(t, err)
	require.True(t, done)
	_, err = f.kv.Get(bg, key)
	require.True(t, quicbaasErrors.IsNotFound(err), "the settled record the scan read was kept: %v", err)

	// The same holds for a completed issuance's leftover record: it is
	// dropped only as the scan read it. (A pass that settles its own claim
	// and deletes what it settled is TestDynamicSecrets_SettlingPass*.)
	completedTask := func() *mintCleanup {
		return &mintCleanup{
			GeneratorType: credstore.GeneratorType,
			Credential:    &credentials.Credential{CredentialID: id},
			Completed:     true,
			ReservedAt:    time.Now().Add(-time.Hour).UTC(),
		}
	}
	completed, err := json.Marshal(completedTask())
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, key, obligation))
	done, err = cleaner.retryMintCleanup(bg, key, completed, completedTask())
	require.NoError(t, err)
	require.False(t, done)
	held, err = f.kv.Get(bg, key)
	require.NoError(t, err, "dropping a completed record erased a newer cleanup obligation")
	require.Equal(t, obligation, held)

	require.NoError(t, f.kv.Put(bg, key, completed))
	done, err = cleaner.retryMintCleanup(bg, key, completed, completedTask())
	require.NoError(t, err)
	require.True(t, done)
	_, err = f.kv.Get(bg, key)
	require.True(t, quicbaasErrors.IsNotFound(err), "the completed record the scan read was kept: %v", err)
}

// settleHookStore runs hook once, right after the compare-and-swap that
// settles the cleanup record at key lands, so a test can rewrite the record
// between a pass's settlement and its delete.
type settleHookStore struct {
	interfaces.KVStore
	cas  issuanceSwapper
	cad  recordDeleter
	mu   sync.Mutex
	key  string
	hook func()
}

func (s *settleHookStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	swapped, err := s.cas.CompareAndSwap(ctx, key, expected, next)
	task := &mintCleanup{}
	if err != nil || !swapped || key != s.key || json.Unmarshal(next, task) != nil || !task.Settled {
		return swapped, err
	}
	s.mu.Lock()
	hook := s.hook
	s.hook = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return swapped, err
}

func (s *settleHookStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	return s.cad.CompareAndDelete(ctx, key, expected)
}

// A pass that owns an unsettled cleanup record revokes its material and
// settles the record, and a delayed issuance's obligation replaces the
// record after the settlement but before the pass deletes it. The pass
// deletes only the record it settled, so the replacement survives (finding 9
// of #3126).
func TestDynamicSecrets_SettlingPassSparesARecordReplacedAfterItsSettlement(t *testing.T) {
	bg := tenantctx.WithSystem(context.Background())
	f := newMaterialFixture(t)
	cas, ok := f.kv.(issuanceSwapper)
	require.True(t, ok)
	cad, ok := f.kv.(recordDeleter)
	require.True(t, ok)
	const id = "00112233445566778899aabbccddeeff"
	key := MintCleanupPrefix + id
	kv := &settleHookStore{KVStore: f.kv, cas: cas, cad: cad, key: key}
	cleaner := f.secondNodeOver(t, kv)

	st, err := f.stores.storeFor(bg)
	require.NoError(t, err)
	require.NoError(t, st.Put(bg, credstore.ReferenceName(id), []byte("minted")))
	unsettled, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
	})
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, key, unsettled))

	replacement, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id},
		ReservedAt:    time.Now().UTC(),
		Pending:       true,
	})
	require.NoError(t, err)
	replaced := false
	kv.mu.Lock()
	kv.hook = func() {
		require.NoError(t, f.kv.Put(bg, key, replacement))
		replaced = true
	}
	kv.mu.Unlock()

	_, err = cleaner.RetryMintCleanups(bg)
	require.NoError(t, err)
	require.True(t, replaced, "the pass never settled the record")
	require.False(t, f.stores.has("", credstore.ReferenceName(id)), "the pass did not revoke the material")
	held, err := f.kv.Get(bg, key)
	require.NoError(t, err, "the settling pass deleted the record that replaced the one it settled")
	require.Equal(t, replacement, held)

	// With nothing written over the settled record, the pass that settled
	// it deletes it: the spared replacement above is the guard's doing, not
	// a pass that never deletes what it settled.
	const id2 = "ffeeddccbbaa00112233445566778899"
	key2 := MintCleanupPrefix + id2
	require.NoError(t, st.Put(bg, credstore.ReferenceName(id2), []byte("minted")))
	unsettled2, err := json.Marshal(&mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id2},
	})
	require.NoError(t, err)
	require.NoError(t, f.kv.Put(bg, key2, unsettled2))
	settledHere := false
	kv.mu.Lock()
	kv.key = key2
	kv.hook = func() { settledHere = true }
	kv.mu.Unlock()

	done, err := cleaner.retryMintCleanup(bg, key2, unsettled2, &mintCleanup{
		GeneratorType: credstore.GeneratorType,
		Credential:    &credentials.Credential{CredentialID: id2},
	})
	require.NoError(t, err)
	require.True(t, done)
	require.True(t, settledHere, "the pass never settled the record")
	require.False(t, f.stores.has("", credstore.ReferenceName(id2)), "the pass did not revoke the material")
	_, err = f.kv.Get(bg, key2)
	require.True(t, quicbaasErrors.IsNotFound(err), "the pass kept the record it settled: %v", err)
}
