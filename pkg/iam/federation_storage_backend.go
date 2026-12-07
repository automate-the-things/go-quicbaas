// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// Federation storage key helpers. Provider records carry an explicit tenantID
// on every verb so they route directly and key by (tenantID, providerID). Links
// are keyed by a tenant-encoded link id (by-ID lookups arrive without a tenant);
// per-tenant external and user indexes resolve GetLinkByExternal /
// GetLinksByUser under the request's context tenant (those verbs carry no
// explicit tenantID, but a federation operation always runs inside one tenant's
// request scope). State tokens are keyed under the state's TenantID.
const (
	keyPrefixProviderRec     = KeyPrefixIAM + "fed/provider/"
	keyPrefixProviderNameIdx = KeyPrefixIAM + "fed/provider_name/"
	keyPrefixLinkRec         = KeyPrefixIAM + "fed/link/"
	keyPrefixLinkExternalIdx = KeyPrefixIAM + "fed/link_ext2/"
	keyPrefixLinkExtLegacy   = KeyPrefixIAM + "fed/link_ext/"
	keyPrefixLinkUserIdx     = KeyPrefixIAM + "fed/link_user/"
	keyPrefixFedState        = KeyPrefixIAM + "fed/state/"
)

func providerRecKey(id string) string       { return keyPrefixProviderRec + id }
func providerNameIdxKey(name string) string { return keyPrefixProviderNameIdx + name }
func linkRecKey(id string) string           { return keyPrefixLinkRec + id }

// linkExternalIdxKey is the external-id index key of (providerID,
// externalID). The provider ID is length-prefixed, so the key decodes to one
// pair only: no two distinct pairs share a key, whatever either part holds.
func linkExternalIdxKey(providerID, externalID string) string {
	return linkExternalIdxProviderPrefix(providerID) + externalID
}

// linkExternalIdxProviderPrefix is the prefix every external-id index key of
// providerID starts with, and that no key of another provider starts with.
func linkExternalIdxProviderPrefix(providerID string) string {
	return keyPrefixLinkExternalIdx + strconv.Itoa(len(providerID)) + ":" + providerID + "/"
}

// legacyLinkExternalIdxKey is the external-id index key written before the
// length-prefixed encoding. It joins the parts with "/", so it does not
// identify one pair; it is only read, and an entry under it counts only when
// the record it names carries the pair asked for.
func legacyLinkExternalIdxKey(providerID, externalID string) string {
	return keyPrefixLinkExtLegacy + providerID + "/" + externalID
}
func linkUserIdxKey(userID uint64, id string) string { return linkUserIdxPrefix(userID) + id }
func linkUserIdxPrefix(userID uint64) string {
	return keyPrefixLinkUserIdx + strconv.FormatUint(userID, 10) + "/"
}
func fedStateKey(token string) string { return keyPrefixFedState + token }

// -----------------------------------------------------------------------------
// BackendProviderStorage — ProviderStorage over a routing KVStore.
// -----------------------------------------------------------------------------

// BackendProviderStorage implements ProviderStorage over the per-tenant routing
// KVStore. Every verb carries an explicit tenantID, so this is the cleanest
// substore: it simply binds the tenant into ctx before each KV call.
type BackendProviderStorage struct {
	kv interfaces.KVStore
}

// NewBackendProviderStorage constructs a persistent, per-tenant provider store.
func NewBackendProviderStorage(kv interfaces.KVStore) *BackendProviderStorage {
	return &BackendProviderStorage{kv: kv}
}

var _ ProviderStorage = (*BackendProviderStorage)(nil)

