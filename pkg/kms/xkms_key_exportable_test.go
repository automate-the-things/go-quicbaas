package kms

import (
	"context"
	"fmt"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/require"
)

// exportableRecordExists reports whether the backend holds an exportability
// record for keyID stored under algorithm.
func exportableRecordExists(t *testing.T, ctx context.Context, kb *XKMSBackend, store xkmssdk.StorageBackend, keyID, algorithm string) bool {
	t.Helper()
	identity := kb.xkmsKeyIdentity(kb.xkmsKeyAttributes(keyID, algorithm))
	ok, err := store.Exists(ctx, xkmsKeyExportableRecord(identity))
	require.NoError(t, err)
	return ok
}

// TestXKMSBackend_KeyExportableSurvivesRestart proves the exportability an
// import asked for is what KeyExportable reports, on the backend that
// imported the key and on a second backend over the same store, as after a
// restart: go-xkms cannot report it for the keys this backend writes.
func TestXKMSBackend_KeyExportableSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)

	for _, exportable := range []bool{true, false} {
		id := fmt.Sprintf("tenant/acme/exportable-%t", exportable)
		_, err := kb.ImportKey(ctx, id, make([]byte, 32), AlgAES256GCM, map[string]interface{}{"exportable": exportable})
		require.NoError(t, err)

		got, err := kb.KeyExportable(ctx, id)
		require.NoError(t, err)
		require.Equal(t, exportable, got)
	}

	restarted := newOwnerTestBackend(t, ctx, store)
	for _, exportable := range []bool{true, false} {
		id := fmt.Sprintf("tenant/acme/exportable-%t", exportable)
		got, err := restarted.KeyExportable(ctx, id)
		require.NoError(t, err)
		require.Equal(t, exportable, got, "the record must answer after a restart, not the metadata cache")
	}
}

// TestXKMSBackend_ImportKey_ClaimFailureDropsExportableRecord proves a key
// rolled back because its ownership claim failed leaves no exportability
// record behind.
func TestXKMSBackend_ImportKey_ClaimFailureDropsExportableRecord(t *testing.T) {
	ctx := context.Background()
	store := &failOwnerPutStore{StorageBackend: newKeyNameGuardXKMS(t)}
	kb := newOwnerTestBackend(t, ctx, store)
	const id = "tenant/acme/import-exportable"

	store.fails.Store(1)
	_, err := kb.ImportKey(ctx, id, make([]byte, 32), AlgAES256GCM, map[string]interface{}{"exportable": true})
	var ownErr *XKMSKeyOwnershipError
	require.ErrorAs(t, err, &ownErr)
	require.False(t, exportableRecordExists(t, ctx, kb, store, id, AlgAES256GCM),
		"a rolled-back import must not leave an exportability record")
}

// TestXKMSBackend_DeleteKeyDropsExportableRecord proves deleting a key drops
// its exportability record, so a later key under the same name starts from
// its own.
func TestXKMSBackend_DeleteKeyDropsExportableRecord(t *testing.T) {
	ctx := context.Background()
	store := newKeyNameGuardXKMS(t)
	kb := newOwnerTestBackend(t, ctx, store)
	const id = "tenant/acme/delete-exportable"

	_, err := kb.ImportKey(ctx, id, make([]byte, 32), AlgAES256GCM, map[string]interface{}{"exportable": true})
	require.NoError(t, err)
	require.True(t, exportableRecordExists(t, ctx, kb, store, id, AlgAES256GCM))

	require.NoError(t, kb.DeleteKey(ctx, id))
	require.False(t, exportableRecordExists(t, ctx, kb, store, id, AlgAES256GCM),
		"a deleted key must not leave an exportability record")
}
