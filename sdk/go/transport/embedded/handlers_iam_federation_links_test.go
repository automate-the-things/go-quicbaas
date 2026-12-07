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

package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestEmbeddedFederationDeleteLinkedProvider pins that the embedded
// transport, which is not an authorization boundary, deletes a provider with
// linked accounts through the real federation manager without a grant
// decision, and that the links go with it.
func TestEmbeddedFederationDeleteLinkedProvider(t *testing.T) {
	ctx := context.Background()
	providers := iam.NewMemoryProviderStorage()
	links := iam.NewMemoryFederationStorage()
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(providers),
		iam.WithLinkStorage(links),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	require.NoError(t, providers.CreateProvider(ctx, &iam.ExternalProvider{
		ID: "okta", TenantID: "tenant-a", Name: "idp", Type: iam.ProviderTypeOIDC,
		Enabled: true, ClientID: "client", IssuerURL: "https://idp.example.com",
	}))
	require.NoError(t, links.CreateLink(ctx, &iam.FederatedIdentity{
		ID: "link-1", UserID: 501, TenantID: "tenant-a", ProviderID: "okta", ExternalID: "ext-1", LastLogin: time.Now(),
	}))

	client, _ := newFederationClient(t, mgr)
<<<<<<< HEAD
	require.NoError(t, client.DeleteProvider(hostGranted(tenantA()), "tenant-a", "okta"))
=======
	require.NoError(t, client.DeleteProvider(tenantA(), "tenant-a", "okta"))
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5

	_, err = providers.GetProvider(ctx, "tenant-a", "okta")
	assert.Error(t, err, "the provider is deleted")
	_, err = links.GetLink(ctx, "link-1")
	assert.ErrorIs(t, err, iam.ErrLinkNotFound, "the provider's links go with it")
}

// TestEmbeddedFederationDeleteHoldsFurtherGrants pins that the embedded
// delete reaches the manager as an in-process caller, whose further grants
// are held.
func TestEmbeddedFederationDeleteHoldsFurtherGrants(t *testing.T) {
	probe := &callerGrantProbe{iamFederationStore: newIAMFederationStore()}
	probe.providers["tenant-a/okta"] = &iam.ExternalProvider{ID: "okta", TenantID: "tenant-a"}
	client, _ := newFederationClient(t, probe)

<<<<<<< HEAD
	// With no decider bound by the host, the delete holds no roles:assign.
	require.NoError(t, client.DeleteProvider(tenantA(), "tenant-a", "okta"))
	require.True(t, probe.asked)
	assert.Error(t, probe.grantErr, "an embedded call without a decider holds no further grant")

	// A decider the host binds decides.
	probe.providers["tenant-a/okta"] = &iam.ExternalProvider{ID: "okta", TenantID: "tenant-a"}
	probe.asked = false
	require.NoError(t, client.DeleteProvider(hostGranted(tenantA()), "tenant-a", "okta"))
	require.True(t, probe.asked)
	assert.NoError(t, probe.grantErr)
}

// hostGranted binds the decider a host that grants its own calls binds.
func hostGranted(ctx context.Context) context.Context {
	return iam.WithCallerGrantDecider(ctx, func(context.Context, string, string) error { return nil })
=======
	require.NoError(t, client.DeleteProvider(tenantA(), "tenant-a", "okta"))
	require.True(t, probe.asked)
	assert.NoError(t, probe.grantErr)
}

// A delete that carries a bound subject decides the further grant with that
// subject's policy: a viewer whose policy denies roles:assign does not hold
// it.
func TestEmbeddedFederationDeleteBoundSubjectNeedsItsGrant(t *testing.T) {
	probe := &callerGrantProbe{iamFederationStore: newIAMFederationStore()}
	probe.providers["tenant-a/okta"] = &iam.ExternalProvider{ID: "okta", TenantID: "tenant-a"}
	svc := &federationPolicyMock{
		mockQuicBaaS: &mockQuicBaaS{},
		mgr:          probe,
		policy:       iam.NewPolicyEngine(iam.PolicyEngineOptions{RBACAuthorizer: linkingRoleAuthorizer{}}),
	}

	_, _ = handleIAMFederationDeleteProvider(linkingSubject("viewer"), svc,
		&struct{ TenantID, ProviderID string }{TenantID: "tenant-a", ProviderID: "okta"})
	require.True(t, probe.asked)
	var denied *PermissionDeniedError
	assert.ErrorAs(t, probe.grantErr, &denied)
>>>>>>> ed5e95757b75cdd73deef6191c85c478617e5cc5
}

// callerGrantProbe records the caller grant decision its delete sees.
type callerGrantProbe struct {
	*iamFederationStore
	asked    bool
	grantErr error
}

func (p *callerGrantProbe) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	p.asked = true
	p.grantErr = iam.RequireCallerGrant(ctx, "roles", "assign")
	return p.iamFederationStore.DeleteProvider(ctx, tenantID, providerID)
}
