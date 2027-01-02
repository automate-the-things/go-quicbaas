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
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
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

// createRoleless creates an active user of tenantID who holds no role.
func (f *passkeyFixture) createRoleless(t *testing.T, tenantID, name string) *iam.User {
	t.Helper()
	user, err := f.c.identityStore.CreateUser(context.Background(), tenantID, iam.CreateUserOptions{
		Username: name, Email: name + "@" + tenantID + ".example", Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	return user
}

// signedIn returns a context bound to tenantID with the identity a session of
// user, a user of that tenant, yields.
func (f *passkeyFixture) signedIn(t *testing.T, tenantID string, user *iam.User) context.Context {
	t.Helper()
	ctx := context.Background()
	bearer, _, err := f.c.oidcProvider.IssueSessionToken(ctx, iam.SessionIdentity{
		Subject: user.Username, UserID: user.ID, TenantID: tenantID, AuthMethod: "mtls",
	})
	require.NoError(t, err)
	claims, err := f.c.oidcProvider.ValidateAccessToken(ctx, bearer)
	require.NoError(t, err)
	require.Equal(t, user.ID, claims.UserID)
	return qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(ctx, claims.TenantID), auth.MarkTokenSubject(&qrdbsdk.Identity{
		Subject: claims.Subject, TenantID: claims.TenantID, ScopePermissions: claims.SCP,
	}, claims.UserID))
}

// inPasskeyTenant returns a context with a tenant and no caller, as the node's
// own ceremonies run in.
func inPasskeyTenant() context.Context {
	return qrdbsdk.ContextWithTenant(context.Background(), provisionTenantID)
}

// addPasskey runs the whole ceremony that adds the fixture's passkey to the
// account of userID, as the caller of ctx.
func (f *passkeyFixture) addPasskey(ctx context.Context, t *testing.T, tenantID string, userID uint64) {
	t.Helper()
	creation, sessionID, err := f.c.webauthnManager.Factory().BeginAddCredential(ctx, tenantID, userID)
	require.NoError(t, err)
	require.NoError(t, f.finishPasskey(ctx, t, tenantID, creation, sessionID))
}

// finishPasskey answers the ceremony sessionID with the fixture's passkey.
func (f *passkeyFixture) finishPasskey(ctx context.Context, t *testing.T, tenantID string, creation *protocol.CredentialCreation, sessionID string) error {
	t.Helper()
	encoded, err := json.Marshal(creation)
	require.NoError(t, err)
	var options map[string]interface{}
	require.NoError(t, json.Unmarshal(encoded, &options))
	answer, err := json.Marshal(f.key.register(options))
	require.NoError(t, err)
	parsed, err := protocol.ParseCredentialCreationResponseBytes(answer)
	require.NoError(t, err)
	verified, err := f.c.webauthnManager.Factory().VerifyAttestationChain(ctx, parsed)
	require.NoError(t, err)
	_, _, err = f.relyingParty(t, tenantID).FinishRegistration(verified, sessionID, parsed)
	return err
}

// TestWebAuthnFactory_SignedInUserAddsAndListsOwnPasskeys finishes the ceremony
// as the owner. The owner's role lets go-qrdb answer for the user record, and
// holds no permission on the index passkeys are listed by.
func TestWebAuthnFactory_SignedInUserAddsAndListsOwnPasskeys(t *testing.T) {
	f := newPasskeyFixture(t)
	resp := f.provisionPasskeyTenant(t, provisionTenantID)
	owner, err := f.c.identityStore.CreateUser(context.Background(), provisionTenantID, iam.CreateUserOptions{
		Username: "carol", Email: "carol@acme.example",
		Lifecycle: iam.LifecycleActive, Roles: []string{resp.AdminRoleID},
	})
	require.NoError(t, err)
	ctx := f.signedIn(t, provisionTenantID, owner)
	svc := f.relyingParty(t, provisionTenantID)
	handle := xkmswebauthn.HandleFromUserID(owner.ID)

	f.addPasskey(ctx, t, provisionTenantID, owner.ID)
	creds, err := svc.GetCredentials(ctx, handle)
	require.NoError(t, err)
	require.Len(t, creds, 1)
	assert.Equal(t, f.key.cred.ID, creds[0].ID)
	assert.Equal(t, handle, creds[0].UserID)
	listed, err := f.c.webauthnManager.ListCredentials(ctx, provisionTenantID, owner.Email)
	require.NoError(t, err)
	assert.Len(t, listed, 1)
}

// TestWebAuthnFactory_UserWithoutARole lists the caller's own passkeys, which
// takes no permission. Adding one reads the user record and deleting one reads
// the login factors. Both are go-qrdb's records, so go-qrdb decides, and it
// refuses a caller without a role; nothing is changed then.
func TestWebAuthnFactory_UserWithoutARole(t *testing.T) {
	f := newPasskeyFixture(t)
	f.provisionPasskeyTenant(t, provisionTenantID)
	alice := f.createRoleless(t, provisionTenantID, "alice")
	f.addPasskey(inPasskeyTenant(), t, provisionTenantID, alice.ID)
	ctx := f.signedIn(t, provisionTenantID, alice)
	svc := f.relyingParty(t, provisionTenantID)

	creds, err := svc.GetCredentials(ctx, xkmswebauthn.HandleFromUserID(alice.ID))
	require.NoError(t, err)
	require.Len(t, creds, 1)
	assert.Equal(t, f.key.cred.ID, creds[0].ID)

	var denied *qrdbsdk.PermissionDeniedError
	_, _, err = f.c.webauthnManager.Factory().BeginAddCredential(ctx, provisionTenantID, alice.ID)
	require.ErrorAs(t, err, &denied, "the user record")
	require.ErrorAs(t, svc.DeleteCredential(ctx, f.key.cred.ID), &denied, "the login factors")
	assert.Equal(t, [][]byte{f.key.cred.ID}, f.credentialIDs(t, provisionTenantID, alice.ID))
}

// TestWebAuthnFactory_SecondUserReachesNoOtherUsersPasskey calls as another
// user of the same tenant, who learns nothing about which passkeys exist.
func TestWebAuthnFactory_SecondUserReachesNoOtherUsersPasskey(t *testing.T) {
	f := newPasskeyFixture(t)
	f.provisionPasskeyTenant(t, provisionTenantID)
	alice := f.createRoleless(t, provisionTenantID, "alice")
	f.addPasskey(inPasskeyTenant(), t, provisionTenantID, alice.ID)
	bob := f.createRoleless(t, provisionTenantID, "bob")
	ctx := f.signedIn(t, provisionTenantID, bob)
	svc := f.relyingParty(t, provisionTenantID)

	own, err := svc.GetCredentials(ctx, xkmswebauthn.HandleFromUserID(bob.ID))
	require.NoError(t, err)
	assert.Empty(t, own, "the caller's own list holds no other user's passkey")
	creds, err := svc.GetCredentials(ctx, xkmswebauthn.HandleFromUserID(alice.ID))
	require.Error(t, err, "read by user")
	assert.Empty(t, creds)
	listed, err := f.c.webauthnManager.ListCredentials(ctx, provisionTenantID, alice.Email)
	require.Error(t, err, "listed by email")
	assert.Empty(t, listed)
	require.Error(t, f.c.webauthnManager.DeleteCredential(ctx, provisionTenantID, alice.Email, f.key.credentialID()))

	existing := svc.DeleteCredential(ctx, f.key.cred.ID)
	require.ErrorIs(t, existing, xkmswebauthn.ErrCredentialNotFound, "deleted by credential ID")
	missing := svc.DeleteCredential(ctx, []byte("no such passkey"))
	require.ErrorIs(t, missing, xkmswebauthn.ErrCredentialNotFound)
	assert.Equal(t, missing.Error(), existing.Error(), "the answer does not tell whether the passkey exists")
	assert.Equal(t, [][]byte{f.key.cred.ID}, f.credentialIDs(t, provisionTenantID, alice.ID))
}

// TestWebAuthnFactory_OwnerIsAUserOfTheTenant refuses identities that carry
// the owner's account number or name and are not the owner.
func TestWebAuthnFactory_OwnerIsAUserOfTheTenant(t *testing.T) {
	f := newPasskeyFixture(t)
	f.provisionPasskeyTenant(t, provisionTenantID)
	alice := f.createRoleless(t, provisionTenantID, "alice")
	f.addPasskey(inPasskeyTenant(), t, provisionTenantID, alice.ID)
	svc := f.relyingParty(t, provisionTenantID)

	for name, identity := range map[string]*qrdbsdk.Identity{
		"the same account number in another tenant": auth.MarkTokenSubject(
			&qrdbsdk.Identity{Subject: alice.Username, TenantID: otherPasskeyTenant}, alice.ID),
		"a tenant and no resolved account": {Subject: alice.Username, TenantID: provisionTenantID},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := qrdbsdk.WithIdentity(context.Background(), identity)
			creds, err := svc.GetCredentials(ctx, xkmswebauthn.HandleFromUserID(alice.ID))
			require.Error(t, err)
			assert.Empty(t, creds)
			require.Error(t, svc.DeleteCredential(ctx, f.key.cred.ID))
			assert.Equal(t, [][]byte{f.key.cred.ID}, f.credentialIDs(t, provisionTenantID, alice.ID))
		})
	}
}

