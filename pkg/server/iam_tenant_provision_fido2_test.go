//go:build rest && !integration

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"
	webauthncbor "github.com/go-webauthn/webauthn/protocol/webauthncbor"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// passkeyRPID and passkeyOrigin are the relying party the invited admin's
// browser would talk to.
const (
	passkeyRPID   = "localhost"
	passkeyOrigin = "https://localhost"
)

// passkeyAAGUID is the authenticator model the invited admin enrolls. It is
// allowlisted, and its batch certificate chains to the fixture's root, so the
// passkey proves hardware as an administrative credential must.
var passkeyAAGUID = []byte{
	0x51, 0x7a, 0x0c, 0x36, 0x2d, 0x4e, 0x46, 0x9b,
	0x8f, 0x13, 0x77, 0xa1, 0x06, 0xc2, 0xd4, 0x58,
}

// passkeyFixture composes the invite-mode provisioner, the WebAuthn invite
// activation and the login ceremony on a node booted the way the daemon boots
// (startLoginNode): require_authz on, the relying party configured as an
// operator configures it, and the ceremony's REST routes served by the node.
type passkeyFixture struct {
	srv  *Server
	n    *startedLoginNode
	node *qrdbnode.Node
	c    *iamComponents
	p    *tenantProvisioner
	key  *passkeyAuthenticator
}

func newPasskeyFixture(t *testing.T) *passkeyFixture {
	t.Helper()
	key, root := newPasskeyAuthenticator(t)
	dir := t.TempDir()
	rootsFile := filepath.Join(dir, "fido-roots.pem")
	require.NoError(t, os.WriteFile(rootsFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}), 0o600))
	allowlistFile := filepath.Join(dir, "aaguid-allowlist.json")
	require.NoError(t, os.WriteFile(allowlistFile,
		[]byte(`[{"aaguid": "`+hex.EncodeToString(passkeyAAGUID)+`", "name": "Test Authenticator"}]`), 0o600))

	n := startLoginNode(t, func(cfg *config.Config) {
		cfg.IAM.WebAuthn.RPID = passkeyRPID
		cfg.IAM.WebAuthn.RPDisplayName = "QuicBaaS Test"
		cfg.IAM.WebAuthn.RPOrigins = []string{passkeyOrigin}
		cfg.IAM.WebAuthn.Timeout = "1m"
		cfg.IAM.WebAuthn.AttestationRootsFile = rootsFile
		cfg.IAM.WebAuthn.Assurance = "hardware"
		cfg.IAM.AAGUID.Mode = "enforce"
		cfg.IAM.AAGUID.AllowlistFile = allowlistFile
	})
	c, ok := n.srv.iamComponents.(*iamComponents)
	require.True(t, ok, "the node attached its IAM components")
	return &passkeyFixture{srv: n.srv, n: n, node: n.srv.qrdbNode, c: c, p: n.srv.newTenantProvisioner(c), key: key}
}

// restActivation drives the invite activation ceremony through the REST
// routes the node serves (POST /api/v1/iam/{tenant_id}/invites/{token}/
// activate/fido2/begin and /finish), as the invited admin's browser does.
func (f *passkeyFixture) restActivation(t *testing.T) restInviteActivation {
	t.Helper()
	return restInviteActivation{t: t, n: f.n}
}

// restInviteActivation is the REST client side of the invite activation.
type restInviteActivation struct {
	t *testing.T
	n *startedLoginNode
}

// restCallError is a non-200 answer from the node, with its status and body.
type restCallError struct {
	Path   string
	Status int
	Body   string
}

func (e *restCallError) Error() string {
	return fmt.Sprintf("POST %s answered %d: %s", e.Path, e.Status, e.Body)
}

