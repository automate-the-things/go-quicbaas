//go:build rest && !integration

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

package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// legacyPasskeyPrefix is the keyspace an earlier version kept every tenant's
// passkeys in.
const legacyPasskeyPrefix = "__xkms:webauthn/credentials/"

const otherPasskeyTenant = "globex"

// provisionPasskeyTenant provisions tenantID with an invited administrator.
func (f *passkeyFixture) provisionPasskeyTenant(t *testing.T, tenantID string) *service.IAMProvisionTenantResponse {
	t.Helper()
	req := inviteRequest()
	req.TenantID = tenantID
	resp, err := f.p.Provision(context.Background(), req)
	require.NoError(t, err)
	return resp
}

// relyingParty opens tenantID's WebAuthn service, as its first ceremony does.
func (f *passkeyFixture) relyingParty(t *testing.T, tenantID string) *xkmssdk.WebAuthnService {
	t.Helper()
	svc, err := f.c.webauthnManager.Factory().ServiceFor(context.Background(), tenantID)
	require.NoError(t, err)
	return svc
}

// credentialIDs lists the passkeys tenantID's relying party holds for userID.
func (f *passkeyFixture) credentialIDs(t *testing.T, tenantID string, userID uint64) [][]byte {
	t.Helper()
	creds, err := f.relyingParty(t, tenantID).GetCredentials(context.Background(), xkmswebauthn.HandleFromUserID(userID))
	require.NoError(t, err)
	ids := make([][]byte, 0, len(creds))
	for _, cred := range creds {
		ids = append(ids, cred.ID)
	}
	return ids
}

// inProcess is a client over the node's services that checks no caller, for
// writing and reading the records an earlier version left.
func (f *passkeyFixture) inProcess(t *testing.T) *qrdbsdk.Client {
	t.Helper()
	client, err := newWebAuthnInProcessClient(f.node)
	require.NoError(t, err)
	require.NotNil(t, client)
	return client
}

// enrollInvited registers the fixture's passkey for the invited admin.
func (f *passkeyFixture) enrollInvited(t *testing.T, tenantID string, resp *service.IAMProvisionTenantResponse) {
	t.Helper()
	ctx := context.Background()
	activation := f.restActivation(t)
	options, err := activation.ActivateFIDO2Begin(ctx, tenantID, resp.InviteToken)
	require.NoError(t, err)
	_, err = activation.ActivateFIDO2Finish(ctx, tenantID, resp.InviteToken, f.key.register(options))
	require.NoError(t, err)
}

// writeLegacyPasskey stores a passkey the way an earlier version did and
// returns its key.
func writeLegacyPasskey(t *testing.T, client *qrdbsdk.Client, userID uint64, credID []byte) string {
	t.Helper()
	blob, err := json.Marshal(&xkmswebauthn.Credential{
		ID:              credID,
		UserID:          xkmswebauthn.HandleFromUserID(userID),
		PublicKey:       []byte("cose public key"),
		AttestationType: "packed",
		CreatedAt:       time.Now().UTC(),
	})
	require.NoError(t, err)
	key := legacyPasskeyPrefix + base64.RawURLEncoding.EncodeToString(credID)
	require.NoError(t, client.KV().Put(context.Background(), key, blob))
	return key
}

func TestWebAuthnFactory_CarriesOverThePasskeysOfAnEarlierVersion(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	other := f.provisionPasskeyTenant(t, otherPasskeyTenant)
	client := f.inProcess(t)
	credID := []byte("an earlier version's passkey")
	key := writeLegacyPasskey(t, client, owner.AdminUserID, credID)
	unreadable := legacyPasskeyPrefix + "unreadable"
	require.NoError(t, client.KV().Put(ctx, unreadable, []byte("not a passkey")))

	// Another tenant's store opens first: the passkey is not its own.
	assert.Empty(t, f.credentialIDs(t, otherPasskeyTenant, other.AdminUserID))
	assert.Empty(t, f.credentialIDs(t, otherPasskeyTenant, owner.AdminUserID))
	kept, err := client.KV().Exists(ctx, key)
	require.NoError(t, err)
	assert.True(t, kept, "another tenant's passkey stays where it is")

	// Its own tenant's store finds it, even beside a record nobody can read.
	assert.Equal(t, [][]byte{credID}, f.credentialIDs(t, provisionTenantID, owner.AdminUserID))
	kept, err = client.KV().Exists(ctx, key)
	require.NoError(t, err)
	assert.False(t, kept, "the passkey has moved")
	kept, err = client.KV().Exists(ctx, unreadable)
	require.NoError(t, err)
	assert.True(t, kept, "an unreadable record is never dropped")
	assert.Empty(t, f.credentialIDs(t, otherPasskeyTenant, owner.AdminUserID))
}

