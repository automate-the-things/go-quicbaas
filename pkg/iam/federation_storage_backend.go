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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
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
	// keyPrefixLinkExtLegacy is still written for nodes on the old code
	// during a rolling upgrade; see legacyLinkExternalIdxKey.
	keyPrefixLinkExtLegacy = KeyPrefixIAM + "fed/link_ext/"
	keyPrefixLinkUserIdx   = KeyPrefixIAM + "fed/link_user/"
	keyPrefixFedState      = KeyPrefixIAM + "fed/state/"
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
// identify one pair: an entry under it counts only when the record it names
// carries the pair asked for, and it never decides between concurrent
// writers. Link writes still put it (if absent) beside the length-prefixed
// entry, for nodes on the old code during a rolling upgrade, which read and
// write only this key.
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
// the per-tenant name index used by GetProviderByName. Both are guarded
// creates, so of concurrent registrations of one ID or one name one wins. A
// registration that fails after its record was written removes that record; a
// removal that fails is reported with the failure that caused it.
func (s *BackendProviderStorage) CreateProvider(ctx context.Context, provider *ExternalProvider) error {
	const op = "iam.federation.provider.create"
	if err := provider.Validate(); err != nil {
		return err
	}
	if err := validateNewProviderID(provider.ID); err != nil {
		return err
	}
	reserver, ok := s.kv.(linkIndexReserver)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &LinkStoreUnguardedError{}}
	}
	deleter, ok := s.kv.(linkIndexConditionalDeleter)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &LinkStoreUnguardedError{}}
	}
	ctx = withTenant(ctx, provider.TenantID)
	recKey := providerRecKey(provider.ID)
	// The guarded create below decides; this read only makes a taken ID
	// answer before a taken name does.
	if _, err := s.kv.Get(ctx, recKey); err == nil {
		return ErrProviderAlreadyExists
	} else if !dberrors.IsNotFound(err) {
		return err
	}
	nameExists := &dberrors.QBError{
		Code: dberrors.ErrAlreadyExists,
		Op:   op,
		Err:  &ProviderNameExistsError{Name: provider.Name},
	}
	taken, err := s.providerNameTaken(ctx, provider.Name)
	if err != nil {
		return err
	}
	if taken {
		return nameExists
	}
	now := time.Now()
	if provider.Created.IsZero() {
		provider.Created = now
	}
	provider.Updated = now
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	stored, err := reserver.PutIfAbsent(ctx, recKey, data)
	if err != nil {
		// The error does not prove that the record was not stored.
		return s.removeNewProvider(ctx, deleter, provider.ID, data, err)
	}
	if !stored {
		return ErrProviderAlreadyExists
	}
	// The index is reserved, never overwritten: a concurrent registration of
	// the same name that reserved it first wins, and this call removes its
	// own record and reports the name taken.
	idxKey := providerNameIdxKey(provider.Name)
	for attempt := 0; attempt < providerMarkerAttempts; attempt++ {
		stored, err := reserver.PutIfAbsent(ctx, idxKey, []byte(provider.ID))
		if err != nil {
			return s.settleProviderName(ctx, deleter, provider, data, err)
		}
		if stored {
			return nil
		}
		owner, err := s.kv.Get(ctx, idxKey)
		if err != nil {
			if dberrors.IsNotFound(err) {
				continue
			}
			return s.settleProviderName(ctx, deleter, provider, data, err)
		}
		if string(owner) == provider.ID {
			return nil
		}
		break
	}
	return s.removeNewProvider(ctx, deleter, provider.ID, data, nameExists)
}

// settleProviderName ends a CreateProvider that wrote its record as data and
// then got cause while it reserved the name. The error does not prove that
// the name was not stored, so the index is read again. While it names this
// provider the registration is complete and nothing is removed. Otherwise,
// also when the index cannot be read, the record is removed and cause
// returned. An index stored without being seen, or stored later, then names a
// missing record, which providerNameTaken clears.
func (s *BackendProviderStorage) settleProviderName(ctx context.Context, deleter linkIndexConditionalDeleter,
	provider *ExternalProvider, data []byte, cause error) error {
	readCtx, cancel := rollbackContext(ctx)
	defer cancel()
	owner, err := s.kv.Get(readCtx, providerNameIdxKey(provider.Name))
	if err == nil && string(owner) == provider.ID {
		return nil
	}
	if err != nil && !dberrors.IsNotFound(err) {
		cause = errors.Join(cause, err)
	}
	return s.removeNewProvider(ctx, deleter, provider.ID, data, cause)
}