func (a restInviteActivation) post(tenantID, token, step string, body any) ([]byte, error) {
	a.t.Helper()
	path := "/api/v1/iam/" + url.PathEscape(tenantID) + "/invites/" + url.PathEscape(token) + "/activate/fido2/" + step
	status, data := a.n.postJSON(a.t, path, body, nil)
	if status != http.StatusOK {
		return nil, &restCallError{Path: path, Status: status, Body: string(data)}
	}
	return data, nil
}

func (a restInviteActivation) ActivateFIDO2Begin(_ context.Context, tenantID, token string) (map[string]interface{}, error) {
	a.t.Helper()
	data, err := a.post(tenantID, token, "begin", nil)
	if err != nil {
		return nil, err
	}
	var options map[string]interface{}
	require.NoError(a.t, json.Unmarshal(data, &options), string(data))
	return options, nil
}

func (a restInviteActivation) ActivateFIDO2Finish(_ context.Context, tenantID, token string, credential map[string]interface{}) (*service.InviteActivation, error) {
	a.t.Helper()
	data, err := a.post(tenantID, token, "finish", map[string]any{"credential": credential})
	if err != nil {
		return nil, err
	}
	var resp struct {
		UserID uint64 `json:"user_id,string"`
	}
	require.NoError(a.t, json.Unmarshal(data, &resp), string(data))
	return &service.InviteActivation{UserID: resp.UserID}, nil
}

// restLogin runs the unified login ceremony through the REST routes the node
// serves, POST /api/v1/auth/login/begin and /finish: qrdb opens the WebAuthn
// challenge through the tenant's relying party, the passkey asserts, and qrdb
// verifies it and mints the session bearer.
func (f *passkeyFixture) restLogin(t *testing.T, tenantID, email string) (*service.FinishLoginResult, error) {
	t.Helper()
	const beginPath, finishPath = "/api/v1/auth/login/begin", "/api/v1/auth/login/finish"
	status, data := f.n.postJSON(t, beginPath, map[string]string{
		"type":      string(qrdbtransport.FactorTypeFIDO2),
		"hint":      email,
		"tenant_id": tenantID,
	}, nil)
	if status != http.StatusOK {
		return nil, &restCallError{Path: beginPath, Status: status, Body: string(data)}
	}
	var begin struct {
		SessionID         string            `json:"session_id"`
		ChallengeMetadata map[string]string `json:"challenge_metadata"`
	}
	require.NoError(t, json.Unmarshal(data, &begin), string(data))

	// The fido2 factor is enrolled and indexed by the raw credential ID, so
	// that is the lookup key, as the CLI sends it; the verifier binds the
	// factor by the credential it verified, so no credential ID travels in
	// the metadata.
	status, data = f.n.postJSON(t, finishPath, map[string]any{
		"session_id": begin.SessionID,
		"type":       string(qrdbtransport.FactorTypeFIDO2),
		"lookup_key": append([]byte(nil), f.key.cred.ID...),
		"signature":  []byte(f.key.assert(begin.ChallengeMetadata["options"])),
		"method_metadata": map[string]string{
			"session_id": begin.ChallengeMetadata["session_id"],
		},
	}, nil)
	if status != http.StatusOK {
		return nil, &restCallError{Path: finishPath, Status: status, Body: string(data)}
	}
	var finish struct {
		Bearer string `json:"bearer"`
	}
	require.NoError(t, json.Unmarshal(data, &finish), string(data))
	return &service.FinishLoginResult{FinishLoginResponse: &qrdbtransport.FinishLoginResponse{Bearer: finish.Bearer}}, nil
}

// deleteUsers asks the policy enforcement point whether a principal may
// delete users in target, the Admin-only permission behind DELETE
// /api/v1/tenants/{tenant_id}/users/{user_id}/webauthn/credentials/{credential_id}
// (revoking another user's passkey). The request pipeline binds the target
// tenant to the context before authorizing; so does this.
func (f *passkeyFixture) deleteUsers(ctx context.Context, target, subject, tenantID string, roles []string) error {
	principal := &iam.Subject{ID: subject, TenantID: tenantID, Roles: roles}
	return newQRDBPEPRBACAuthorizer(f.srv).Authorize(qrdbsdk.ContextWithTenant(ctx, target), principal, "users", "delete")
}

