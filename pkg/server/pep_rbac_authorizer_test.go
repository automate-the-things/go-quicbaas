//go:build !integration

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
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/internal/identityauthz"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	sdktenantctx "github.com/jeremyhahn/go-quicbaas/sdk/go/tenantctx"
)

func TestSubjectToQRDBIdentity(t *testing.T) {
	for _, tt := range subjectIdentityCases {
		t.Run(tt.name, func(t *testing.T) {
			got := subjectToQRDBIdentity(tt.subject)
			require.NotNil(t, got)
			assert.Equal(t, tt.wantSubject, got.Subject)
			assert.Equal(t, tt.wantTenantID, got.TenantID)
			assert.Equal(t, tt.wantRoles, got.Roles)
			assert.Equal(t, tt.wantMetadata, got.Metadata)
		})
	}
}

func TestQRDBPEPRBACAuthorizer_Authorize_NoNode(t *testing.T) {
	pep := newQRDBPEPRBACAuthorizer(&Server{})

	err := pep.Authorize(context.Background(), &iam.Subject{ID: "alice"}, "kv/orders", "read")

	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "pep: qrdb node client is not yet available (server still composing)", err.Error())
}

// TestQRDBPEPRBACAuthorizer_AuthorizeIdentity proves the decision for an
// identity is the one gRPC makes: a service token stands on its scope, a user
// token is asked again with the roles its stored record holds now, and a
// server without a node refuses.
func TestQRDBPEPRBACAuthorizer_AuthorizeIdentity(t *testing.T) {
	f := newAttributeDenyFixture(t)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	pep := newQRDBPEPRBACAuthorizer(f.s)

	service := &qrdbsdk.Identity{Subject: "svc", TenantID: "acme", ScopePermissions: []string{"kv:put"}}
	require.NoError(t, pep.AuthorizeIdentity(ctx, service, "kv", "put"), "a service token by scope alone")
	assert.True(t, isQRDBDenial(pep.AuthorizeIdentity(ctx, service, "kv", "delete")), "an action outside the scope")

	user := revokedRoleToken(t, f)
	require.NoError(t, f.s.capturedNodeAuthorizer().Authorize(ctx, user, "kv", "put"),
		"the token as presented still carries the grant")
	err := pep.AuthorizeIdentity(ctx, user, "kv", "put")
	assert.True(t, isQRDBDenial(err), "the stored record no longer holds the role: %v", err)

	var unavailable *QRDBNodeClientUnavailableError
	require.ErrorAs(t, newQRDBPEPRBACAuthorizer(&Server{}).AuthorizeIdentity(ctx, service, "kv", "put"), &unavailable)
}

// TestIAMComponents_AuthorizeIdentity proves the server's IAM components give
// the decision of the authorizer they were built with, and refuse when they
// hold none or the identity names nobody.
func TestIAMComponents_AuthorizeIdentity(t *testing.T) {
	f := newAttributeDenyFixture(t)
	ctx := qrdbsdk.ContextWithTenant(context.Background(), "acme")
	components := &iamComponents{identityAuthorizer: newQRDBPEPRBACAuthorizer(f.s)}

	service := &qrdbsdk.Identity{Subject: "svc", TenantID: "acme", ScopePermissions: []string{"kv:put"}}
	require.NoError(t, components.AuthorizeIdentity(ctx, service, "kv", "put"), "an action in the scope")
	assert.True(t, isQRDBDenial(components.AuthorizeIdentity(ctx, service, "kv", "delete")), "an action outside the scope")

	var unavailable *identityauthz.UnavailableError
	require.ErrorAs(t, (&iamComponents{}).AuthorizeIdentity(ctx, service, "kv", "put"), &unavailable)
	var required *identityauthz.RequiredError
	require.ErrorAs(t, components.AuthorizeIdentity(ctx, nil, "kv", "put"), &required)
}

func TestQRDBPEPRBACAuthorizer_ConstructorLeavesNoHook(t *testing.T) {
	// The test seam is the RBAC client double; production leaves it nil.
	assert.Nil(t, newQRDBPEPRBACAuthorizer(&Server{}).rbac)
}

