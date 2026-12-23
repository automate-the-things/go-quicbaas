package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

func TestPolicyCache_GetInvalidateVersionAndBatch(t *testing.T) {
	cfg := NewCacheConfig(DefaultPEPConfig("t1"))
	assert.Equal(t, 5*time.Minute, cfg.TTL)
	assert.Equal(t, 10000, cfg.MaxSize)

	c := NewPolicyCache(cfg)
	_, ok := c.Get("t1", "missing")
	assert.False(t, ok)

	p1 := &Policy{Metadata: PolicyMetadata{Name: "p1"}}
	p2 := &Policy{Metadata: PolicyMetadata{Name: "p2"}}
	c.SetBatch("t1", []*Policy{p1, p2})
	assert.Equal(t, int64(2), c.GetVersion())

	got, ok := c.Get("t1", "p1")
	require.True(t, ok)
	assert.Same(t, p1, got)
	_, ok = c.Get("t2", "p1")
	assert.False(t, ok, "another tenant's key does not match")

	c.Invalidate("t1", "p1")
	assert.Equal(t, int64(3), c.GetVersion())
	_, ok = c.Get("t1", "p1")
	assert.False(t, ok)

	// An entry of the wrong type and an expired entry both read as a miss.
	c.policies.Store(c.makeKey("t1", "odd"), "not an entry")
	_, ok = c.Get("t1", "odd")
	assert.False(t, ok)
	c.policies.Store(c.makeKey("t1", "old"), &cacheEntry{policy: p2, expiresAt: time.Now().Add(-time.Second)})
	_, ok = c.Get("t1", "old")
	assert.False(t, ok)
	_, stillThere := c.policies.Load(c.makeKey("t1", "old"))
	assert.False(t, stillThere, "an expired entry is dropped on read")
}

func TestCheckTenantFieldsStored(t *testing.T) {
	assert.NoError(t, CheckTenantFieldsStored(false, false, false))

	err := CheckTenantFieldsStored(true, true, true)
	var notStored *TenantFieldNotStoredError
	require.ErrorAs(t, err, &notStored)
	assert.Equal(t, []string{"description", "metadata", "status"}, notStored.Fields)
	assert.Equal(t, "tenant does not store field(s): description, metadata, status", err.Error())
	assert.ErrorIs(t, err, ErrTenantFieldNotStored)

	err = CheckTenantFieldsStored(false, true, false)
	require.ErrorAs(t, err, &notStored)
	assert.Equal(t, []string{"metadata"}, notStored.Fields)
}

func TestAppFieldNotStoredError_MessageAndSentinel(t *testing.T) {
	err := &AppFieldNotStoredError{Fields: []string{"logo", "tos"}}
	assert.Equal(t, "application does not store field(s): logo, tos", err.Error())
	assert.ErrorIs(t, err, ErrAppFieldNotStored)
}

func TestIdentitySourceChanged(t *testing.T) {
	base := func() *ExternalProvider {
		return &ExternalProvider{
			Type:          "oidc",
			IssuerURL:     "https://issuer.example",
			ClientID:      "c1",
			ClaimMappings: &ClaimMappings{Subject: "sub", Email: "email"},
		}
	}
	assert.False(t, IdentitySourceChanged(nil, nil))
	assert.True(t, IdentitySourceChanged(nil, base()))
	assert.True(t, IdentitySourceChanged(base(), nil))
	assert.False(t, IdentitySourceChanged(base(), base()))

	issuer := base()
	issuer.IssuerURL = "https://other.example"
	assert.True(t, IdentitySourceChanged(base(), issuer))

	subject := base()
	subject.ClaimMappings = &ClaimMappings{Subject: "oid", Email: "email"}
	assert.True(t, IdentitySourceChanged(base(), subject))

	noMappings := base()
	noMappings.ClaimMappings = nil
	assert.True(t, IdentitySourceChanged(base(), noMappings))

	renamed := base()
	renamed.Name = "renamed"
	assert.False(t, IdentitySourceChanged(base(), renamed), "a rename does not change who vouches")
}