// revocation is one passkey revocation a deletion asked for.
type revocation struct {
	email   string
	revoked int
	err     error
}

// revocationRecorder is the node's own passkey revocation, recording what each
// call removed.
type revocationRecorder struct {
	iam.WebAuthnCredentialReaper
	mu    sync.Mutex
	calls []revocation
}

func (r *revocationRecorder) DeleteCredentials(ctx context.Context, tenantID, email string) (int, error) {
	revoked, err := r.WebAuthnCredentialReaper.DeleteCredentials(ctx, tenantID, email)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, revocation{email: email, revoked: revoked, err: err})
	return revoked, err
}

// recordRevocations puts a recorder in front of the revocation the node's user
// and tenant deletions run.
func (f *passkeyFixture) recordRevocations(t *testing.T) *revocationRecorder {
	t.Helper()
	rec := &revocationRecorder{WebAuthnCredentialReaper: f.c.webauthnManager}
	tenants, ok := f.c.tenantManager.(*iam.DefaultTenantManager)
	require.True(t, ok)
	tenants.SetWebAuthnCredentialReaper(rec)
	f.c.identityStore.SetWebAuthnCredentialReaper(rec)
	return rec
}

// deleteAs sends DELETE path to the node with a session of user, a user of
// tenantID, and returns the status and the body.
func (f *passkeyFixture) deleteAs(t *testing.T, tenantID string, user *iam.User, path string) (int, []byte) {
	t.Helper()
	bearer, _, err := f.c.oidcProvider.IssueSessionToken(context.Background(), iam.SessionIdentity{
		Subject: user.Username, UserID: user.ID, TenantID: tenantID, AuthMethod: "mtls",
	})
	require.NoError(t, err)
	return f.n.send(t, http.MethodDelete, path, nil, http.Header{"Authorization": {"Bearer " + bearer}})
}