// removeNewProvider removes the record a failed CreateProvider wrote as data
// and returns cause, joined with the removal's error when that fails too. It
// runs on without ctx's cancellation. A record another call has written since
// stays: the call that wrote it also writes its name index. A deletion marker
// does not, so a record that only gained or lost its marker is still removed.
func (s *BackendProviderStorage) removeNewProvider(ctx context.Context, deleter linkIndexConditionalDeleter,
	id string, data []byte, cause error) error {
	ctx, cancel := rollbackContext(ctx)
	defer cancel()
	err := s.deleteNewProviderRecord(ctx, deleter, id, data)
	if err == nil {
		return cause
	}
	return errors.Join(cause, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.create",
		Err: fmt.Errorf("provider %s was not registered and its record was not removed: %w", id, err)})
}

// deleteNewProviderRecord deletes the record of id while it is the one
// written as data, give or take its deletion marker. A record that is gone or
// is another call's is success.
func (s *BackendProviderStorage) deleteNewProviderRecord(ctx context.Context, deleter linkIndexConditionalDeleter,
	id string, data []byte) error {
	key := providerRecKey(id)
	expected := data
	for attempt := 0; attempt < providerMarkerAttempts; attempt++ {
		deleted, err := deleter.CompareAndDelete(ctx, key, expected)
		if err != nil || deleted {
			return err
		}
		raw, err := s.kv.Get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return nil
			}
			return err
		}
		same, err := sameButDeletionMarker(raw, data)
		if err != nil || !same {
			return err
		}
		expected = raw
	}
	return &IAMMessageError{Message: "the provider kept changing while its record was removed"}
}

// sameButDeletionMarker reports whether two stored provider records differ at
// most in DeletePending and Updated, the fields the deletion marker writes.
func sameButDeletionMarker(a, b []byte) (bool, error) {
	var left, right ExternalProvider
	if err := json.Unmarshal(a, &left); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &right); err != nil {
		return false, err
	}
	left.DeletePending, left.Updated = right.DeletePending, right.Updated
	return reflect.DeepEqual(left, right), nil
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
	p, err := s.GetProvider(ctx, tenantID, string(idData))
	if err != nil {
		return nil, err
	}
	// An index left behind by a rename whose release failed still names the
	// renamed provider: the old name does not resolve to it.
	if p.Name != name {
		return nil, ErrProviderNotFound
	}
	return p, nil
}

// UpdateProvider routes by tenantID, reconciles a changed name index, and writes.
// A failure to release the old name of a renamed provider is returned as an
// internal error, the rename having landed; the next registration of the old
// name repairs the stale index.
func (s *BackendProviderStorage) UpdateProvider(ctx context.Context, provider *ExternalProvider) error {
	const op = "iam.federation.provider.update"
	if err := provider.Validate(); err != nil {
		return err
	}
	ctx = withTenant(ctx, provider.TenantID)
	existing, err := s.GetProvider(ctx, provider.TenantID, provider.ID)
	if err != nil {
		return err
	}
	if existing.Name != provider.Name {
		taken, err := s.providerNameTaken(ctx, provider.Name)
		if err != nil {
			return err
		}
		if taken {
			return &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   op,
				Err:  &ProviderNameExistsError{Name: provider.Name},
			}
		}
	}
	provider.Updated = time.Now()
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	if err := s.kv.Put(ctx, providerRecKey(provider.ID), data); err != nil {
		return err
	}
	if err := s.kv.Put(ctx, providerNameIdxKey(provider.Name), []byte(provider.ID)); err != nil {
		return err
	}
	if existing.Name != provider.Name {
		// The old name is released after the record is written, so the
		// release sees the provider under its new name. A failed release is
		// returned, but the rename has landed and is not undone: the index
		// left behind is stale, and the next registration of the old name
		// repairs it.
		if err := s.releaseProviderName(ctx, existing.Name, provider.ID); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op,
				Err: fmt.Errorf("provider %s is renamed but its old name index was not released: %w", provider.ID, err)}
		}
	}
	return nil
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
			return providerReplacedError(providerID)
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

