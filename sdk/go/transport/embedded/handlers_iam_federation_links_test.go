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

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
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
	require.NoError(t, client.DeleteProvider(hostGranted(tenantA()), "tenant-a", "okta"))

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

// racingProviderStorage is the memory provider store, conditional update
// included, that, once armed, writes a concurrent update right after the
// next provider read, so the reader's view is stale by the time it writes.
type racingProviderStorage struct {
	*iam.MemoryProviderStorage
	armed bool
}

func (r *racingProviderStorage) GetProvider(ctx context.Context, tenantID, providerID string) (*iam.ExternalProvider, error) {
	p, err := r.MemoryProviderStorage.GetProvider(ctx, tenantID, providerID)
	if err != nil || !r.armed {
		return p, err
	}
	r.armed = false
	read := *p
	concurrent := *p
	concurrent.ClientID = "client-concurrent"
	time.Sleep(time.Millisecond)
	if err := r.MemoryProviderStorage.UpdateProvider(ctx, &concurrent); err != nil {
		return nil, err
	}
	return &read, nil
}

// TestEmbeddedFederationUpdateProviderTakesCAS: the embedded update is written
// only over the provider its checks read; a provider changed since is
// refused as a conflict and keeps the concurrent value.
func TestEmbeddedFederationUpdateProviderTakesCAS(t *testing.T) {
	ctx := context.Background()
	providers := &racingProviderStorage{MemoryProviderStorage: iam.NewMemoryProviderStorage()}
	mgr, err := iam.NewFederationManager(
		iam.WithProviderStorage(providers),
		iam.WithLinkStorage(iam.NewMemoryFederationStorage()),
		iam.WithStateStorage(iam.NewMemoryStateStorage()),
		iam.WithFederationIdentityStore(iam.NewIdentityStore(iam.IdentityStoreOptions{})),
	)
	require.NoError(t, err)
	require.NoError(t, providers.CreateProvider(ctx, &iam.ExternalProvider{
		ID: "okta", TenantID: "tenant-a", Name: "idp", Type: iam.ProviderTypeOIDC,
		Enabled: true, ClientID: "client", IssuerURL: "https://idp.example.com",
	}))

	client, _ := newFederationClient(t, mgr)
	providers.armed = true
	name := "renamed"
	_, err = client.UpdateProvider(tenantA(), &cli.UpdateProviderOptions{
		TenantID: "tenant-a", ProviderID: "okta", Name: &name,
	})
	require.Error(t, err, "an update over a provider changed since its read is refused")

	stored, err := providers.MemoryProviderStorage.GetProvider(ctx, "tenant-a", "okta")
	require.NoError(t, err)
	assert.Equal(t, "idp", stored.Name, "the refused update is not written")
	assert.Equal(t, "client-concurrent", stored.ClientID, "the concurrent update is kept")
}