// TestTenantDelete_RevokesThePasskeysOfItsUsers deletes a tenant through the
// node's REST listener: another tenant's administrator is refused and changes
// nothing, and the system administrator's delete succeeds and revokes the
// passkey the tenant's user holds.
func TestTenantDelete_RevokesThePasskeysOfItsUsers(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	owner := f.provisionPasskeyTenant(t, provisionTenantID)
	f.enrollInvited(t, provisionTenantID, owner)
	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, owner.AdminUserID)
	require.NoError(t, err)
	resp := f.provisionPasskeyTenant(t, otherPasskeyTenant)
	stranger, err := f.c.identityStore.CreateUser(ctx, otherPasskeyTenant, iam.CreateUserOptions{
		Username: "mallory", Email: "mallory@globex.example",
		Lifecycle: iam.LifecycleActive, Roles: []string{resp.AdminRoleID},
	})
	require.NoError(t, err)
	system, err := f.c.identityStore.GetUserByEmail(ctx, qrdbsdk.SystemTenantID, "admin@system.qrdb.local")
	require.NoError(t, err)
	rec := f.recordRevocations(t)
	path := "/api/v1/tenants/" + provisionTenantID

	status, body := f.deleteAs(t, otherPasskeyTenant, stranger, path)
	require.Equal(t, http.StatusForbidden, status, "%s", body)
	assert.Empty(t, rec.calls)
	assert.Equal(t, [][]byte{f.key.cred.ID}, f.credentialIDs(t, provisionTenantID, admin.ID))

	status, body = f.deleteAs(t, qrdbsdk.SystemTenantID, system, path)
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status, "%s", body)
	assert.Equal(t, []revocation{{email: admin.Email, revoked: 1}}, rec.calls)
	_, err = f.c.tenantManager.GetTenant(ctx, provisionTenantID)
	require.Error(t, err, "the tenant is gone")
}

// TestUserDelete_RevokesThePasskeysOfTheUser deletes a user through the node's
// REST listener as the tenant's administrator, who may delete users and holds
// no permission on the records passkeys are kept in.
func TestUserDelete_RevokesThePasskeysOfTheUser(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	resp := f.provisionPasskeyTenant(t, provisionTenantID)
	bob, err := f.c.identityStore.CreateUser(ctx, provisionTenantID, iam.CreateUserOptions{
		Username: "bob", Email: "bob@acme.example", Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	writeLegacyPasskey(t, f.inProcess(t), bob.ID, []byte("bob's passkey"))
	f.enrollInvited(t, provisionTenantID, resp)
	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, resp.AdminUserID)
	require.NoError(t, err)
	rec := f.recordRevocations(t)
	path := fmt.Sprintf("%s%d", tenantUsersPath(provisionTenantID), bob.ID)

	status, body := f.deleteAs(t, provisionTenantID, bob, path)
	require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, status, "%s", body)
	assert.Empty(t, rec.calls)

	status, body = f.deleteAs(t, provisionTenantID, admin, path)
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, status, "%s", body)
	assert.Equal(t, []revocation{{email: bob.Email, revoked: 1}}, rec.calls)
	assert.Empty(t, f.credentialIDs(t, provisionTenantID, bob.ID))
	assert.Len(t, f.credentialIDs(t, provisionTenantID, admin.ID), 1, "nobody else's passkey is touched")
}