// updateProviderAt writes provider only while the stored record is still
// the version read: it compares the raw record it read and swaps it with
// CompareAndSwap, so an update authorized against one version never lands
// on another. A store without CompareAndSwap is refused. A failure to release
// the old name of a renamed provider is returned as an internal error, the
// rename having landed; the next registration of the old name repairs the
// stale index.
func (s *BackendProviderStorage) updateProviderAt(ctx context.Context, provider *ExternalProvider, read providerVersion) error {
	const op = "iam.federation.provider.update"
	if err := provider.Validate(); err != nil {
		return err
	}
	reserver, ok := s.kv.(linkIndexReserver)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &LinkStoreUnguardedError{}}
	}
	ctx = withTenant(ctx, provider.TenantID)
	raw, err := s.kv.Get(ctx, providerRecKey(provider.ID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return ErrProviderNotFound
		}
		return err
	}
	var existing ExternalProvider
	if err := json.Unmarshal(raw, &existing); err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	if !read.matches(&existing) {
		return providerChangedConflict(op, provider.ID)
	}
	if existing.Name != provider.Name {
		taken, err := s.providerNameTaken(ctx, provider.Name)
		if err != nil {
			return err
		}
		if taken {
			return &dberrors.QBError{
				Code: dberrors.ErrAlreadyExists,
				Op:   op,
				Err:  &ProviderNameExistsError{Name: provider.Name},
			}
		}
	}
	provider.Updated = time.Now()
	data, err := json.Marshal(provider)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	swapped, err := reserver.CompareAndSwap(ctx, providerRecKey(provider.ID), raw, data)
	if err != nil {
		return err
	}
	if !swapped {
		return providerChangedConflict(op, provider.ID)
	}
	if err := s.kv.Put(ctx, providerNameIdxKey(provider.Name), []byte(provider.ID)); err != nil {
		return err
	}
	if existing.Name != provider.Name {
		// Released after the record swap, so the release sees the provider
		// under its new name. A failed release is returned, but the rename
		// has landed and is not undone: the stale index left behind is
		// repaired by the next registration of the old name.
		if err := s.releaseProviderName(ctx, existing.Name, provider.ID); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op,
				Err: fmt.Errorf("provider %s is renamed but its old name index was not released: %w", provider.ID, err)}
		}
	}
	return nil
}

// DeleteProvider routes by tenantID and removes the record plus name index.
func (s *BackendProviderStorage) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	return s.DeleteProviderIf(ctx, tenantID, providerID, time.Time{})
}

// DeleteProviderIf deletes the provider only while the stored provider is
// the incarnation created at created: the record is removed with the
// store's compare-and-delete against the value read, so a provider
// re-registered under the ID since is left alone and the call returns a
// conflict. The name index goes only while it still names this provider; a
// failure to release it is returned as an internal error, the record being
// already deleted. A store without a compare-and-delete refuses the delete.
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
			return providerReplacedError(providerID)
		}
		deleted, err := deleter.CompareAndDelete(ctx, key, raw)
		if err != nil {
			return err
		}
		if !deleted {
			continue
		}
		// The name index is released only while it names this provider: a
		// provider registered since under the name keeps its index (a false
		// result is success). A failed release is returned: a stale index
		// would block registering the name again.
		if err := s.releaseProviderName(ctx, stored.Name, providerID); err != nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.provider.delete",
				Err: fmt.Errorf("provider %s is deleted but its name index was not released: %w", providerID, err)}
		}
		return nil
	}
	return &dberrors.QBError{Code: dberrors.ErrConflict, Op: "iam.federation.provider.delete",
		Err: &IAMMessageError{Message: "the provider kept changing while it was deleted"}}
}