// CreateProvider routes by the provider's TenantID and writes the record plus
// the per-tenant name index used by GetProviderByName.
func (s *BackendProviderStorage) CreateProvider(ctx context.Context, provider *ExternalProvider) error {
	if err := provider.Validate(); err != nil {
		return err
	}
	if err := validateNewProviderID(provider.ID); err != nil {
		return err
	}
	ctx = withTenant(ctx, provider.TenantID)
	if _, err := s.kv.Get(ctx, providerRecKey(provider.ID)); err == nil {
		return ErrProviderAlreadyExists
	}
	if _, err := s.kv.Get(ctx, providerNameIdxKey(provider.Name)); err == nil {
		return &dberrors.QBError{
			Code: dberrors.ErrAlreadyExists,
			Op:   "iam.federation.provider.create",
			Err:  &ProviderNameExistsError{Name: provider.Name},
		}
	}
	now := time.Now()
	if provider.Created.IsZero() {
		provider.Created = now
	}
	provider.Updated = now
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.create", Err: err}
	}
	if err := s.kv.Put(ctx, providerRecKey(provider.ID), data); err != nil {
		return err
	}
	return s.kv.Put(ctx, providerNameIdxKey(provider.Name), []byte(provider.ID))
}

// GetProvider routes by tenantID and reads the provider record.
func (s *BackendProviderStorage) GetProvider(ctx context.Context, tenantID, providerID string) (*ExternalProvider, error) {
	ctx = withTenant(ctx, tenantID)
	data, err := s.kv.Get(ctx, providerRecKey(providerID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, err
	}
	var p ExternalProvider
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.get", Err: err}
	}
	return &p, nil
}

// GetProviderByName routes by tenantID and resolves the name index.
func (s *BackendProviderStorage) GetProviderByName(ctx context.Context, tenantID, name string) (*ExternalProvider, error) {
	ctx = withTenant(ctx, tenantID)
	idData, err := s.kv.Get(ctx, providerNameIdxKey(name))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrProviderNotFound
		}
		return nil, err
	}
	return s.GetProvider(ctx, tenantID, string(idData))
}

// UpdateProvider routes by tenantID, reconciles a changed name index, and writes.
func (s *BackendProviderStorage) UpdateProvider(ctx context.Context, provider *ExternalProvider) error {
	if err := provider.Validate(); err != nil {
		return err
	}
	ctx = withTenant(ctx, provider.TenantID)
	existing, err := s.GetProvider(ctx, provider.TenantID, provider.ID)
	if err != nil {
		return err
	}
	if existing.Name != provider.Name {
		if _, err := s.kv.Get(ctx, providerNameIdxKey(provider.Name)); err == nil {
			return &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   "iam.federation.provider.update",
				Err:  &ProviderNameExistsError{Name: provider.Name},
			}
		}
		_ = s.kv.Delete(ctx, providerNameIdxKey(existing.Name))
	}
	provider.Updated = time.Now()
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update", Err: err}
	}
	if err := s.kv.Put(ctx, providerRecKey(provider.ID), data); err != nil {
		return err
	}
	return s.kv.Put(ctx, providerNameIdxKey(provider.Name), []byte(provider.ID))
}

// UpdateProviderIf writes provider only over the stored record base was read
// from: the record is swapped with the store's compare-and-swap against the
// bytes read, and a record whose Created or Updated differs from base's, or a
// lost swap, is an ErrConflict. A store without a compare-and-swap refuses.
func (s *BackendProviderStorage) UpdateProviderIf(ctx context.Context, base, provider *ExternalProvider) error {
	if err := provider.Validate(); err != nil {
		return err
	}
	if base == nil || base.ID != provider.ID || base.TenantID != provider.TenantID {
		return providerUpdateConflict()
	}
	swapper, ok := s.kv.(deletionSwapper)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update",
			Err: &IAMMessageError{Message: "a conditional provider update needs a store that can decide a conditional write"}}
	}
	ctx = withTenant(ctx, provider.TenantID)
	key := providerRecKey(provider.ID)
	raw, err := s.kv.Get(ctx, key)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrProviderNotFound
		}
		return err
	}
	var stored ExternalProvider
	if err := json.Unmarshal(raw, &stored); err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update", Err: err}
	}
	if !stored.Created.Equal(base.Created) || !stored.Updated.Equal(base.Updated) {
		return providerUpdateConflict()
	}
	if stored.Name != provider.Name {
		if _, err := s.kv.Get(ctx, providerNameIdxKey(provider.Name)); err == nil {
			return &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   "iam.federation.provider.update",
				Err:  &ProviderNameExistsError{Name: provider.Name},
			}
		}
	}
	provider.Updated = time.Now()
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update", Err: err}
	}
	swapped, err := swapper.CompareAndSwap(ctx, key, raw, data)
	if err != nil {
		return err
	}
	if !swapped {
		return providerUpdateConflict()
	}
	if stored.Name != provider.Name {
		_ = s.kv.Delete(ctx, providerNameIdxKey(stored.Name))
	}
	return s.kv.Put(ctx, providerNameIdxKey(provider.Name), []byte(provider.ID))
}

