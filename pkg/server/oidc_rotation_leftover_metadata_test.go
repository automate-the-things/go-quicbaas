package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmsstorage "github.com/jeremyhahn/go-xkms/pkg/storage"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// errOIDCDeleteInterrupted is the failure the delete hook injects into a
// fenced delete of key material, stopping go-xkms's DeleteKey part way.
var errOIDCDeleteInterrupted = errors.New("test: key material delete interrupted")

// interruptOIDCDeletes fails every fenced delete of key material whose name
// starts with prefix until the returned restore runs.
func interruptOIDCDeletes(t *testing.T, prefix string) func() {
	t.Helper()
	prev := oidcMaterialDeleteHook
	oidcMaterialDeleteHook = func(key string) error {
		if strings.HasPrefix(key, prefix) {
			return errOIDCDeleteInterrupted
		}
		return nil
	}
	restore := func() { oidcMaterialDeleteHook = prev }
	t.Cleanup(restore)
	return restore
}

// holdOIDCSigningRotation takes the system signing key's rotation lease as
// a new holder and returns its fenced context and its release.
func holdOIDCSigningRotation(t *testing.T, kv xkmssdk.StorageBackend) (context.Context, func()) {
	t.Helper()
	guarded, err := guardedOIDCStore(kv)
	require.NoError(t, err)
	versions, err := xkmssdk.NewStoragePrefixBackend(kv, oidcSigningVersionsPrefix)
	require.NoError(t, err)
	guardedVersions, err := guardedOIDCStore(versions)
	require.NoError(t, err)
	ctx, unlock, err := newOIDCRotationLock(guarded, guardedVersions)(context.Background(), "", iam.OIDCSigningKeyCN)
	require.NoError(t, err)
	t.Cleanup(unlock)
	return ctx, unlock
}

// loseOIDCSigningLease expires the held rotation lease of the system signing
// key, as a holder that stalled past it sees: the lease is then another
// holder's to take.
func loseOIDCSigningLease(t *testing.T, kv xkmssdk.StorageBackend) {
	t.Helper()
	guarded, err := guardedOIDCStore(kv)
	require.NoError(t, err)
	leaseKey := oidcRotationLeasePrefix + "system/" + iam.OIDCSigningKeyCN
	held, err := guarded.Get(context.Background(), leaseKey)
	require.NoError(t, err)
	_, owner, _ := strings.Cut(string(held), " ")
	swapped, _, err := guarded.CompareAndSwap(context.Background(), leaseKey, held, oidcRotationLeaseValue(owner, -time.Second))
	require.NoError(t, err)
	require.True(t, swapped)
}

// oidcLeftover is a state an interrupted delete of a rotation's key leaves.
// go-xkms deletes a key in four steps: it writes a delete-intent marker
// holding a copy of the record, removes the record, removes the blob, and
// removes the marker. Stopping at the record leaves the marker with the
// record and the blob; stopping at the blob leaves the marker and a blob with
// no record. An earlier go-xkms removed the blob before the record, so a store
// it wrote can still hold a record with no blob (stop empty).
type oidcLeftover struct {
	name   string
	stop   string
	marker bool
	record bool
}

// oidcLeftoverRecordWithoutBlob is the state an earlier go-xkms's
// interrupted delete left.
var oidcLeftoverRecordWithoutBlob = oidcLeftover{name: "record without blob", record: true}

var oidcLeftovers = []oidcLeftover{
	{name: "record delete interrupted", stop: oidcKeyMetadataPrefix, marker: true, record: true},
	{name: "blob delete interrupted", stop: oidcKeyBlobPrefix, marker: true},
	oidcLeftoverRecordWithoutBlob,
}

