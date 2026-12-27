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
	"sort"
	"strconv"
	"strings"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// ProviderLinkRemover is the link-store capability DeleteProvider requires:
// remove every link in tenantID that names providerID, together with its
// external-id and user index entries, and return the removed links.
// MemoryFederationStorage and BackendFederationStorage satisfy it. A
// provider cannot be deleted over a link store without it.
type ProviderLinkRemover interface {
	// DeleteLinksForProvider removes the links of the provider generation
	// created (its Created time). A link stamped with another generation,
	// say one a replacement provider under the same ID wrote, is kept; an
	// unstamped legacy link is removed.
	DeleteLinksForProvider(ctx context.Context, tenantID, providerID string, created time.Time) ([]*FederatedIdentity, error)
}

// ProviderDeleteMarker is implemented by a provider store that can set or
// clear a stored provider's deletion marker without validating the record,
// so a provider stored before a later validation rule can still be deleted.
type ProviderDeleteMarker interface {
	SetProviderDeletePending(ctx context.Context, tenantID, providerID string, pending bool) error
}

// setDeletePending sets or clears provider's deletion marker in the store,
// through ProviderDeleteMarker when the store implements it.
func (m *DefaultFederationManager) setDeletePending(ctx context.Context, provider *ExternalProvider, pending bool) error {
	if store, ok := m.providerStorage.(providerIncarnationStore); ok {
		return store.SetProviderDeletePendingIf(ctx, provider.TenantID, provider.ID, provider.Created, pending)
	}
	if marker, ok := m.providerStorage.(ProviderDeleteMarker); ok {
		return marker.SetProviderDeletePending(ctx, provider.TenantID, provider.ID, pending)
	}
	updated := *provider
	updated.DeletePending = pending
	return m.providerStorage.UpdateProvider(ctx, &updated)
}

// deleteProviderRecord removes the provider record only while the stored
// provider is the incarnation the delete read. A store without a
// conditional delete is checked first and deleted after.
func (m *DefaultFederationManager) deleteProviderRecord(ctx context.Context, provider *ExternalProvider) error {
	if store, ok := m.providerStorage.(providerIncarnationStore); ok {
		return store.DeleteProviderIf(ctx, provider.TenantID, provider.ID, provider.Created)
	}
	stored, err := m.providerStorage.GetProvider(ctx, provider.TenantID, provider.ID)
	if err != nil {
		return err
	}
	if stored == nil || !stored.Created.Equal(provider.Created) {
		return providerReplacedError(provider.ID)
	}
	return m.providerStorage.DeleteProvider(ctx, provider.TenantID, provider.ID)
}

// linkOfOtherGeneration reports whether link is stamped with a provider
// generation other than created.
func linkOfOtherGeneration(link *FederatedIdentity, created time.Time) bool {
	return !link.ProviderCreated.IsZero() && !link.ProviderCreated.Equal(created)
}

// ProviderLinksRemainError reports that a provider ID cannot be registered
// because account links naming it still exist, or because whether any exist
// could not be confirmed (Undecided). A new provider under that ID would take
// over those links, so the registration is refused whatever the caller's
// grants. Cause, when set, is the lookup failure; it is not part of the
// message.
type ProviderLinksRemainError struct {
	ProviderID string
	Undecided  bool
	Cause      error
}

func (e *ProviderLinksRemainError) Error() string {
	if e.Undecided {
		return "cannot confirm that provider ID " + e.ProviderID + " has no remaining account links"
	}
	return "provider ID " + e.ProviderID + " still has account links"
}

// Unwrap returns the underlying cause.
func (e *ProviderLinksRemainError) Unwrap() error { return e.Cause }

// ProviderLinkRemovalError reports that a provider delete was refused because
// the provider's account links could not be removed with it. Reason is a fixed
// description safe to return to callers. Cause, when set, is the store
// failure; it is not part of the message and stays reachable through Unwrap.
type ProviderLinkRemovalError struct {
	ProviderID string
	Reason     string
	Cause      error
}

func (e *ProviderLinkRemovalError) Error() string {
	msg := "cannot remove the account links of provider " + e.ProviderID
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}

// Unwrap returns the underlying cause.
func (e *ProviderLinkRemovalError) Unwrap() error { return e.Cause }

// ProviderDeleteGrantError reports that a provider delete was refused for
// want of a further grant. A provider with linked accounts, or one whose link
// store cannot say it has none, takes Permission on top of the delete grant,
// since the delete removes those links. Undecided reports that the link
// lookup failed, which refuses the delete whatever the caller holds. Cause,
// when set, is the lookup or decision failure; it is not part of the message.
type ProviderDeleteGrantError struct {
	ProviderID string
	Permission string
	Undecided  bool
	Cause      error
}