// SetProviderDeletePending sets or clears the stored provider's deletion
// marker. It writes back only the record, without validating it and
// without touching the name index.
func (s *BackendProviderStorage) SetProviderDeletePending(ctx context.Context, tenantID, providerID string, pending bool) error {
	return s.SetProviderDeletePendingIf(ctx, tenantID, providerID, time.Time{}, pending)
}

// SetProviderDeletePendingIf sets or clears the deletion marker only while
// the stored provider is the incarnation created at created (any provider
// under the ID when created is zero); a provider re-registered under the ID
// since is left alone and the call returns a conflict.
func (s *BackendProviderStorage) SetProviderDeletePendingIf(ctx context.Context, tenantID, providerID string, created time.Time, pending bool) error {
	ctx = withTenant(ctx, tenantID)
	// The marker is written with the store's compare-and-swap against the
	// record it read, so it never writes back a provider changed or deleted
	// since: a lost swap reads the record again, and a deleted provider
	// stays deleted. A store without a compare-and-swap refuses the marker.
	swapper, ok := s.kv.(deletionSwapper)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update",
			Err: &IAMMessageError{Message: "the provider deletion marker needs a store that can decide a conditional write"}}
	}
	key := providerRecKey(providerID)
	for attempt := 0; attempt < providerMarkerAttempts; attempt++ {
		raw, err := s.kv.Get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return ErrProviderNotFound
			}
			return err
		}
		var stored ExternalProvider
		if err := json.Unmarshal(raw, &stored); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update", Err: err}
		}
		if !created.IsZero() && !stored.Created.Equal(created) {
			return providerReplacedError()
		}
		stored.DeletePending = pending
		stored.Updated = time.Now()
		data, err := json.Marshal(&stored)
		if err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.update", Err: err}
		}
		swapped, err := swapper.CompareAndSwap(ctx, key, raw, data)
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
	}
	return &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.federation.provider.update",
		Err: &IAMMessageError{Message: "the provider kept changing while its deletion marker was written"}}
}

// providerMarkerAttempts bounds the reads SetProviderDeletePending makes
// when its compare-and-swap keeps losing to concurrent provider writes.
const providerMarkerAttempts = 5

// DeleteProvider routes by tenantID and removes the record plus name index.
func (s *BackendProviderStorage) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	ctx = withTenant(ctx, tenantID)
	provider, err := s.GetProvider(ctx, tenantID, providerID)
	if err != nil {
		return err
	}
	_ = s.kv.Delete(ctx, providerNameIdxKey(provider.Name))
	return s.kv.Delete(ctx, providerRecKey(providerID))
}

// DeleteProviderIf deletes the provider only while the stored provider is
// the incarnation created at created: the record is removed with the
// store's compare-and-delete against the value read, so a provider
// re-registered under the ID since is left alone and the call returns a
// conflict. The name index goes only while it still names this provider. A
// store without a compare-and-delete refuses the delete.
func (s *BackendProviderStorage) DeleteProviderIf(ctx context.Context, tenantID, providerID string, created time.Time) error {
	ctx = withTenant(ctx, tenantID)
	deleter, ok := s.kv.(linkIndexConditionalDeleter)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.delete",
			Err: &IAMMessageError{Message: "a conditional provider delete needs a store that can decide a conditional delete"}}
	}
	key := providerRecKey(providerID)
	for attempt := 0; attempt < providerMarkerAttempts; attempt++ {
		raw, err := s.kv.Get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return ErrProviderNotFound
			}
			return err
		}
		var stored ExternalProvider
		if err := json.Unmarshal(raw, &stored); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.delete", Err: err}
		}
		if !created.IsZero() && !stored.Created.Equal(created) {
			return providerReplacedError()
		}
		deleted, err := deleter.CompareAndDelete(ctx, key, raw)
		if err != nil {
			return err
		}
		if !deleted {
			continue
		}
		// The name index is released only while it names this provider: a
		// provider registered since under the name keeps its index.
		_, _ = deleter.CompareAndDelete(ctx, providerNameIdxKey(stored.Name), []byte(providerID))
		return nil
	}
	return &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.federation.provider.delete",
		Err: &IAMMessageError{Message: "the provider kept changing while it was deleted"}}
}