// login runs the unified login ceremony the /api/v1/auth/login routes serve:
// qrdb opens the WebAuthn challenge through the tenant's relying party, the
// passkey asserts, and qrdb verifies it and mints the session bearer.
func (f *passkeyFixture) login(ctx context.Context, tenantID, email string) (*service.FinishLoginResult, error) {
	login := service.NewLoginService(f.node.Client().Login())
	// The login runs inside the tenant it signs in to: go-qrdb refuses a
	// caller outside the tenant reading its user.
	ctx = qrdbsdk.ContextWithTenant(ctx, tenantID)
	begin, err := login.BeginLogin(ctx, &qrdbtransport.BeginLoginRequest{
		Type:     qrdbtransport.FactorTypeFIDO2,
		Hint:     email,
		TenantID: tenantID,
	})
	if err != nil {
		return nil, err
	}
	// The factor is stored by the raw credential ID, and the verifier binds it
	// by the credential go-webauthn verified, so no credential_id travels in
	// the metadata.
	return login.FinishLogin(ctx, &qrdbtransport.FinishLoginRequest{
		SessionID: begin.SessionID,
		Type:      qrdbtransport.FactorTypeFIDO2,
		LookupKey: append([]byte(nil), f.key.cred.ID...),
		Signature: []byte(f.key.assert(begin.ChallengeMetadata["options"])),
		MethodMetadata: map[string]string{
			"session_id": begin.ChallengeMetadata["session_id"],
		},
	})
}

// activation is the invite activation service the REST, gRPC and MCP invite
// routes all delegate to.
func (f *passkeyFixture) activation() service.InviteActivationService {
	return service.NewInviteActivationService(passkeyActivationSource{c: f.c})
}

// passkeyActivationSource serves the invite activation service from the
// composed IAM components.
type passkeyActivationSource struct {
	c *iamComponents
}

func (s passkeyActivationSource) GetInviteStore(context.Context) (iam.InviteStore, error) {
	return s.c.inviteStore, nil
}

func (s passkeyActivationSource) GetIdentityStore(context.Context) (*iam.IdentityStore, error) {
	return s.c.identityStore, nil
}

func (s passkeyActivationSource) GetWebAuthnManager(context.Context) (service.WebAuthnManager, error) {
	return s.c.webauthnManager, nil
}

func (s passkeyActivationSource) GetPIVActivator(context.Context) (*iam.PIVActivator, error) {
	return s.c.pivActivator, nil
}

func (s passkeyActivationSource) GetAuditLogger(context.Context) (iam.AuditLogger, error) {
	return s.c.auditLogger, nil
}

// passkeyAuthenticator is a software FIDO2 authenticator that attests like a
// security key: its packed attestation carries a batch certificate chained to
// a manufacturer root. The credential key IS the batch key, so the packed
// signature verifies under x5c[0].
type passkeyAuthenticator struct {
	t     *testing.T
	auth  virtualwebauthn.Authenticator
	cred  virtualwebauthn.Credential
	batch *x509.Certificate
}

func newPasskeyAuthenticator(t *testing.T) (*passkeyAuthenticator, *x509.Certificate) {
	t.Helper()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test FIDO Attestation Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	root := signPasskeyCert(t, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)

	batchKey := fullWidthP256(t)
	aaguidExt, err := asn1.Marshal(passkeyAAGUID)
	require.NoError(t, err)
	batch := signPasskeyCert(t, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject: pkix.Name{
			Country:            []string{"US"},
			Organization:       []string{"Test Authenticator Vendor"},
			OrganizationalUnit: []string{"Authenticator Attestation"},
			CommonName:         "Test Batch Attestation",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		ExtraExtensions:       []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 45724, 1, 1, 4}, Value: aaguidExt}},
	}, root, &batchKey.PublicKey, rootKey)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(batchKey)
	require.NoError(t, err)
	a := &passkeyAuthenticator{
		t:     t,
		auth:  virtualwebauthn.NewAuthenticator(),
		cred:  virtualwebauthn.NewCredentialWithImportedKey(virtualwebauthn.KeyTypeEC2, pkcs8),
		batch: batch,
	}
	copy(a.auth.Aaguid[:], passkeyAAGUID)
	return a, root
}