func (e *ProviderDeleteGrantError) Error() string {
	if e.Undecided {
		return "cannot confirm that provider " + e.ProviderID + " has no linked accounts"
	}
	return "deleting provider " + e.ProviderID + ", which has or can gain linked accounts, takes " + e.Permission
}

// Unwrap returns the underlying cause.
func (e *ProviderDeleteGrantError) Unwrap() error { return e.Cause }

// providerDeleteGrant is the further grant deleting a linked provider takes.
const (
	providerDeleteGrantResource = "roles"
	providerDeleteGrantAction   = "assign"
)

// requireProviderDeleteGrant takes roles:assign from the caller deleting
// provider when it has linked accounts, when its link store cannot say it has
// none, or when it can gain links at all (AllowLinking or AutoProvision): the
// link check and the later link removal are separate storage operations, so a
// link another manager writes between them would be removed without the
// grant. Only a provider that can gain no links and has none seen deletes
// without it. It fails closed: a link lookup that errors refuses the delete,
// and so does a context whose caller grant decider is missing or denies.
func (m *DefaultFederationManager) requireProviderDeleteGrant(ctx context.Context, provider *ExternalProvider) (granted bool, err error) {
	permission := providerDeleteGrantResource + ":" + providerDeleteGrantAction
	linked, err := m.HasProviderLinks(ctx, provider.TenantID, provider.ID)
	if err != nil {
		return false, &dberrors.QBError{
			Code: dberrors.ErrForbidden,
			Op:   "iam.federation.delete",
			Err:  &ProviderDeleteGrantError{ProviderID: provider.ID, Permission: permission, Undecided: true, Cause: err},
		}
	}
	if !linked && !provider.AllowLinking && !provider.AutoProvision {
		return false, nil
	}
	if err := RequireCallerGrant(ctx, providerDeleteGrantResource, providerDeleteGrantAction); err != nil {
		return false, &dberrors.QBError{
			Code: dberrors.ErrForbidden,
			Op:   "iam.federation.delete",
			Err:  &ProviderDeleteGrantError{ProviderID: provider.ID, Permission: permission, Cause: err},
		}
	}
	return true, nil
}

// ensureNoRemainingLinks refuses registering provider under an ID that
// account links still name. A lookup that errors, or a link store that cannot
// answer, refuses it too.
func (m *DefaultFederationManager) ensureNoRemainingLinks(ctx context.Context, provider *ExternalProvider) error {
	linked, err := m.HasProviderLinks(ctx, provider.TenantID, provider.ID)
	if err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   "iam.federation.register",
			Err:  &ProviderLinksRemainError{ProviderID: provider.ID, Undecided: true, Cause: err},
		}
	}
	if linked {
		return &dberrors.QBError{
			Code: dberrors.ErrConflict,
			Op:   "iam.federation.register",
			Err:  &ProviderLinksRemainError{ProviderID: provider.ID},
		}
	}
	return nil
}

// removeProviderLinks removes every account link of provider and records the
// removal in the audit log. It fails closed: a link store without the
// ProviderLinkRemover capability, or a removal that errors, refuses the
// delete.
func (m *DefaultFederationManager) removeProviderLinks(ctx context.Context, provider *ExternalProvider) error {
	remover, ok := m.linkStorage.(ProviderLinkRemover)
	if !ok {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.federation.delete",
			Err:  &ProviderLinkRemovalError{ProviderID: provider.ID, Reason: "the link store cannot remove a provider's links"},
		}
	}
	removed, err := remover.DeleteLinksForProvider(ctx, provider.TenantID, provider.ID, provider.Created)
	if len(removed) > 0 {
		m.logProviderLinksRemoved(ctx, provider, removed)
	}
	if err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.federation.delete",
			Err:  &ProviderLinkRemovalError{ProviderID: provider.ID, Cause: err},
		}
	}
	return nil
}

// logProviderLinksRemoved records the account links removed with provider.
func (m *DefaultFederationManager) logProviderLinksRemoved(ctx context.Context, provider *ExternalProvider, removed []*FederatedIdentity) {
	linkIDs := make([]string, 0, len(removed))
	userIDs := make([]string, 0, len(removed))
	for _, link := range removed {
		linkIDs = append(linkIDs, link.ID)
		userIDs = append(userIDs, strconv.FormatUint(link.UserID, 10))
	}
	m.logProviderEvent(ctx, provider, "delete_links", true, map[string]interface{}{
		"links_removed": len(removed),
		"link_ids":      linkIDs,
		"user_ids":      userIDs,
	})
}