// ListProviders routes by tenantID and returns every provider in the tenant's
// store with pagination applied in memory.
func (s *BackendProviderStorage) ListProviders(ctx context.Context, tenantID string, opts ListOptions) ([]*ExternalProvider, error) {
	ctx = withTenant(ctx, tenantID)
	var result []*ExternalProvider
	if err := s.kv.Scan(ctx, keyPrefixProviderRec, func(_ string, value []byte) error {
		var p ExternalProvider
		if json.Unmarshal(value, &p) != nil {
			return nil
		}
		result = append(result, &p)
		return nil
	}); err != nil {
		return nil, err
	}
	return paginateProviders(result, opts), nil
}

func paginateProviders(in []*ExternalProvider, opts ListOptions) []*ExternalProvider {
	start := opts.Offset
	if start >= len(in) {
		return []*ExternalProvider{}
	}
	end := start + opts.Limit
	if opts.Limit == 0 || end > len(in) {
		end = len(in)
	}
	return in[start:end]
}

// -----------------------------------------------------------------------------
// BackendFederationStorage — FederationStorage over a routing KVStore.
// -----------------------------------------------------------------------------

// BackendFederationStorage implements FederationStorage over the per-tenant
// routing KVStore. Link ids are tenant-encoded for by-ID routing; the external
// and user indexes live in the request tenant's store and are resolved via the
// context tenant for the verbs that carry no explicit tenantID.
type BackendFederationStorage struct {
	kv interfaces.KVStore
	// reserver is kv's guarded create and swap, or nil when the store has
	// none; CreateLink refuses then.
	reserver linkIndexReserver
}

// linkIndexReserver is what CreateLink needs of the store to reserve a
// federated subject's external index: a create that fails when the key is
// present, and a swap that applies only while the key holds the expected
// value (to release a reservation this create still owns).
type linkIndexReserver interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (stored bool, err error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (swapped bool, err error)
}

// linkIndexConditionalDeleter is a store's delete that applies only while the
// key holds the expected value; a release uses it when the store has it.
type linkIndexConditionalDeleter interface {
	CompareAndDelete(ctx context.Context, key string, expected []byte) (deleted bool, err error)
}

// releasedLinkIndexPrefix marks a released external index on a store without
// a conditional delete. The marker is a tombstone that names no link: a read
// treats it as absent, and a later link claims it with a compare-and-swap.
// Nothing deletes it by key, so a release never races a new owner's claim.
const releasedLinkIndexPrefix = "released:"

// isReleasedLinkIndex reports whether an external index value is a released
// tombstone rather than a link id.
func isReleasedLinkIndex(value []byte) bool {
	return bytes.HasPrefix(value, []byte(releasedLinkIndexPrefix))
}

// NewBackendFederationStorage constructs a persistent, per-tenant link store.
func NewBackendFederationStorage(kv interfaces.KVStore) *BackendFederationStorage {
	reserver, _ := kv.(linkIndexReserver)
	return &BackendFederationStorage{kv: kv, reserver: reserver}
}

var _ FederationStorage = (*BackendFederationStorage)(nil)

