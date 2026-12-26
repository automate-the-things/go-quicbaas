// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package iam

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/webauthnstores"
)

const ownPasskeyTenant = "acme"

// deniedCredentials refuses every read a principal makes, as go-qrdb does for
// a user without a role.
type deniedCredentials struct {
	xkmssdk.WebAuthnCredentialStore
}

func (s deniedCredentials) GetByCredentialID(ctx context.Context, credID []byte) (*xkmssdk.WebAuthnCredential, error) {
	if qrdbsdk.IdentityFromContext(ctx) != nil {
		return nil, &qrdbsdk.PermissionDeniedError{}
	}
	return s.WebAuthnCredentialStore.GetByCredentialID(ctx, credID)
}

// ownPasskeyStore returns a tenant's passkey store with two users, and a
// passkey that belongs to the first.
func ownPasskeyStore(t *testing.T, credID []byte) (store *webAuthnTenantCredentials, owner, second uint64) {
	t.Helper()
	ctx := context.Background()
	stores := webauthnstores.NewTenantStores(t, ownPasskeyTenant)
	ids := make([]uint64, 0, 2)
	for _, name := range []string{"alice", "bob"} {
		user, err := stores.Users.Create(ctx, name+"@acme.example", name)
		require.NoError(t, err)
		ids = append(ids, binary.BigEndian.Uint64(user.WebAuthnID()))
	}
	require.NotEqual(t, ids[0], ids[1])
	require.NoError(t, stores.Credentials.Save(ctx, testCredential(ids[0], credID)))
	return &webAuthnTenantCredentials{
		WebAuthnCredentialStore: deniedCredentials{stores.Credentials},
		users:                   stores.Users,
		clients:                 webAuthnTenantClients{inProcess: dummyQRDBClient, tenantID: ownPasskeyTenant},
	}, ids[0], ids[1]
}

func asPasskeyUser(userID uint64) context.Context {
	return qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject: "user", UserID: userID, TenantID: ownPasskeyTenant,
	})
}

// storedOwner reads the owner of the stored passkey as the node does.
func storedOwner(t *testing.T, store *webAuthnTenantCredentials, credID []byte) []byte {
	t.Helper()
	cred, err := store.WebAuthnCredentialStore.GetByCredentialID(context.Background(), credID)
	require.NoError(t, err)
	return cred.UserID
}

func TestWebAuthnTenantCredentials_UpdateKeepsTheOwner(t *testing.T) {
	credID := []byte("alice's passkey")
	store, owner, second := ownPasskeyStore(t, credID)
	ctx := asPasskeyUser(owner)

	moved := testCredential(second, credID)
	require.ErrorIs(t, store.Update(ctx, moved), xkmswebauthn.ErrCredentialOwnerMismatch)
	require.ErrorIs(t, store.UpdateSignCount(ctx, moved, 0), xkmswebauthn.ErrCredentialOwnerMismatch)
	assert.Equal(t, testUserHandle(owner), storedOwner(t, store, credID))

	require.NoError(t, store.Update(ctx, testCredential(owner, credID)), "the owner's own update passes")
}

func TestWebAuthnTenantCredentials_SecondUserChangesNoOtherUsersPasskey(t *testing.T) {
	credID := []byte("alice's passkey")
	store, owner, second := ownPasskeyStore(t, credID)
	ctx := asPasskeyUser(second)

	for name, id := range map[string][]byte{"a stored passkey": credID, "no passkey": []byte("no such passkey")} {
		t.Run(name, func(t *testing.T) {
			_, err := store.GetByCredentialID(ctx, id)
			assert.Equal(t, xkmswebauthn.ErrCredentialNotFound, err, "read")
			for _, named := range []uint64{owner, second} {
				cred := testCredential(named, id)
				assert.Equal(t, xkmswebauthn.ErrCredentialNotFound, store.Update(ctx, cred), "update")
				assert.Equal(t, xkmswebauthn.ErrCredentialNotFound, store.UpdateSignCount(ctx, cred, 0), "sign counter")
			}
			assert.Equal(t, xkmswebauthn.ErrCredentialNotFound, store.Delete(ctx, id), "delete")
		})
	}
	assert.Equal(t, testUserHandle(owner), storedOwner(t, store, credID))
}