// releaseProviderName removes the name index of name while it names the
// provider id. A false compare (the index is absent or names another
// provider) is success. When the delete happened and record id was written
// again under name in the meantime, the index is put back, so a provider
// re-registered between the caller's check and this delete keeps its name.
func (s *BackendProviderStorage) releaseProviderName(ctx context.Context, name, id string) error {
	const op = "iam.federation.provider.release"
	deleter, ok := s.kv.(linkIndexConditionalDeleter)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &LinkStoreUnguardedError{}}
	}
	reserver, ok := s.kv.(linkIndexReserver)
	if !ok {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &LinkStoreUnguardedError{}}
	}
	key := providerNameIdxKey(name)
	deleted, err := deleter.CompareAndDelete(ctx, key, []byte(id))
	if err != nil {
		return err
	}
	if !deleted {
		return nil
	}
	raw, err := s.kv.Get(ctx, providerRecKey(id))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	var p ExternalProvider
	if err := json.Unmarshal(raw, &p); err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	if p.Name != name {
		return nil
	}
	_, err = reserver.PutIfAbsent(ctx, key, []byte(id))
	return err
}

// providerNameTaken reports whether name is held by a live provider. Every
// writer writes the record before the index, so an index that names a
// provider whose record is missing, or is stored under another name, is
// stale: it is released and the index read again. Any other read failure is
// returned, so the caller refuses the registration.
func (s *BackendProviderStorage) providerNameTaken(ctx context.Context, name string) (bool, error) {
	const op = "iam.federation.provider.name"
	key := providerNameIdxKey(name)
	for attempt := 0; attempt < providerMarkerAttempts; attempt++ {
		idData, err := s.kv.Get(ctx, key)
		if err != nil {
			if dberrors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		id := string(idData)
		raw, err := s.kv.Get(ctx, providerRecKey(id))
		switch {
		case err == nil:
			var p ExternalProvider
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
			}
			if p.Name == name {
				return true, nil
			}
		case !dberrors.IsNotFound(err):
			return false, err
		}
		if err := s.releaseProviderName(ctx, name, id); err != nil {
			return false, err
		}
	}
	return true, nil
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
	// reserver is kv's guarded-create surface; nil when kv has none, and
	// then CreateLink refuses rather than write the external index unguarded.
	reserver linkIndexReserver
}

// linkIndexReserver is the guarded-create surface CreateLink reserves a
// subject's external index with, so two concurrent creates of one subject
// cannot both win.
type linkIndexReserver interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (stored bool, err error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (swapped bool, err error)
}

// linkIndexConditionalDeleter removes a key only while it holds an expected
// value.
type linkIndexConditionalDeleter interface {
	CompareAndDelete(ctx context.Context, key string, expected []byte) (deleted bool, err error)
}

// releasedLinkIndexPrefix marks an external index entry its owner released on
// a store without CompareAndDelete. The marker stays as a tombstone: a reader
// treats it as naming no link, and a creator claims it with CompareAndSwap.
const releasedLinkIndexPrefix = "released:"

// isReleasedLinkIndex reports whether an external index value was released.
func isReleasedLinkIndex(value []byte) bool {
	return strings.HasPrefix(string(value), releasedLinkIndexPrefix)
}

// LinkStoreUnguardedError reports a link store that offers no guarded create,
// on which a link cannot be written without racing a concurrent create.
type LinkStoreUnguardedError struct{}