// fullWidthP256 returns a P-256 key whose coordinates both encode to 32 bytes;
// the virtual authenticator's COSE encoding assumes it.
func fullWidthP256(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	for {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		if len(key.X.Bytes()) == 32 && len(key.Y.Bytes()) == 32 {
			return key
		}
	}
}

func signPasskeyCert(t *testing.T, tmpl, parent *x509.Certificate, pub *ecdsa.PublicKey, signer *ecdsa.PrivateKey) *x509.Certificate {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert
}

// register answers a registration ceremony's options with a hardware-attested
// credential, in the JSON shape a browser posts.
func (a *passkeyAuthenticator) register(options map[string]interface{}) map[string]interface{} {
	a.t.Helper()
	encoded, err := json.Marshal(options)
	require.NoError(a.t, err)
	parsed, err := virtualwebauthn.ParseAttestationOptions(string(encoded))
	require.NoError(a.t, err)

	rp := virtualwebauthn.RelyingParty{ID: passkeyRPID, Name: parsed.RelyingPartyName, Origin: passkeyOrigin}
	a.auth.Options.UserHandle = []byte(parsed.UserID)
	raw := virtualwebauthn.CreateAttestationResponse(rp, a.auth, a.cred, *parsed)

	var credential map[string]interface{}
	require.NoError(a.t, json.Unmarshal([]byte(raw), &credential))
	response, ok := credential["response"].(map[string]interface{})
	require.True(a.t, ok, "virtual credential has no response")
	attestationObject, ok := response["attestationObject"].(string)
	require.True(a.t, ok, "virtual credential has no attestationObject")
	attestationCBOR, err := base64.RawURLEncoding.DecodeString(attestationObject)
	require.NoError(a.t, err)

	var attestation struct {
		AuthData []byte         `json:"authData"`
		Format   string         `json:"fmt"`
		AttStmt  map[string]any `json:"attStmt"`
	}
	require.NoError(a.t, webauthncbor.Unmarshal(attestationCBOR, &attestation))
	attestation.AttStmt["x5c"] = []any{a.batch.Raw}
	rebuilt, err := webauthncbor.Marshal(attestation)
	require.NoError(a.t, err)
	response["attestationObject"] = base64.RawURLEncoding.EncodeToString(rebuilt)
	credential["response"] = response
	return credential
}

// assert answers a login ceremony's request options with this passkey's
// assertion, in the JSON shape a browser posts.
func (a *passkeyAuthenticator) assert(options string) string {
	a.t.Helper()
	parsed, err := virtualwebauthn.ParseAssertionOptions(options)
	require.NoError(a.t, err)
	rp := virtualwebauthn.RelyingParty{ID: passkeyRPID, Name: "QuicBaaS Test", Origin: passkeyOrigin}
	return virtualwebauthn.CreateAssertionResponse(rp, a.auth, a.cred, *parsed)
}