// oidcLeftoverRotation holds the system signing key's rotation lease as a
// third holder, generates the key the next rotation names (--v2) and leaves
// it in the state leftover names. The holder then releases the lease. It
// returns the key's attributes.
func oidcLeftoverRotation(t *testing.T, kv xkmssdk.StorageBackend, tx transport.TransactionClient, leftover oidcLeftover) *xkmssdk.KeyAttributes {
	t.Helper()
	ctx, unlock := holdOIDCSigningRotation(t, kv)
	defer unlock()

	backend, err := newOIDCSigningServiceBackend(kv, tx)
	require.NoError(t, err)
	listed, err := backend.ListKeys(ctx)
	require.NoError(t, err)
	var current *xkmssdk.KeyAttributes
	for _, attrs := range listed {
		if attrs.CN == iam.OIDCSigningKeyCN {
			current = attrs
		}
	}
	require.NotNil(t, current, "the signing key is in the shared store")
	next := *current
	next.CN = iam.OIDCSigningKeyCN + "--v2"
	_, err = backend.GenerateECDSA(ctx, &next)
	require.NoError(t, err)

	blobKey := oidcSigningKeysPrefix + xkmsstorage.KeyPath(next.ID())
	if leftover.stop == "" {
		require.NoError(t, kv.Delete(context.Background(), blobKey), "the earlier order removed the blob first")
	} else {
		restore := interruptOIDCDeletes(t, leftover.stop)
		require.ErrorIs(t, backend.DeleteKey(ctx, &next), errOIDCDeleteInterrupted)
		restore()
	}
	store := snapshotKV(t, kv)
	requireOIDCPresence(t, store, oidcSigningKeysPrefix+oidcKeyDeleteIntentPrefix+next.ID(), leftover.marker, "the delete-intent marker")
	requireOIDCPresence(t, store, oidcSigningKeysPrefix+oidcKeyMetadataPrefix+next.ID(), leftover.record, "the metadata record")
	requireOIDCPresence(t, store, blobKey, leftover.stop != "", "the key blob")
	return &next
}

// requireOIDCPresence checks that store holds key exactly when want is set.
func requireOIDCPresence(t *testing.T, store map[string]string, key string, want bool, what string) {
	t.Helper()
	if want {
		require.Contains(t, store, key, "%s is left", what)
		return
	}
	require.NotContains(t, store, key, "%s is gone", what)
}

// requireOIDCDeleteFinished checks that no delete-intent marker is left in
// store and that every key's blob and record agree.
func requireOIDCDeleteFinished(t *testing.T, store map[string]string) {
	t.Helper()
	for k := range store {
		require.False(t, strings.HasPrefix(k, oidcSigningKeysPrefix+oidcKeyDeleteIntentPrefix), "no delete-intent marker is left: %s", k)
	}
	requireOIDCKeysAgree(t, store)
}

// A rotation's key left half-deleted, in any state an interrupted delete
// leaves, is recovered by the next rotation on another node: it finishes or
// replaces what was left, and the store agrees afterwards.
func TestOIDCSigningStore_RotationRecoversLeftoverMetadata(t *testing.T) {
	for _, backend := range oidcRotationBackends {
		for _, leftover := range oidcLeftovers {
			t.Run(backend+"/"+leftover.name, func(t *testing.T) {
				t.Cleanup(dbxkms.Reset)
				kv, tx := oidcReplicatedKVOn(t, backend)
				a := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				v1, _, _ := a.Current()

				next := oidcLeftoverRotation(t, kv, tx, leftover)

				// Another node rotates: it writes the --v2 key over what
				// the interrupted delete left.
				b := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				require.NoError(t, b.Rotate())
				v2, _, _ := b.Current()
				require.NotEqual(t, v1, v2)
				pubB, err := b.PublicForKID(context.Background(), v2)
				require.NoError(t, err)

				// The record, the blob and the metadata agree and no marker
				// is left: a node booted now signs with v2, loads its key,
				// and lists it with its metadata.
				store := snapshotKV(t, kv)
				requireOIDCDeleteFinished(t, store)
				require.Contains(t, store, oidcSigningKeysPrefix+xkmsstorage.KeyPath(next.ID()))
				require.Contains(t, store, oidcSigningKeysPrefix+oidcKeyMetadataPrefix+next.ID())
				c := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				kidC, _, _ := c.Current()
				require.Equal(t, v2, kidC)
				pubC, err := c.PublicForKID(context.Background(), v2)
				require.NoError(t, err)
				require.Equal(t, pubB, pubC)
				listing, err := newOIDCSigningServiceBackend(kv, tx)
				require.NoError(t, err)
				listed, err := listing.ListKeys(context.Background())
				require.NoError(t, err)
				var found bool
				for _, attrs := range listed {
					found = found || attrs.ID() == next.ID()
				}
				require.True(t, found, "the rotated key is listed from its metadata")
			})
		}
	}
}