func TestWebAuthnFactory_CarriesOverPasskeysWhenAUserOpensTheStore(t *testing.T) {
	f := newPasskeyFixture(t)
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	credID := []byte("an earlier version's passkey")
	writeLegacyPasskey(t, f.inProcess(t), owner.AdminUserID, credID)

	// Opening the store carries passkeys over for the tenant, not for the
	// user whose call happens to open it, nor for as long as that call lasts.
	ctx, cancel := context.WithCancel(qrdbsdk.WithIdentity(context.Background(),
		&qrdbsdk.Identity{Subject: "mallory", TenantID: otherPasskeyTenant}))
	cancel()
	_, err := f.c.webauthnManager.Factory().ServiceFor(ctx, provisionTenantID)
	require.NoError(t, err)
	assert.Equal(t, [][]byte{credID}, f.credentialIDs(t, provisionTenantID, owner.AdminUserID))
}

func TestWebAuthnFactory_PasskeyIsFoundOnlyInItsTenant(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	f.provisionPasskeyTenant(t, otherPasskeyTenant)
	f.enrollInvited(t, provisionTenantID, owner)
	credID := f.key.cred.ID

	assert.Equal(t, [][]byte{credID}, f.credentialIDs(t, provisionTenantID, owner.AdminUserID), "found by user")
	assert.Empty(t, f.credentialIDs(t, otherPasskeyTenant, owner.AdminUserID), "another tenant finds none by user")
	err := f.relyingParty(t, otherPasskeyTenant).DeleteCredential(ctx, credID)
	require.ErrorIs(t, err, xkmswebauthn.ErrCredentialNotFound, "another tenant finds none by credential ID")
	assert.Equal(t, [][]byte{credID}, f.credentialIDs(t, provisionTenantID, owner.AdminUserID))

	require.NoError(t, f.relyingParty(t, provisionTenantID).DeleteCredential(ctx, credID), "found by credential ID")
	assert.Empty(t, f.credentialIDs(t, provisionTenantID, owner.AdminUserID))
}

func TestWebAuthnFactory_PrincipalOfAnotherTenantIsRefused(t *testing.T) {
	f := newPasskeyFixture(t)
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	other := f.provisionPasskeyTenant(t, otherPasskeyTenant)
	f.enrollInvited(t, provisionTenantID, owner)
	handle := xkmswebauthn.HandleFromUserID(owner.AdminUserID)
	svc := f.relyingParty(t, provisionTenantID)

	foreign := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{
		Subject: "mallory", UserID: other.AdminUserID, TenantID: otherPasskeyTenant, Roles: []string{other.AdminRoleID},
	})
	creds, err := svc.GetCredentials(foreign, handle)
	require.Error(t, err, "a principal of another tenant reads no passkey")
	assert.Empty(t, creds)
	require.Error(t, svc.DeleteCredential(foreign, f.key.cred.ID), "nor deletes one")
	assert.Equal(t, [][]byte{f.key.cred.ID}, f.credentialIDs(t, provisionTenantID, owner.AdminUserID))
}

func TestWebAuthnInProcessClient_RefusesACallCarryingAPrincipal(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := qrdbsdk.WithIdentity(context.Background(), &qrdbsdk.Identity{Subject: "alice", TenantID: provisionTenantID})
	_, err := f.inProcess(t).KV().Get(ctx, "any")
	var refused *InProcessPrincipalError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "alice", refused.Subject)
}

// TestWebAuthnFactory_SignedInUserAddsAPasskey runs a signed-in user's own
// ceremony as that user, on the node's client, with the identity the user's
// bearer token yields.
func TestWebAuthnFactory_SignedInUserAddsAPasskey(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	f.enrollInvited(t, provisionTenantID, owner)
	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, owner.AdminUserID)
	require.NoError(t, err)
	session, err := f.restLogin(t, provisionTenantID, admin.Email)
	require.NoError(t, err)
	claims, err := f.c.oidcProvider.ValidateAccessToken(ctx, session.Bearer)
	require.NoError(t, err)

	signedIn := qrdbsdk.WithIdentity(ctx, auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: claims.Subject, TenantID: claims.TenantID, ScopePermissions: claims.SCP,
	}, claims.UserID))
	options, _, err := f.c.webauthnManager.Factory().BeginAddCredential(signedIn, provisionTenantID, owner.AdminUserID)
	require.NoError(t, err)
	assert.Len(t, options.Response.CredentialExcludeList, 1, "the ceremony read the user's existing passkey")
}