// DeleteLinksForProvider removes every link in tenantID that names providerID,
// with its external-id and user index entries, and returns the removed links
// ordered by ID.
func (m *MemoryFederationStorage) DeleteLinksForProvider(_ context.Context, tenantID, providerID string, created time.Time) ([]*FederatedIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var removed []*FederatedIdentity
	for id, link := range m.links {
		if link.ProviderID != providerID || link.TenantID != tenantID || linkOfOtherGeneration(link, created) {
			continue
		}
		externalKey := linkExternalKey(link.TenantID, link.ProviderID, link.ExternalID)
		if indexed, ok := m.linksByExternal[externalKey]; ok && indexed.ID == id {
			delete(m.linksByExternal, externalKey)
		}
		m.removeFromUserLinks(link.UserID, id)
		delete(m.links, id)
		l := *link
		removed = append(removed, &l)
	}
	sort.Slice(removed, func(i, j int) bool { return removed[i].ID < removed[j].ID })
	return removed, nil
}

// providerLinkEntry is one entry of the external-id index under a provider:
// the index key and the full ID of the link it names.
type providerLinkEntry struct {
	key    string
	fullID string
	// raw is the index value as read, so a removal of the entry is
	// conditional on the entry still holding it.
	raw string
}

// providerLinkIndex returns the external-id index entries under providerID in
// the context's tenant: the length-prefixed entries, then the legacy ones. The
// legacy prefix also matches a provider whose ID extends providerID with "/",
// so callers check each record's ProviderID. The scans only collect; records
// are read after they end.
func (s *BackendFederationStorage) providerLinkIndex(ctx context.Context, providerID string) ([]providerLinkEntry, error) {
	var entries []providerLinkEntry
	for _, prefix := range []string{
		linkExternalIdxProviderPrefix(providerID),
		keyPrefixLinkExtLegacy + providerID + "/",
	} {
		if err := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
			if !strings.HasPrefix(key, prefix) {
				return nil
			}
			// A released tombstone names no link.
			if isReleasedLinkIndex(value) {
				return nil
			}
			_, fullID := decodeTenantID(string(value))
			entries = append(entries, providerLinkEntry{key: key, fullID: fullID, raw: string(value)})
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// DeleteLinksForProvider routes by tenantID and removes every link of
// providerID the tenant's external-id index holds: the index entry first, so
// no login resolves through the link once its removal starts, then the user
// index entry and the record. An index entry whose record is missing resolves
// no login and is dropped. The link of a provider whose ID extends providerID
// is left alone, and so is a record whose TenantID is not tenantID. It
// returns the links removed before any error.
func (s *BackendFederationStorage) DeleteLinksForProvider(ctx context.Context, tenantID, providerID string, created time.Time) ([]*FederatedIdentity, error) {
	ctx = withTenant(ctx, tenantID)
	entries, err := s.providerLinkIndex(ctx, providerID)
	if err != nil {
		return nil, err
	}

	removed := make([]*FederatedIdentity, 0, len(entries))
	for _, entry := range entries {
		link, err := s.getRouted(ctx, entry.fullID)
		if err != nil {
			if !dberrors.IsNotFound(err) {
				return removed, err
			}
			// A record-less entry is removed only while it still holds
			// the value read: a link that claimed the key meanwhile
			// wrote its record first and keeps its index.
			if _, err := s.deleteExternalIndexIfOwned(ctx, entry.key, entry.raw); err != nil {
				return removed, err
			}
			continue
		}
		if link.ProviderID != providerID || link.TenantID != tenantID || linkOfOtherGeneration(link, created) {
			continue
		}
		// The external index entries drive the scan above, so they go
		// last: if a delete fails, a retry still finds this link through
		// them and finishes it. The record goes before them, and the user
		// index before the record, so every state a failure leaves behind
		// is one a retry resumes from.
		if err := s.deleteIfPresent(ctx, linkUserIdxKey(link.UserID, entry.fullID)); err != nil {
			return removed, err
		}
		if err := s.deleteIfPresent(ctx, linkRecKey(entry.fullID)); err != nil {
			return removed, err
		}
		if err := s.deleteLegacyExternalIndex(ctx, link, entry.fullID); err != nil {
			return removed, err
		}
		if entry.key != linkExternalIdxKey(providerID, link.ExternalID) {
			if err := s.deleteIfPresent(ctx, entry.key); err != nil {
				return removed, err
			}
		}
		if err := s.deleteIfPresent(ctx, linkExternalIdxKey(providerID, link.ExternalID)); err != nil {
			return removed, err
		}
		removed = append(removed, link)
	}
	return removed, nil
}

// deleteIfPresent deletes key, treating a key that is already gone as deleted.
func (s *BackendFederationStorage) deleteIfPresent(ctx context.Context, key string) error {
	if err := s.kv.Delete(ctx, key); err != nil && !dberrors.IsNotFound(err) {
		return err
	}
	return nil
}

var (
	_ ProviderLinkRemover = (*MemoryFederationStorage)(nil)
	_ ProviderLinkRemover = (*BackendFederationStorage)(nil)
)