// The fence holds over what an interrupted delete left. go-xkms finishes a
// delete with guarded verbs (compare-and-delete, compare-and-swap of the
// marker); without the lease they change nothing, under the lease they change
// only what the holder saw, and a lost lease changes nothing. A record with no
// blob, which an earlier go-xkms left, is replaced only by the holder that
// wrote the key's blob, and only while it holds the lease.
func TestOIDCSigningStore_LeftoverMetadataReplacedOnlyByBlobWriterUnderLease(t *testing.T) {
	for _, backend := range oidcRotationBackends {
		for _, leftover := range oidcLeftovers {
			t.Run(backend+"/"+leftover.name, func(t *testing.T) {
				t.Cleanup(dbxkms.Reset)
				kv, tx := oidcReplicatedKVOn(t, backend)
				bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				next := oidcLeftoverRotation(t, kv, tx, leftover)
				ctx, _ := holdOIDCSigningRotation(t, kv)
				keys, err := newOIDCKeyMaterialStore(kv, tx)
				require.NoError(t, err)
				if leftover.marker {
					requireOIDCMarkerFenced(t, ctx, kv, keys, next)
					return
				}
				blobKey := xkmsstorage.KeyPath(next.ID())
				metaKey := oidcKeyMetadataPrefix + next.ID()
				var fenced *OIDCRotationFencedError

				// A holder that did not write the key's blob in this rotation
				// cannot replace its metadata, even under its lease.
				before := snapshotKV(t, kv)
				require.ErrorAs(t, keys.Put(ctx, metaKey, []byte("no blob written")), &fenced)
				require.Equal(t, before, snapshotKV(t, kv))

				// The holder writes the blob, then loses its lease: it still
				// cannot replace the metadata.
				require.NoError(t, keys.Put(ctx, blobKey, []byte("blob")))
				loseOIDCSigningLease(t, kv)
				before = snapshotKV(t, kv)
				require.ErrorAs(t, keys.Put(ctx, metaKey, []byte("lease lost")), &fenced)
				require.Equal(t, before, snapshotKV(t, kv))
			})
		}
	}
}

// requireOIDCMarkerFenced checks the fence over a delete-intent marker and
// the blob it covers: ctx holds the rotation lease, keys is the key-material
// store, and next is the half-deleted key.
func requireOIDCMarkerFenced(t *testing.T, ctx context.Context, kv xkmssdk.StorageBackend, keys *oidcKeyMaterialStore, next *xkmssdk.KeyAttributes) {
	t.Helper()
	markerKey := oidcKeyDeleteIntentPrefix + next.ID()
	blobKey := xkmsstorage.KeyPath(next.ID())
	before := snapshotKV(t, kv)
	marker := []byte(before[oidcSigningKeysPrefix+markerKey])
	blob := []byte(before[oidcSigningKeysPrefix+blobKey])
	var fenced *OIDCRotationFencedError
	var unfenced *OIDCRotationUnfencedError

	// Without the lease's fence, the guarded verbs change nothing.
	_, err := keys.CompareAndDelete(context.Background(), markerKey, marker)
	require.ErrorAs(t, err, &unfenced)
	_, err = keys.CompareAndDelete(context.Background(), blobKey, blob)
	require.ErrorAs(t, err, &unfenced)
	_, _, err = keys.CompareAndSwap(context.Background(), markerKey, marker, []byte("replaced"))
	require.ErrorAs(t, err, &unfenced)
	require.Equal(t, before, snapshotKV(t, kv))

	// Under the lease, a holder that never saw the marker cannot overwrite
	// it, a guarded delete or swap of bytes the material does not hold
	// changes nothing, and material outside the rotated key is refused.
	require.ErrorAs(t, keys.Put(ctx, markerKey, []byte("replaced")), &fenced)
	deleted, err := keys.CompareAndDelete(ctx, blobKey, []byte("other bytes"))
	require.NoError(t, err)
	require.False(t, deleted)
	swapped, _, err := keys.CompareAndSwap(ctx, markerKey, []byte("other bytes"), []byte("replaced"))
	require.NoError(t, err)
	require.False(t, swapped)
	_, err = keys.CompareAndDelete(ctx, oidcKeyDeleteIntentPrefix+"software:signing:another-key:ecdsa", marker)
	require.ErrorAs(t, err, &fenced)
	require.Equal(t, before, snapshotKV(t, kv))

	// Once the lease is lost, neither the marker nor the blob goes.
	loseOIDCSigningLease(t, kv)
	before = snapshotKV(t, kv)
	_, err = keys.CompareAndDelete(ctx, markerKey, marker)
	require.ErrorAs(t, err, &fenced)
	_, err = keys.CompareAndDelete(ctx, blobKey, blob)
	require.ErrorAs(t, err, &fenced)
	_, _, err = keys.CompareAndSwap(ctx, markerKey, marker, []byte("replaced"))
	require.ErrorAs(t, err, &fenced)
	require.Equal(t, before, snapshotKV(t, kv))
}