func TestTenantProvisioner_InvitedAdminActivatesWithPasskey(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()

	resp, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)
	require.True(t, resp.AdminPending)

	activation := f.restActivation(t)
	options, err := activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
	require.NoError(t, err, "the invited admin starts the passkey ceremony")
	activated, err := activation.ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, f.key.register(options))
	require.NoError(t, err, "the invited admin finishes the passkey ceremony")
	assert.Equal(t, resp.AdminUserID, activated.UserID)

	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, resp.AdminUserID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecycleActive, admin.Lifecycle)
	assert.Contains(t, admin.Roles, resp.AdminRoleID)

	session, err := f.restLogin(t, provisionTenantID, admin.Email)
	require.NoError(t, err, "the activated admin signs in with the passkey")
	claims, err := f.c.oidcProvider.ValidateAccessToken(ctx, session.Bearer)
	require.NoError(t, err)
	assert.Equal(t, provisionTenantID, claims.TenantID)
	assert.Contains(t, claims.Roles, resp.AdminRoleID, "the session carries the tenant's real Admin role")
	assert.Equal(t, resp.AdminUserID, claims.UserID)

	require.NoError(t, f.deleteUsers(ctx, provisionTenantID, claims.Subject, claims.TenantID, claims.Roles),
		"the session may perform an Admin-only action in its tenant")
	require.Error(t, f.deleteUsers(ctx, provisionTenantID, claims.Subject, claims.TenantID, nil),
		"the action is Admin-only: the same subject without the role is refused")

	// A second tenant, provisioned the same way, admits none of it.
	other := inviteRequest()
	other.TenantID = "globex"
	_, err = f.p.Provision(ctx, other)
	require.NoError(t, err)
	_, err = f.login(ctx, other.TenantID, admin.Email)
	var notFound *qrdbtransport.FactorNotFoundError
	require.ErrorAs(t, err, &notFound, "the passkey does not sign the admin in to another tenant")
	require.Error(t, f.deleteUsers(ctx, other.TenantID, claims.Subject, claims.TenantID, claims.Roles),
		"the session's Admin role grants nothing in another tenant")
	require.Error(t, f.deleteUsers(ctx, other.TenantID, claims.Subject, other.TenantID, claims.Roles),
		"nor does claiming the other tenant with this tenant's Admin role")

	// The node itself honours the bearer: through its listener the session
	// lists its own tenant's users, an Admin operation (users:list), and the
	// same operation on the other tenant is refused.
	status, body := f.n.getWithBearer(t, tenantUsersPath(provisionTenantID), session.Bearer)
	require.Equal(t, http.StatusOK, status, "the bearer lists its own tenant's users: %s", body)
	assert.Contains(t, string(body), admin.Email, "the listing is the session's tenant")
	status, body = f.n.getWithBearer(t, tenantUsersPath(other.TenantID), session.Bearer)
	require.Equal(t, http.StatusForbidden, status,
		"the bearer lists no user of another tenant: %s", body)
	assert.NotContains(t, string(body), admin.Email)
}

// tenantUsersPath is the users collection of tenantID on the node's REST
// listener, GET of which takes users:list.
func tenantUsersPath(tenantID string) string {
	return "/api/v1/tenants/" + url.PathEscape(tenantID) + "/users/"
}

func TestTenantProvisioner_PasskeyInviteRefusesExpiredToken(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	resp, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)

	// The same pending admin, invited by a token whose lifetime has run out.
	// The node's invite store refuses a lifetime that is already over, so the
	// token is minted with a short one and the test waits it out.
	expired, _, err := f.c.inviteStore.Create(ctx, provisionTenantID, resp.AdminUserID, time.Second)
	require.NoError(t, err)
	awaitCond(t, "the short-lived invite to expire", func() bool {
		_, lookupErr := f.c.inviteStore.Lookup(ctx, provisionTenantID, expired)
		return inviteUnusableReason(lookupErr) == iam.InviteExpired
	})

	activation := f.activation()
	_, err = activation.ActivateFIDO2Begin(ctx, provisionTenantID, expired)
	require.Equal(t, iam.InviteExpired, inviteUnusableReason(err), "an expired invite opens no ceremony: %v", err)

	// A ceremony opened by the live invite cannot be closed with the expired one.
	options, err := activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
	require.NoError(t, err)
	_, err = activation.ActivateFIDO2Finish(ctx, provisionTenantID, expired, f.key.register(options))
	require.Equal(t, iam.InviteExpired, inviteUnusableReason(err), "an expired invite activates nothing: %v", err)
	f.requirePending(ctx, t, resp)
}