// CreateLink tenant-encodes the link id, routes by the link's TenantID, and
// writes the record plus the per-tenant external and user indexes. The record
// is written first and the external index is then reserved with the store's
// guarded create, so an index entry always follows its record and of two
// concurrent links of one subject only one succeeds: the other removes the
// record it wrote and is refused. A store without a guarded create is
// refused before anything is written.
func (s *BackendFederationStorage) CreateLink(ctx context.Context, link *FederatedIdentity) error {
	if err := link.Validate(); err != nil {
		return err
	}
	// The external index is reserved with a guarded create, so a store that
	// cannot decide one is refused before anything is written.
	if s.reserver == nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.federation.link.create",
			Err:  &IAMMessageError{Message: "link create needs a store that can decide a conditional create"},
		}
	}
	link.ID = ensureTenantEncoded(link.TenantID, link.ID)
	ctx = withTenant(ctx, link.TenantID)
	if _, err := s.kv.Get(ctx, linkRecKey(link.ID)); err == nil {
		return ErrLinkAlreadyExists
	}
	extKey := linkExternalIdxKey(link.ProviderID, link.ExternalID)
	// The legacy index is still checked: a subject linked before the
	// current index existed is taken too.
	taken, err := s.externalLinkTaken(ctx, link.ProviderID, link.ExternalID)
	if err != nil {
		return err
	}
	if taken {
		return linkExternalExists(link.ExternalID)
	}
	if link.Created.IsZero() {
		link.Created = time.Now()
	}
	data, err := json.Marshal(link)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.create", Err: err}
	}
	// The record goes first, so an index entry always follows its record:
	// orphan cleanup, which removes an entry whose record is gone, then
	// never sees a live reservation as an orphan.
	if err := s.kv.Put(ctx, linkRecKey(link.ID), data); err != nil {
		return err
	}
	// The store decides the external subject once: of two concurrent
	// creates of one subject, only one reserves the index, and the other
	// removes the record it wrote and is refused.
	stored, err := s.reserveExternalIndex(ctx, extKey, link.ID)
	if err != nil || !stored {
		if err == nil {
			err = linkExternalExists(link.ExternalID)
		}
		if delErr := s.deleteIfPresent(ctx, linkRecKey(link.ID)); delErr != nil {
			return errors.Join(err, delErr)
		}
		return err
	}
	if err := s.kv.Put(ctx, linkUserIdxKey(link.UserID, link.ID), []byte(link.ID)); err != nil {
		// Remove what this write already stored, so the external subject
		// is not left bound to a half-written link: the index first, and
		// only while it still names this link, then the record.
		s.deleteExternalIndexIfOwned(ctx, extKey, link.ID)
		if delErr := s.deleteIfPresent(ctx, linkRecKey(link.ID)); delErr != nil {
			return errors.Join(err, delErr)
		}
		return err
	}
	return nil
}

// linkExternalExists is the refusal of a create whose external subject is
// already linked.
func linkExternalExists(externalID string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrAlreadyExists,
		Op:   "iam.federation.link.create",
		Err:  &LinkExternalExistsError{ExternalID: externalID},
	}
}

// deleteExternalIndexIfOwned releases the external-id index at extKey only
// while it names linkID, with the store's conditional delete or a guarded
// swap to a released tombstone; it never deletes the key unconditionally. A
// missing index, an index naming another link, or a failed write leaves it
// as it is: a rollback never removes an index another create wrote.
func (s *BackendFederationStorage) deleteExternalIndexIfOwned(ctx context.Context, extKey, linkID string) {
	if s.reserver == nil {
		return
	}
	if d, ok := s.kv.(linkIndexConditionalDeleter); ok {
		_, _ = d.CompareAndDelete(ctx, extKey, []byte(linkID))
		return
	}
	// Without a conditional delete, the index is swapped to a tombstone only
	// while it names this link, and the tombstone stays: reads treat it as
	// absent and a later link claims it with a compare-and-swap, so there is
	// no delete by key that could remove a new owner's index.
	_, _ = s.reserver.CompareAndSwap(ctx, extKey, []byte(linkID), []byte(releasedLinkIndexPrefix+linkID))
}

// reserveExternalIndex reserves the external index at extKey for linkID: a
// guarded create of an absent key, or a compare-and-swap over a released
// tombstone. An index naming a link is never taken over. A tombstone removed
// between the create and the read is retried once with the guarded create.
func (s *BackendFederationStorage) reserveExternalIndex(ctx context.Context, extKey, linkID string) (bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		stored, err := s.reserver.PutIfAbsent(ctx, extKey, []byte(linkID))
		if err != nil || stored {
			return stored, err
		}
		value, err := s.kv.Get(ctx, extKey)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if !isReleasedLinkIndex(value) {
			return false, nil
		}
		return s.reserver.CompareAndSwap(ctx, extKey, value, []byte(linkID))
	}
	return false, nil
}