func TestUser_SPKIThumbprint(t *testing.T) {
	u := &User{}
	assert.Empty(t, u.SPKIThumbprint())

	piv := qrdbsdk.CertBinding{Thumbprint: "piv-1", Kind: qrdbsdk.CertBindingPIVAttested}
	u.CertBindings = []qrdbsdk.CertBinding{piv}
	u.SetSPKIThumbprint("spki-1")
	assert.Equal(t, "spki-1", u.SPKIThumbprint())
	assert.Len(t, u.CertBindings, 2)

	u.SetSPKIThumbprint("spki-2")
	assert.Equal(t, "spki-2", u.SPKIThumbprint())
	assert.Len(t, u.CertBindings, 2, "the old SPKI binding is replaced, the PIV one kept")

	u.SetSPKIThumbprint("")
	assert.Empty(t, u.SPKIThumbprint())
	assert.Equal(t, []qrdbsdk.CertBinding{piv}, u.CertBindings)

	only := &User{}
	only.SetSPKIThumbprint("spki-3")
	only.SetSPKIThumbprint("")
	assert.Nil(t, only.CertBindings)
}

func TestTranslateInviteError(t *testing.T) {
	assert.NoError(t, translateInviteError(nil))
	assert.ErrorIs(t, translateInviteError(qrdbsdk.ErrInviteNotFound), ErrInviteNotFound)
	assert.ErrorIs(t, translateInviteError(qrdbsdk.ErrInviteEmptyToken), ErrInviteNotFound)
	assert.ErrorIs(t, translateInviteError(qrdbsdk.ErrInviteExpired), ErrInviteExpired)
	assert.ErrorIs(t, translateInviteError(qrdbsdk.ErrInviteAlreadyRedeemed), ErrInviteUsed)
	other := errors.New("store down")
	assert.Same(t, other, translateInviteError(other))
}

func TestQRDBInviteStore_CreateRefusesZeroUserID(t *testing.T) {
	s := NewQRDBInviteStore(nil)
	token, rec, err := s.Create(context.Background(), "t1", 0, time.Hour)
	assert.ErrorIs(t, err, ErrInvalidUserID)
	assert.Empty(t, token)
	assert.Nil(t, rec)
}

func TestIAMErrorMessages(t *testing.T) {
	cause := errors.New("boom")
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"rebind bare", &ProviderRebindUndecidedError{}, "cannot decide the grant a provider update takes"},
		{"rebind full", &ProviderRebindUndecidedError{ProviderID: "p1", Reason: "lookup failed", Cause: cause},
			"cannot decide the grant a provider update takes for provider p1: lookup failed: boom"},
		{"role resolver nil", (*WebAuthnRoleResolverError)(nil), "iam.webauthn.admin: role resolution failed"},
		{"role resolver full", &WebAuthnRoleResolverError{RoleID: "r1", Reason: "missing", Err: cause},
			"iam.webauthn.admin: role resolution failed for role r1: missing: boom"},
		{"snapshot nil", (*WebAuthnCredentialSnapshotError)(nil),
			"iam.webauthn.credential: could not determine whether the credential already existed"},
		{"snapshot bare", &WebAuthnCredentialSnapshotError{},
			"iam.webauthn.credential: could not determine whether the credential already existed, so the registration was not attempted"},
		{"snapshot full", &WebAuthnCredentialSnapshotError{CredentialID: "c1", Cause: cause},
			"iam.webauthn.credential: could not determine whether the credential already existed, so the registration was not attempted (credential c1): boom"},
		{"revoke nil", (*WebAuthnFactorRevokeError)(nil), "iam.webauthn.factor: revocation failed"},
		{"revoke bare", &WebAuthnFactorRevokeError{},
			"iam.webauthn.factor: failed to revoke the login factor for the credential being deleted"},
		{"revoke full", &WebAuthnFactorRevokeError{CredentialID: "c1", Cause: cause},
			"iam.webauthn.factor: failed to revoke the login factor for the credential being deleted (credential c1): boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.err.Error())
		})
	}

	assert.ErrorIs(t, &ProviderRebindUndecidedError{Cause: cause}, cause)
	assert.ErrorIs(t, &WebAuthnRoleResolverError{Err: cause}, cause)
	assert.NoError(t, (*WebAuthnRoleResolverError)(nil).Unwrap())
	assert.ErrorIs(t, &WebAuthnCredentialSnapshotError{Cause: cause}, cause)
	assert.NoError(t, (*WebAuthnCredentialSnapshotError)(nil).Unwrap())
	assert.ErrorIs(t, &WebAuthnFactorRevokeError{Cause: cause}, cause)
	assert.NoError(t, (*WebAuthnFactorRevokeError)(nil).Unwrap())
}