// TestQRDBPEPRBACAuthorizer_Authorize_DelegatesToQRDB proves the decision is
// qrdb's: the node's composed authorizer grants alice through a reloaded
// allow policy, and denies everyone it does not grant.
func TestQRDBPEPRBACAuthorizer_Authorize_DelegatesToQRDB(t *testing.T) {
	const tenant = "acme"
	s, node := newABACTestServer(t, true)
	grant, err := policyToABAC(abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow))
	require.NoError(t, err)
	require.NoError(t, node.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{grant}))
	pep := newQRDBPEPRBACAuthorizer(s)
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), tenant),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: tenant})

	tests := []struct {
		name    string
		subject *iam.Subject
		wantErr bool
	}{
		{name: "granted subject", subject: &iam.Subject{ID: "alice", TenantID: tenant}},
		{name: "ungranted subject", subject: &iam.Subject{ID: "bob", TenantID: tenant}, wantErr: true},
		{name: "nil subject", subject: nil, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pep.Authorize(ctx, tt.subject, "kv/orders", "read")
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// Issue #2987: a host that binds the tenant with sdk/go/tenantctx.WithTenant
// alone scopes the real go-qrdb PEP decision to that tenant. The grant is
// acme's, so the same subject, resource and action are allowed under acme and
// refused under another tenant or with no tenant bound.
func TestQRDBPEPRBACAuthorizer_SDKTenantctxBinding(t *testing.T) {
	const tenant = "acme"
	s, node := newABACTestServer(t, true)
	grant, err := policyToABAC(abacTestPolicy("grant-alice", tenant, "alice", "kv/**", iam.EffectAllow))
	require.NoError(t, err)
	require.NoError(t, node.ABACPolicyReloader().Reload([]*qrdbsdk.ABACPolicy{grant}))
	pep := newQRDBPEPRBACAuthorizer(s)

	tests := []struct {
		name    string
		ctx     context.Context
		subject *iam.Subject
		wantErr bool
	}{
		{name: "bound tenant owns the grant", ctx: sdktenantctx.WithTenant(context.Background(), tenant),
			subject: &iam.Subject{ID: "alice", TenantID: tenant}},
		{name: "other bound tenant", ctx: sdktenantctx.WithTenant(context.Background(), "globex"),
			subject: &iam.Subject{ID: "alice", TenantID: "globex"}, wantErr: true},
		{name: "other bound tenant, grant tenant subject", ctx: sdktenantctx.WithTenant(context.Background(), "globex"),
			subject: &iam.Subject{ID: "alice", TenantID: tenant}, wantErr: true},
		{name: "no tenant bound", ctx: sdktenantctx.WithTenant(context.Background(), ""),
			subject: &iam.Subject{ID: "alice", TenantID: tenant}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pep.Authorize(tt.ctx, tt.subject, "kv/orders", "read")
			if tt.wantErr {
				assert.True(t, isQRDBDenial(err), "want a qrdb denial, got: %v (%T)", err, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// pausingRBACClient is an RBAC client double that decides through the
// embedded client and, after the first allow, runs afterDecision once while
// the caller still holds the decision open.
type pausingRBACClient struct {
	qrdbtransport.RBACClient
	afterDecision func()
}

func (c *pausingRBACClient) Authorize(ctx context.Context, identity *qrdbtransport.Identity, resource, action string) error {
	err := c.RBACClient.Authorize(ctx, identity, resource, action)
	if err == nil && c.afterDecision != nil {
		f := c.afterDecision
		c.afterDecision = nil
		f()
	}
	return err
}

// TestQRDBPEPRBACAuthorizer_AuthorizeAttributed_SyncWaitsForDecision checks
// that an ABAC sync which starts between a decision and its attribution
// waits for the attribution, so an allow names the policy of the set that
// decided it. The decision pauses in the RBAC client double until either the
// sync has finished (the sync did not wait) or the sync is queued for the
// write lock (TryRLock fails only while a writer waits), so no sleep is
// involved.
func TestQRDBPEPRBACAuthorizer_AuthorizeAttributed_SyncWaitsForDecision(t *testing.T) {
	const tenant = "acme"
	s, _ := newABACTestServer(t, true)
	storage := &abacTestPolicies{byTenant: map[string][]*iam.Policy{
		tenant: {abacTestPolicy("grant-v1", tenant, "alice", "kv/**", iam.EffectAllow)},
	}}
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: tenant}}}
	abacSync := newQRDBABACSync(s, tenants, storage)
	require.NoError(t, abacSync.Sync(context.Background()))

	double := &pausingRBACClient{RBACClient: s.GetQRDBNodeClient().RBAC()}
	pep := &qrdbPEPRBACAuthorizer{server: s, rbac: double}
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), tenant),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: tenant})
	subject := &iam.Subject{ID: "alice", TenantID: tenant}

	// The next set replaces grant-v1 with an unrelated grant-v2.
	storage.byTenant = map[string][]*iam.Policy{
		tenant: {abacTestPolicy("grant-v2", tenant, "alice", "kv/**", iam.EffectAllow)},
	}
	syncDone := make(chan error, 1)
	double.afterDecision = func() {
		go func() { syncDone <- abacSync.Sync(context.Background()) }()
		for {
			select {
			case err := <-syncDone:
				// The sync ran to completion inside the decision: put
				// its result back for the assertions below.
				syncDone <- err
				return
			default:
			}
			if !s.abacPolicyMu.TryRLock() {
				return // the sync waits for the write lock
			}
			s.abacPolicyMu.RUnlock()
			runtime.Gosched()
		}
	}

	policy, _, err := pep.AuthorizeAttributed(ctx, subject, "kv/orders", "read")
	require.NoError(t, err)
	assert.Equal(t, "grant-v1", policy,
		"the allow must name the policy of the set that decided it")

	require.NoError(t, <-syncDone)
	policy, _, err = pep.AuthorizeAttributed(ctx, subject, "kv/orders", "read")
	require.NoError(t, err)
	assert.Equal(t, "grant-v2", policy, "after the sync the new set decides and is named")
}