// GetLink decodes the tenant from the link id and reads the record.
func (s *BackendFederationStorage) GetLink(ctx context.Context, linkID string) (*FederatedIdentity, error) {
	tenantID, fullID := decodeTenantID(linkID)
	ctx = withTenant(ctx, tenantID)
	return s.getRouted(ctx, fullID)
}

func (s *BackendFederationStorage) getRouted(ctx context.Context, fullID string) (*FederatedIdentity, error) {
	data, err := s.kv.Get(ctx, linkRecKey(fullID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrLinkNotFound
		}
		return nil, err
	}
	var l FederatedIdentity
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.get", Err: err}
	}
	return &l, nil
}

// GetLinkByExternal routes by the request's context tenant (federation runs in
// one tenant's request scope) and resolves the external index: the
// length-prefixed key first, then the legacy key. It returns a link only when
// the record carries both providerID and externalID; any other record reports
// ErrLinkNotFound.
func (s *BackendFederationStorage) GetLinkByExternal(ctx context.Context, providerID, externalID string) (*FederatedIdentity, error) {
	link, err := s.resolveExternal(ctx, linkExternalIdxKey(providerID, externalID), providerID, externalID)
	if err == nil || !dberrors.IsNotFound(err) {
		return link, err
	}
	return s.resolveExternal(ctx, legacyLinkExternalIdxKey(providerID, externalID), providerID, externalID)
}

// resolveExternal reads the external-id index entry at key and the record it
// names. A missing entry, a missing record, or a record whose provider or
// external ID differs from the pair asked for reports ErrLinkNotFound.
func (s *BackendFederationStorage) resolveExternal(ctx context.Context, key, providerID, externalID string) (*FederatedIdentity, error) {
	idData, err := s.kv.Get(ctx, key)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrLinkNotFound
		}
		return nil, err
	}
	if isReleasedLinkIndex(idData) {
		return nil, ErrLinkNotFound
	}
	_, fullID := decodeTenantID(string(idData))
	link, err := s.getRouted(ctx, fullID)
	if err != nil {
		return nil, err
	}
	if link.ProviderID != providerID || link.ExternalID != externalID {
		return nil, ErrLinkNotFound
	}
	return link, nil
}

// externalLinkTaken reports whether (providerID, externalID) already has an
// external-id index entry: any entry under the length-prefixed key, or a
// legacy entry whose record carries the pair. A lookup that fails other than
// not-found is returned, so a create or update cannot proceed on it.
func (s *BackendFederationStorage) externalLinkTaken(ctx context.Context, providerID, externalID string) (bool, error) {
	// Only a not-found answer from the index may fall through to the legacy
	// key: any other failure leaves the pair undecided, and treating it as
	// free would let the write overwrite an occupied index entry.
	// A released tombstone names no link: the pair is free and the guarded
	// reservation claims the tombstone.
	if value, err := s.kv.Get(ctx, linkExternalIdxKey(providerID, externalID)); err == nil {
		if !isReleasedLinkIndex(value) {
			return true, nil
		}
	} else if !dberrors.IsNotFound(err) {
		return false, err
	}
	_, err := s.resolveExternal(ctx, legacyLinkExternalIdxKey(providerID, externalID), providerID, externalID)
	if err == nil {
		return true, nil
	}
	if dberrors.IsNotFound(err) {
		return false, nil
	}
	return false, err
}

// DeleteOrphanLinkIndexes removes the external index entries of providerID
// in tenantID whose link record is gone. CreateLink writes a link record
// before it reserves the link's index, so an index entry always follows its
// record and an entry without one is what a failed or interrupted removal
// left behind: it names no link and no account, yet it keeps the subject
// taken. The entry is removed only while it still holds the value the scan
// read, so a link that reclaimed the key since the scan keeps its index. An
// entry whose record exists is left alone, and any read failure other than
// not-found stops the removal.
func (s *BackendFederationStorage) DeleteOrphanLinkIndexes(ctx context.Context, tenantID, providerID string) error {
	ctx = withTenant(ctx, tenantID)
	entries, err := s.providerLinkIndex(ctx, providerID)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if _, err := s.getRouted(ctx, entry.fullID); err == nil {
			continue
		} else if !dberrors.IsNotFound(err) {
			return err
		}
		s.deleteExternalIndexIfOwned(ctx, entry.key, entry.raw)
	}
	return nil
}

