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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// pausingLinkStore holds a provider delete inside its linked-accounts
// question until the test releases it.
type pausingLinkStore struct {
	*MemoryFederationStorage
	entered chan struct{}
	release chan struct{}
}

func (s *pausingLinkStore) HasLinksForProvider(ctx context.Context, tenantID, providerID string) (bool, error) {
	close(s.entered)
	<-s.release
	return s.MemoryFederationStorage.HasLinksForProvider(ctx, tenantID, providerID)
}

// A link written while a delete of an unlinked provider is deciding its
// grant waits for the delete, then finds the provider gone and is refused:
// the delete neither removes a link it did not decide on nor leaves one
// behind.
func TestDeleteProvider_LinkWriteDuringDeleteIsRefused(t *testing.T) {
	links := &pausingLinkStore{
		MemoryFederationStorage: NewMemoryFederationStorage(),
		entered:                 make(chan struct{}),
		release:                 make(chan struct{}),
	}
	manager, providers, _ := newLinksTestManager(t, links)
	ctx := context.Background()
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

	deleted := make(chan error, 1)
	go func() { deleted <- manager.DeleteProvider(ctx, "tenant1", "prov-1") }()
	<-links.entered

	written := make(chan error, 1)
	go func() {
		written <- manager.createProviderLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1"))
	}()
	select {
	case err := <-written:
		t.Fatalf("a link was written while the delete decided its grant: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(links.release)
	require.NoError(t, <-deleted, "an unlinked provider is deleted without roles:assign")
	assert.ErrorIs(t, <-written, ErrProviderNotFound)
	_, err := links.GetLink(ctx, "link-1")
	assert.Error(t, err, "no link of the deleted provider survives")
}

// A link written before the delete is seen by its grant decision: without
// roles:assign the delete is refused and the link kept.
func TestDeleteProvider_LinkWrittenBeforeDeleteTakesRolesAssign(t *testing.T) {
	links := NewMemoryFederationStorage()
	manager, providers, _ := newLinksTestManager(t, links)
	ctx := context.Background()
	require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("tenant1", "prov-1")))

	require.NoError(t, manager.createProviderLink(ctx, testLink("tenant1", 501, "link-1", "prov-1", "ext-1")))

	err := manager.DeleteProvider(WithCallerGrantDecider(ctx, (&grantRecorder{}).decide), "tenant1", "prov-1")
	var grantErr *ProviderDeleteGrantError
	require.ErrorAs(t, err, &grantErr)
	_, getErr := providers.GetProvider(ctx, "tenant1", "prov-1")
	assert.NoError(t, getErr, "a refused delete keeps the provider")
	_, linkErr := links.GetLink(ctx, "link-1")
	assert.NoError(t, linkErr, "a refused delete keeps the link")
}

// deleteFailingKV fails the first delete of one key.
type deleteFailingKV struct {
	*routingTestKV
	failKey string
	failed  bool
}

func (k *deleteFailingKV) Delete(ctx context.Context, key string) error {
	if !k.failed && key == k.failKey {
		k.failed = true
		return errors.New("injected delete failure")
	}
	return k.routingTestKV.Delete(ctx, key)
}

// A provider delete whose link cleanup fails part way keeps the provider,
// and a retry finds the rest of the link and finishes: no stale link is
// listed for the user, and the user can be linked again.
func TestDeleteProvider_RetryFinishesPartialLinkCleanup(t *testing.T) {
	keys := map[string]func(userID uint64, fullID string) string{
		"user index":     func(userID uint64, fullID string) string { return linkUserIdxKey(userID, fullID) },
		"link record":    func(_ uint64, fullID string) string { return linkRecKey(fullID) },
		"external index": func(uint64, string) string { return linkExternalIdxKey("p1", "ext-1") },
	}
	for name, failKey := range keys {
		t.Run(name, func(t *testing.T) {
			kv := &deleteFailingKV{routingTestKV: newRoutingTestKV()}
			kv.barrierTenant("acme")
			links := NewBackendFederationStorage(kv)
			manager, providers, _ := newLinksTestManager(t, links)
			ctx := withRolesAssign(tenantctx.WithTenant(context.Background(), "acme"))

			require.NoError(t, providers.CreateProvider(ctx, linksTestProvider("acme", "p1")))
			link := testLink("acme", 30001, "l1", "p1", "ext-1")
			require.NoError(t, links.CreateLink(ctx, link))
			_, fullID := decodeTenantID(link.ID)
			kv.failKey = failKey(link.UserID, fullID)

			require.Error(t, manager.DeleteProvider(ctx, "acme", "p1"))
			require.True(t, kv.failed, "the injected failure was reached")
			_, err := providers.GetProvider(ctx, "acme", "p1")
			require.NoError(t, err, "a failed cleanup keeps the provider")
			linked, err := links.HasLinksForProvider(ctx, "acme", "p1")
			require.NoError(t, err)
			_, recErr := links.GetLink(ctx, link.ID)
			assert.Equal(t, recErr == nil, linked, "a remaining link record stays discoverable")

			require.NoError(t, manager.DeleteProvider(ctx, "acme", "p1"))

			for _, key := range []string{linkUserIdxKey(link.UserID, fullID), linkRecKey(fullID), linkExternalIdxKey("p1", "ext-1")} {
				_, err := kv.Get(ctx, key)
				assert.Error(t, err, "%s is removed by the retry", key)
			}
			userLinks, err := links.GetLinksByUser(ctx, link.UserID)
			require.NoError(t, err)
			assert.Empty(t, userLinks, "no stale link is listed for the user")
		})
	}
}