func TestTenantProvisioner_PasskeyInviteRefusesReplayedToken(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	resp, err := f.p.Provision(ctx, inviteRequest())
	require.NoError(t, err)

	activation := f.activation()
	options, err := activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
	require.NoError(t, err)
	_, err = activation.ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, f.key.register(options))
	require.NoError(t, err)

	_, err = activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
	require.Equal(t, iam.InviteRedeemed, inviteUnusableReason(err), "a redeemed invite opens no second ceremony: %v", err)
	_, err = activation.ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, f.key.register(options))
	require.Equal(t, iam.InviteRedeemed, inviteUnusableReason(err), "a redeemed invite cannot be replayed to enroll again: %v", err)
}

func TestTenantProvisioner_PasskeyInviteUnfinishedLeavesAdminPending(t *testing.T) {
	t.Run("ceremony begun and never finished", func(t *testing.T) {
		f := newPasskeyFixture(t)
		ctx := context.Background()
		resp, err := f.p.Provision(ctx, inviteRequest())
		require.NoError(t, err)

		_, err = f.activation().ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
		require.NoError(t, err)
		f.requirePending(ctx, t, resp)
	})

	t.Run("finish without a ceremony", func(t *testing.T) {
		f := newPasskeyFixture(t)
		ctx := context.Background()
		resp, err := f.p.Provision(ctx, inviteRequest())
		require.NoError(t, err)

		_, err = f.activation().ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, map[string]interface{}{})
		var noSession *iam.WebAuthnFactoryConfigError
		require.ErrorAs(t, err, &noSession, "no ceremony was opened for this invite")
		f.requirePending(ctx, t, resp)
	})

	t.Run("passkey refused by the hardware gate", func(t *testing.T) {
		f := newPasskeyFixture(t)
		ctx := context.Background()
		resp, err := f.p.Provision(ctx, inviteRequest())
		require.NoError(t, err)

		// Attested by a vendor root the deployment does not trust, so it is
		// not proven hardware and cannot become an administrative credential.
		untrusted, _ := newPasskeyAuthenticator(t)
		activation := f.restActivation(t)
		options, err := activation.ActivateFIDO2Begin(ctx, provisionTenantID, resp.InviteToken)
		require.NoError(t, err)
		_, err = activation.ActivateFIDO2Finish(ctx, provisionTenantID, resp.InviteToken, untrusted.register(options))
		var refused *restCallError
		require.ErrorAs(t, err, &refused, "the node answers the refusal")
		require.Equal(t, http.StatusForbidden, refused.Status, refused.Body)
		f.requirePending(ctx, t, resp)
	})
}

// requirePending asserts the invited admin is still pending and its invite
// is still redeemable: an activation that did not finish consumed nothing.
func (f *passkeyFixture) requirePending(ctx context.Context, t *testing.T, resp *service.IAMProvisionTenantResponse) {
	t.Helper()
	admin, err := f.c.identityStore.GetUser(ctx, provisionTenantID, resp.AdminUserID)
	require.NoError(t, err)
	assert.Equal(t, iam.LifecyclePending, admin.Lifecycle, "the admin stays pending")
	_, err = f.c.inviteStore.Lookup(ctx, provisionTenantID, resp.InviteToken)
	require.NoError(t, err, "the invite stays redeemable")
}

// inviteUnusableReason returns the reason an invite error names, or "" when err is not an unusable-invite error.
func inviteUnusableReason(err error) iam.InviteUnusableReason {
	var target *iam.InviteUnusableError
	if errors.As(err, &target) {
		return target.Reason
	}
	return ""
}