// deleteLegacyExternalIndex deletes the legacy external-id index entry of
// link when that entry names fullID. An entry naming another link, which the
// legacy encoding allows, is left alone.
func (s *BackendFederationStorage) deleteLegacyExternalIndex(ctx context.Context, link *FederatedIdentity, fullID string) error {
	key := legacyLinkExternalIdxKey(link.ProviderID, link.ExternalID)
	idData, err := s.kv.Get(ctx, key)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if _, indexed := decodeTenantID(string(idData)); indexed != fullID {
		return nil
	}
	return s.deleteIfPresent(ctx, key)
}

// GetLinksByUser routes by the request's context tenant and returns every link
// in the user index.
func (s *BackendFederationStorage) GetLinksByUser(ctx context.Context, userID uint64) ([]*FederatedIdentity, error) {
	var ids []string
	if err := s.kv.Scan(ctx, linkUserIdxPrefix(userID), func(_ string, value []byte) error {
		ids = append(ids, string(value))
		return nil
	}); err != nil {
		return nil, err
	}
	links := make([]*FederatedIdentity, 0, len(ids))
	for _, id := range ids {
		_, fullID := decodeTenantID(id)
		l, err := s.getRouted(ctx, fullID)
		if err != nil {
			// coded-sentinel-ok: the CLASS is the intent. An index entry whose
			// record the store cannot produce is skipped however it went
			// missing; the listing is of the links that exist.
			if errors.Is(err, ErrLinkNotFound) {
				continue
			}
			return nil, err
		}
		links = append(links, l)
	}
	return links, nil
}

// UpdateLink decodes the tenant, reconciles changed external index, and writes.
func (s *BackendFederationStorage) UpdateLink(ctx context.Context, link *FederatedIdentity) error {
	if err := link.Validate(); err != nil {
		return err
	}
	link.ID = ensureTenantEncoded(link.TenantID, link.ID)
	tenantID, fullID := decodeTenantID(link.ID)
	ctx = withTenant(ctx, tenantID)
	existing, err := s.getRouted(ctx, fullID)
	if err != nil {
		return err
	}
	if existing.ExternalID != link.ExternalID || existing.ProviderID != link.ProviderID {
		newExtKey := linkExternalIdxKey(link.ProviderID, link.ExternalID)
		taken, lookupErr := s.externalLinkTaken(ctx, link.ProviderID, link.ExternalID)
		if lookupErr != nil {
			return lookupErr
		}
		if taken {
			return &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   "iam.federation.link.update",
				Err:  &LinkExternalExistsError{ExternalID: link.ExternalID},
			}
		}
		_ = s.kv.Delete(ctx, linkExternalIdxKey(existing.ProviderID, existing.ExternalID))
		_ = s.deleteLegacyExternalIndex(ctx, existing, fullID)
		if err := s.kv.Put(ctx, newExtKey, []byte(link.ID)); err != nil {
			return err
		}
	}
	if existing.UserID != link.UserID {
		_ = s.kv.Delete(ctx, linkUserIdxKey(existing.UserID, link.ID))
		if err := s.kv.Put(ctx, linkUserIdxKey(link.UserID, link.ID), []byte(link.ID)); err != nil {
			return err
		}
	}
	data, err := json.Marshal(link)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.update", Err: err}
	}
	return s.kv.Put(ctx, linkRecKey(fullID), data)
}

// DeleteLink decodes the tenant and removes the record plus both indexes.
func (s *BackendFederationStorage) DeleteLink(ctx context.Context, linkID string) error {
	tenantID, fullID := decodeTenantID(linkID)
	ctx = withTenant(ctx, tenantID)
	link, err := s.getRouted(ctx, fullID)
	if err != nil {
		return err
	}
	_ = s.kv.Delete(ctx, linkExternalIdxKey(link.ProviderID, link.ExternalID))
	_ = s.deleteLegacyExternalIndex(ctx, link, fullID)
	_ = s.kv.Delete(ctx, linkUserIdxKey(link.UserID, fullID))
	return s.kv.Delete(ctx, linkRecKey(fullID))
}