// requireOIDCKeysAgree checks that every key's blob in the store has its
// metadata record and every metadata record its blob.
// errOIDCResponseLost is the error oidcLostResponseTx returns in place of a
// committed transaction's response.
var errOIDCResponseLost = errors.New("test: transaction response lost")

// oidcLostResponseTx loses the response of the first committed transaction
// that puts or deletes key: the write is applied, and the caller gets an
// error.
type oidcLostResponseTx struct {
	transport.TransactionClient
	key  string
	lost bool
}

func (l *oidcLostResponseTx) ExecuteTransaction(ctx context.Context, req *transport.TransactionRequest, opts ...transport.WriteOption) (*transport.TransactionResponse, error) {
	resp, err := l.TransactionClient.ExecuteTransaction(ctx, req, opts...)
	if err != nil || resp == nil || !resp.Succeeded || l.lost {
		return resp, err
	}
	for _, op := range req.SuccessOps {
		if string(op.Key) == l.key {
			l.lost = true
			return nil, errOIDCResponseLost
		}
	}
	return resp, nil
}

func requireOIDCKeysAgree(t *testing.T, store map[string]string) {
	t.Helper()
	metaPrefix := oidcSigningKeysPrefix + oidcKeyMetadataPrefix
	blobPrefix := oidcSigningKeysPrefix + "keys/" // xkmsstorage.KeyPath: keys/{id}.key
	for k := range store {
		if id, ok := strings.CutPrefix(k, metaPrefix); ok {
			require.Contains(t, store, oidcSigningKeysPrefix+xkmsstorage.KeyPath(id), "metadata %s has its blob", id)
		}
		if rest, ok := strings.CutPrefix(k, blobPrefix); ok {
			id := strings.TrimSuffix(rest, ".key")
			require.Contains(t, store, metaPrefix+id, "blob %s has its metadata", id)
		}
	}
}

// requireOIDCRecordAgrees boots a node on the shared store and checks that
// it signs with kid and loads kid's public key from its blob.
func requireOIDCRecordAgrees(t *testing.T, kv xkmssdk.StorageBackend, tx transport.TransactionClient, kid string) {
	t.Helper()
	n := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
	current, _, _ := n.Current()
	require.Equal(t, kid, current)
	_, err := n.PublicForKID(context.Background(), kid)
	require.NoError(t, err)
}