func (*LinkStoreUnguardedError) Error() string {
	return "federation link store has no guarded create"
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
	if s.reserver == nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.create", Err: &LinkStoreUnguardedError{}}
	}
	link.ID = ensureTenantEncoded(link.TenantID, link.ID)
	ctx = withTenant(ctx, link.TenantID)
	if _, err := s.kv.Get(ctx, linkRecKey(link.ID)); err == nil {
		return ErrLinkAlreadyExists
	}
	extKey := linkExternalIdxKey(link.ProviderID, link.ExternalID)
	// The check still counts a link only the legacy index names; the guarded
	// reservation below decides between concurrent creates of the subject.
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
	// The record is written before the external index is reserved, so an
	// index entry always names a record while its write is in flight: an
	// entry whose record is missing was left by an interrupted write and
	// externalLinkTaken reclaims it. A write that fails part-way removes
	// what it already wrote, so no partial link is left behind to hold the
	// external subject. The external index is released only while it still
	// names this link.
	if err := s.kv.Put(ctx, linkRecKey(link.ID), data); err != nil {
		if delErr := s.deleteIfPresent(ctx, linkRecKey(link.ID)); delErr != nil {
			return errors.Join(err, delErr)
		}
		return err
	}
	// A released tombstone is claimed: its releaser never deletes it, so no
	// delayed release can remove this reservation.
	stored, err := s.reserveExternalIndex(ctx, extKey, link.ID)
	if err != nil {
		return s.undoLinkWrite(ctx, err, extKey, link.ID, linkRecKey(link.ID))
	}
	if !stored {
		if delErr := s.deleteIfPresent(ctx, linkRecKey(link.ID)); delErr != nil {
			return errors.Join(linkExternalExists(link.ExternalID), delErr)
		}
		return linkExternalExists(link.ExternalID)
	}
	if err := s.kv.Put(ctx, linkUserIdxKey(link.UserID, link.ID), []byte(link.ID)); err != nil {
		return s.undoLinkWrite(ctx, err, extKey, link.ID, linkRecKey(link.ID))
	}
	if err := s.writeLegacyExternalIndex(ctx, link); err != nil {
		_, fullID := decodeTenantID(link.ID)
		if legacyErr := s.deleteLegacyExternalIndex(ctx, link, fullID); legacyErr != nil {
			err = errors.Join(err, legacyErr)
		}
		return s.undoLinkWrite(ctx, err, extKey, link.ID, linkUserIdxKey(link.UserID, link.ID), linkRecKey(link.ID))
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

// deleteExternalIndexIfOwned removes the external index entry extKey only
// while it names linkID, so a create or delete that lost a race never removes
// the entry of the link that won it. It reports whether it removed the entry.
// It never deletes the key unconditionally: with CompareAndDelete it deletes
// in one step; otherwise it swaps the entry to a released marker that stays
// as a tombstone, which readers treat as naming no link and a creator claims
// (reserveExternalIndex). With no delete after the swap, a delayed release
// cannot remove a later reservation.
func (s *BackendFederationStorage) deleteExternalIndexIfOwned(ctx context.Context, extKey, linkID string) (bool, error) {
	if d, ok := s.kv.(linkIndexConditionalDeleter); ok {
		return d.CompareAndDelete(ctx, extKey, []byte(linkID))
	}
	if s.reserver == nil {
		return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.release", Err: &LinkStoreUnguardedError{}}
	}
	swapped, err := s.reserver.CompareAndSwap(ctx, extKey, []byte(linkID), []byte(releasedLinkIndexPrefix+linkID))
	if err != nil {
		return false, err
	}
	return swapped, nil
}

// reserveExternalIndex reserves extKey for linkID: it stores the entry when
// absent, or claims it with CompareAndSwap when it holds a released tombstone.
// It reports whether linkID now holds the entry.
func (s *BackendFederationStorage) reserveExternalIndex(ctx context.Context, extKey, linkID string) (bool, error) {
	for attempt := 0; attempt < 2; attempt++ {
		stored, err := s.reserver.PutIfAbsent(ctx, extKey, []byte(linkID))
		if err != nil || stored {
			return stored, err
		}
		value, err := s.kv.Get(ctx, extKey)
		if err != nil {
			if dberrors.IsNotFound(err) {
				// Released by CompareAndDelete since the PutIfAbsent: retry once.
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

// undoLinkWrite deletes keys a failed CreateLink already wrote and returns
// the write error, joined with any cleanup error (never replaced by it).
func (s *BackendFederationStorage) undoLinkWrite(ctx context.Context, writeErr error, extKey, linkID string, keys ...string) error {
	errs := []error{writeErr}
	if _, err := s.deleteExternalIndexIfOwned(ctx, extKey, linkID); err != nil {
		errs = append(errs, err)
	}
	for _, key := range keys {
		if err := s.kv.Delete(ctx, key); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 1 {
		return writeErr
	}
	return errors.Join(errs...)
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
	extKey := linkExternalIdxKey(providerID, externalID)
	if value, err := s.kv.Get(ctx, extKey); err == nil {
		if !isReleasedLinkIndex(value) {
			reclaimed, err := s.reclaimOrphanExternalIndex(ctx, extKey, value)
			if err != nil {
				return false, err
			}
			if !reclaimed {
				return true, nil
			}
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
		if _, err := s.deleteExternalIndexIfOwned(ctx, entry.key, entry.raw); err != nil {
			return err
		}
	}
	return nil
}

// reclaimOrphanExternalIndex removes an external index entry whose link
// record does not exist and reports whether it did. A link write stores its
// record before it reserves the index, so such an entry cannot belong to a
// write in flight: it was left by an interrupted write and would otherwise
// hold the external subject for good. The entry is removed only while it
// still holds the value read. A record lookup error leaves the entry alone.
func (s *BackendFederationStorage) reclaimOrphanExternalIndex(ctx context.Context, extKey string, value []byte) (bool, error) {
	_, fullID := decodeTenantID(string(value))
	if _, err := s.kv.Get(ctx, linkRecKey(fullID)); err == nil {
		return false, nil
	} else if !dberrors.IsNotFound(err) {
		return false, err
	}
	deleted, err := s.deleteExternalIndexIfOwned(ctx, extKey, string(value))
	if err != nil {
		return false, err
	}
	return deleted, nil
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

// writeLegacyExternalIndex writes the legacy external-id index entry of link
// for nodes still on the old code during a rolling upgrade: they read only
// the legacy key, so without it they would not see the link and could bind
// the subject a second time. An entry already present is left alone: every
// reader verifies the record it names.
func (s *BackendFederationStorage) writeLegacyExternalIndex(ctx context.Context, link *FederatedIdentity) error {
	_, err := s.reserver.PutIfAbsent(ctx, legacyLinkExternalIdxKey(link.ProviderID, link.ExternalID), []byte(link.ID))
	return err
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
	moved := existing.ExternalID != link.ExternalID || existing.ProviderID != link.ProviderID
	newExtKey := linkExternalIdxKey(link.ProviderID, link.ExternalID)
	if moved {
		if s.reserver == nil {
			return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.update", Err: &LinkStoreUnguardedError{}}
		}
		refused := &dberrors.QBError{
			Code: dberrors.ErrAlreadyExists,
			Op:   "iam.federation.link.update",
			Err:  &LinkExternalExistsError{ExternalID: link.ExternalID},
		}
		taken, lookupErr := s.externalLinkTaken(ctx, link.ProviderID, link.ExternalID)
		if lookupErr != nil {
			return lookupErr
		}
		if taken {
			return refused
		}
		// The destination is reserved before the source is released, so a
		// concurrent create of the destination either wins the reservation
		// or loses to it, and a failed move leaves the old index naming the
		// link.
		reserved, err := s.reserveExternalIndex(ctx, newExtKey, link.ID)
		if err != nil {
			return err
		}
		if !reserved {
			return refused
		}
	}
	// undo releases the reserved destination, and its legacy entry, after a
	// later write failed.
	undo := func(err error) error {
		if !moved {
			return err
		}
		if _, cleanupErr := s.deleteExternalIndexIfOwned(ctx, newExtKey, link.ID); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		if cleanupErr := s.deleteLegacyExternalIndex(ctx, link, fullID); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return err
	}
	if moved {
		if err := s.writeLegacyExternalIndex(ctx, link); err != nil {
			return undo(err)
		}
	}
	if existing.UserID != link.UserID {
		_ = s.kv.Delete(ctx, linkUserIdxKey(existing.UserID, link.ID))
		if err := s.kv.Put(ctx, linkUserIdxKey(link.UserID, link.ID), []byte(link.ID)); err != nil {
			return undo(err)
		}
	}
	data, err := json.Marshal(link)
	if err != nil {
		return undo(&dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.federation.link.update", Err: err})
	}
	if err := s.kv.Put(ctx, linkRecKey(fullID), data); err != nil {
		return undo(err)
	}
	if moved {
		_ = s.releaseExternalIndex(ctx, existing)
		_ = s.deleteLegacyExternalIndex(ctx, existing, fullID)
	}
	return nil
}

// DeleteLink decodes the tenant and removes the record plus both indexes.
// The record is removed last and only once its external-id index entry is
// gone: a failed index delete returns the error and leaves a link a retry
// can find and finish removing.
func (s *BackendFederationStorage) DeleteLink(ctx context.Context, linkID string) error {
	tenantID, fullID := decodeTenantID(linkID)
	ctx = withTenant(ctx, tenantID)
	link, err := s.getRouted(ctx, fullID)
	if err != nil {
		return err
	}
	if err := s.releaseExternalIndex(ctx, link); err != nil {
		return err
	}
	_ = s.deleteLegacyExternalIndex(ctx, link, fullID)
	_ = s.kv.Delete(ctx, linkUserIdxKey(link.UserID, fullID))
	return s.kv.Delete(ctx, linkRecKey(fullID))
}

// releaseExternalIndex removes the external index entry of a stored link
// only while the entry names that link: an entry a later link of the same
// subject has taken over is left alone. An entry still carrying the link's
// own released marker (left by an earlier release whose final Delete
// failed) is removed. When the final Delete fails here, the entry is put
// back to name the link, so the link that stays stored still resolves.
func (s *BackendFederationStorage) releaseExternalIndex(ctx context.Context, link *FederatedIdentity) error {
	key := linkExternalIdxKey(link.ProviderID, link.ExternalID)
	deleted, err := s.deleteExternalIndexIfOwned(ctx, key, link.ID)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		if deleted && s.reserver != nil {
			_, _ = s.reserver.CompareAndSwap(ctx, key, []byte(releasedLinkIndexPrefix+link.ID), []byte(link.ID))
		}
		return err
	}
	// An entry that names another link, or holds this link's released
	// marker, is not this link's to remove: a released marker stays a
	// tombstone, since deleting it could remove a creator's claim.
	return nil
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
		_ = s.releaseExternalIndex(ctx, link)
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
// tenant is known) so TakeState routes to the owning tenant.
type BackendStateStorage struct {
	kv      interfaces.KVStore
	tenants tenantLister
	// deleter is kv's guarded delete, or nil when kv has none; TakeState
	// needs it and refuses without it.
	deleter linkIndexConditionalDeleter
}

// NewBackendStateStorage constructs a persistent, per-tenant state store. The
// tenants lister is optional and used only by CleanupExpired.
func NewBackendStateStorage(kv interfaces.KVStore, tenants tenantLister) *BackendStateStorage {
	// The guarded delete is a capability of the store, asserted once here and
	// never emulated with a read followed by a plain delete.
	deleter, _ := kv.(linkIndexConditionalDeleter)
	return &BackendStateStorage{kv: kv, tenants: tenants, deleter: deleter}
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

// TakeState decodes the tenant, reads the state and removes it with a guarded
// delete of the bytes it read. Only the caller whose delete removes the state
// gets it; every other caller gets ErrStateNotFound. A store without a guarded
// delete refuses the take.
func (s *BackendStateStorage) TakeState(ctx context.Context, token string) (*LoginState, error) {
	const op = "iam.federation.state.take"
	if s.deleter == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &guardedDeleteUnsupportedError{op: op}}
	}
	tenantID, fullToken := decodeTenantID(token)
	ctx = withTenant(ctx, tenantID)
	key := fedStateKey(fullToken)
	data, err := s.kv.Get(ctx, key)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil, ErrStateNotFound
		}
		return nil, err
	}
	deleted, err := s.deleter.CompareAndDelete(ctx, key, data)
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrStorage, Op: op, Err: err}
	}
	if !deleted {
		return nil, ErrStateNotFound
	}
	var state LoginState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	return &state, nil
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