// DeleteUserLinks routes by the request's context tenant and removes every link
// in the user index.
func (s *BackendFederationStorage) DeleteUserLinks(ctx context.Context, userID uint64) error {
	links, err := s.GetLinksByUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, link := range links {
		_, fullID := decodeTenantID(link.ID)
		_ = s.kv.Delete(ctx, linkExternalIdxKey(link.ProviderID, link.ExternalID))
		_ = s.deleteLegacyExternalIndex(ctx, link, fullID)
		_ = s.kv.Delete(ctx, linkUserIdxKey(userID, fullID))
		if err := s.kv.Delete(ctx, linkRecKey(fullID)); err != nil {
			return err
		}
	}
	return nil
}

// -----------------------------------------------------------------------------
// BackendStateStorage — StateStorage over a routing KVStore.
// -----------------------------------------------------------------------------

// BackendStateStorage implements StateStorage over the per-tenant routing
// KVStore. State tokens are tenant-encoded (minted at BeginLogin where the
// tenant is known) so GetState / DeleteState route to the owning tenant.
type BackendStateStorage struct {
	kv      interfaces.KVStore
	tenants tenantLister
}

// NewBackendStateStorage constructs a persistent, per-tenant state store. The
// tenants lister is optional and used only by CleanupExpired.
func NewBackendStateStorage(kv interfaces.KVStore, tenants tenantLister) *BackendStateStorage {
	return &BackendStateStorage{kv: kv, tenants: tenants}
}

var _ StateStorage = (*BackendStateStorage)(nil)

// SaveState tenant-encodes the state nonce (mutating it so the caller embeds the
// routable token in the redirect), routes by the state's TenantID, and writes.
func (s *BackendStateStorage) SaveState(ctx context.Context, state *LoginState) error {
	if state.Nonce == "" {
		return ErrStateInvalid
	}
	state.Nonce = ensureTenantEncoded(state.TenantID, state.Nonce)
	ctx = withTenant(ctx, state.TenantID)
	data, err := json.Marshal(state)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.state.save", Err: err}
	}
	return s.kv.Put(ctx, fedStateKey(state.Nonce), data)
}

// GetState decodes the tenant from the token, routes, and returns the state if
// not expired.
func (s *BackendStateStorage) GetState(ctx context.Context, token string) (*LoginState, error) {
	tenantID, fullToken := decodeTenantID(token)
	ctx = withTenant(ctx, tenantID)
	data, err := s.kv.Get(ctx, fedStateKey(fullToken))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrStateNotFound
		}
		return nil, err
	}
	var state LoginState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.state.get", Err: err}
	}
	if state.IsExpired() {
		return nil, ErrStateExpired
	}
	return &state, nil
}

// DeleteState decodes the tenant and removes the state.
func (s *BackendStateStorage) DeleteState(ctx context.Context, token string) error {
	tenantID, fullToken := decodeTenantID(token)
	ctx = withTenant(ctx, tenantID)
	return s.kv.Delete(ctx, fedStateKey(fullToken))
}

// CleanupExpired sweeps expired states per tenant. Without a tenantLister it
// sweeps only the context tenant.
func (s *BackendStateStorage) CleanupExpired(ctx context.Context) (int, error) {
	tenantIDs, err := sweepTenantIDs(ctx, s.tenants)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, tid := range tenantIDs {
		n, err := s.cleanupTenant(withTenant(ctx, tid))
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func (s *BackendStateStorage) cleanupTenant(ctx context.Context) (int, error) {
	now := time.Now()
	var stale []string
	if err := s.kv.Scan(ctx, keyPrefixFedState, func(_ string, value []byte) error {
		var state LoginState
		if json.Unmarshal(value, &state) != nil {
			return nil
		}
		if now.After(state.ExpiresAt) {
			stale = append(stale, state.Nonce)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	count := 0
	for _, nonce := range stale {
		if err := s.kv.Delete(ctx, fedStateKey(nonce)); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