// Recovering what an interrupted delete left is idempotent. A
// delete-intent marker is finished by the next rotation, which a retry after
// a lost response repeats without harm; a record with no blob is replaced by
// the holder that wrote the blob, and replacing it again changes nothing.
func TestOIDCSigningStore_LeftoverMetadataRecoveryIsIdempotent(t *testing.T) {
	for _, backend := range oidcRotationBackends {
		for _, leftover := range oidcLeftovers {
			if !leftover.marker {
				continue
			}
			t.Run(backend+"/"+leftover.name+"/repeat", func(t *testing.T) {
				t.Cleanup(dbxkms.Reset)
				kv, tx := oidcReplicatedKVOn(t, backend)
				a := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				oidcLeftoverRotation(t, kv, tx, leftover)

				// A peer's rotation finishes the delete; each later rotation
				// leaves the store in agreement too.
				b := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				for range 2 {
					prev, _, _ := b.Current()
					require.NoError(t, b.Rotate())
					kid, _, _ := b.Current()
					require.NotEqual(t, prev, kid)
					requireOIDCDeleteFinished(t, snapshotKV(t, kv))
					requireOIDCRecordAgrees(t, kv, tx, kid)
				}
				require.NoError(t, a.Refresh())
				latest, _, _ := b.Current()
				_, err := a.PublicForKID(context.Background(), latest)
				require.NoError(t, err)
			})

			t.Run(backend+"/"+leftover.name+"/lost response", func(t *testing.T) {
				t.Cleanup(dbxkms.Reset)
				kv, tx := oidcReplicatedKVOn(t, backend)
				a := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
				v1, _, _ := a.Current()
				next := oidcLeftoverRotation(t, kv, tx, leftover)

				// A peer's rotation finishes the delete, but the response to
				// the marker's removal is lost: the removal committed and
				// the peer does not know it.
				lossy := &oidcLostResponseTx{TransactionClient: tx, key: oidcSigningKeysPrefix + oidcKeyDeleteIntentPrefix + next.ID()}
				b := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, lossy)
				require.ErrorIs(t, b.Rotate(), errOIDCResponseLost)
				require.True(t, lossy.lost, "the marker's removal committed")
				requireOIDCRecordAgrees(t, kv, tx, v1)

				// The peer rotates again: the retry finds the delete
				// finished and completes the rotation.
				require.NoError(t, b.Rotate())
				v2, _, _ := b.Current()
				require.NotEqual(t, v1, v2)
				requireOIDCDeleteFinished(t, snapshotKV(t, kv))
				requireOIDCRecordAgrees(t, kv, tx, v2)
			})
		}

		t.Run(backend+"/repeat", func(t *testing.T) {
			t.Cleanup(dbxkms.Reset)
			kv, tx := oidcReplicatedKVOn(t, backend)
			a := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
			v1, _, _ := a.Current()
			next := oidcLeftoverRotation(t, kv, tx, oidcLeftoverRecordWithoutBlob)
			metaKey := oidcKeyMetadataPrefix + next.ID()

			// The holder writes the key's blob, and its first metadata Put
			// replaces the leftover.
			ctx, unlock := holdOIDCSigningRotation(t, kv)
			holder, err := newOIDCSigningServiceBackend(kv, tx)
			require.NoError(t, err)
			_, err = holder.GenerateECDSA(ctx, next)
			require.NoError(t, err)
			afterFirst := snapshotKV(t, kv)
			requireOIDCKeysAgree(t, afterFirst)
			meta, ok := afterFirst[oidcSigningKeysPrefix+metaKey]
			require.True(t, ok, "the recovery wrote the metadata")

			// It applies the same metadata Put again under the same lease,
			// as a retry would: the Put succeeds and changes nothing.
			keys, err := newOIDCKeyMaterialStore(kv, tx)
			require.NoError(t, err)
			require.NoError(t, keys.Put(ctx, metaKey, []byte(meta)))
			require.Equal(t, afterFirst, snapshotKV(t, kv))
			unlock()
			requireOIDCRecordAgrees(t, kv, tx, v1)

			// A full rotation from the peer, then a second one, succeed on
			// the recovered store, and each leaves it in agreement.
			b := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
			require.NoError(t, b.Rotate())
			v2, _, _ := b.Current()
			require.NotEqual(t, v1, v2)
			requireOIDCKeysAgree(t, snapshotKV(t, kv))
			requireOIDCRecordAgrees(t, kv, tx, v2)

			require.NoError(t, b.Rotate())
			v3, _, _ := b.Current()
			require.NotEqual(t, v2, v3)
			requireOIDCKeysAgree(t, snapshotKV(t, kv))
			requireOIDCRecordAgrees(t, kv, tx, v3)
			require.NoError(t, a.Refresh())
			_, err = a.PublicForKID(context.Background(), v3)
			require.NoError(t, err)
		})

		t.Run(backend+"/lost response", func(t *testing.T) {
			t.Cleanup(dbxkms.Reset)
			kv, tx := oidcReplicatedKVOn(t, backend)
			a := bootOIDCSigningServer(t, &Server{config: &config.Config{}}, kv, tx)
			v1, _, _ := a.Current()
			next := oidcLeftoverRotation(t, kv, tx, oidcLeftoverRecordWithoutBlob)
			blobKey := xkmsstorage.KeyPath(next.ID())
			metaKey := oidcKeyMetadataPrefix + next.ID()
			meta := snapshotKV(t, kv)[oidcSigningKeysPrefix+metaKey]

			// The holder writes the key's blob; its recovery metadata Put
			// commits, but the response is lost, so the holder does not
			// know it wrote.
			ctx, unlock := holdOIDCSigningRotation(t, kv)
			priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			blob, err := x509.MarshalPKCS8PrivateKey(priv)
			require.NoError(t, err)
			lossy, err := newOIDCKeyMaterialStore(kv, &oidcLostResponseTx{TransactionClient: tx, key: oidcSigningKeysPrefix + metaKey})
			require.NoError(t, err)
			require.NoError(t, lossy.Put(ctx, blobKey, blob))
			require.ErrorIs(t, lossy.Put(ctx, metaKey, []byte(meta)), errOIDCResponseLost)
			afterLost := snapshotKV(t, kv)
			requireOIDCKeysAgree(t, afterLost)

			// It retries the same Put twice under the same lease: once not
			// knowing the first committed, once after that retry
			// succeeded. Both succeed and change nothing.
			keys, err := newOIDCKeyMaterialStore(kv, tx)
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, keys.Put(ctx, metaKey, []byte(meta)))
				require.Equal(t, afterLost, snapshotKV(t, kv))
			}
			unlock()
			requireOIDCRecordAgrees(t, kv, tx, v1)
		})
	}
}
