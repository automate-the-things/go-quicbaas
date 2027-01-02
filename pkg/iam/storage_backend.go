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

// Package iam provides identity and access management for QuicBaaS.
package iam

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ErrAlreadyExists is a generic error for duplicate resources.
var ErrAlreadyExists = &dberrors.QBError{
	Code: dberrors.ErrAlreadyExists,
	Op:   "iam.storage",
	Err:  &ResourceAlreadyExistsError{},
}

// Key prefixes for IAM data following the architecture spec.
// All IAM data uses the reserved prefix `__iam:`.
const (
	// Root prefix for all IAM data.
	KeyPrefixIAM = "__iam:"

	// Tenant keys.
	KeyPrefixTenant         = "__iam:tenant:"
	KeyPrefixTenantSettings = ":settings"
	KeyPrefixTenantQuota    = ":quota"

	// Identity keys (scoped by tenant). User keys are absent: the user record
	// lives in qrdb (qrdbadapter.QRDBUserStorage), not the BaaS KVStore.
	KeyPrefixRole   = ":role:"
	KeyPrefixPolicy = ":policy:"

	// OAuth2/OIDC keys (scoped by tenant).
	KeyPrefixApp      = ":app:"
	KeyPrefixToken    = ":token:"
	KeyPrefixAuthCode = ":authcode:"

	// Session keys (scoped by tenant).
	KeyPrefixSession = ":session:"

	// Tenant-scoped secondary indexes. The segment deliberately sits OUTSIDE
	// the record prefixes above (`:idx:` rather than under `:role:`) so a
	// record listing — ListRoles scans `__iam:tenant:<id>:role:` — never sweeps
	// up index entries and tries to decode one as a record.
	KeyPrefixRoleNameIndex = ":idx:rolename:"

	// Global indexes. The username, email, and PIV-thumbprint lookup indexes
	// moved to qrdb with the user record (phase C1-F); only the app index
	// remains BaaS-owned.
	KeyPrefixAppIndex = "__iam:idx:app:"
)

// BackendStorage implements the BaaS-owned IAM storage interfaces using
// interfaces.KVStore: TenantStorage, RoleStorage, PolicyStorage,
// AppStorage, and TokenStorage. It works with any backend (memory, pebble,
// raft) via the clean KVStore interface, providing an abstraction layer that
// hides backend implementation details.
//
// User persistence is NOT a BackendStorage responsibility: it is owned by the
// embedded qrdb node (qrdbadapter.QRDBUserStorage) so the broker and the qrdb
// policy decision point share one user record. BackendStorage therefore does
// NOT satisfy UserStorage and holds no user keys; tenant deletion deprovisions
// users through the routed UserStorage (DefaultTenantManager.DeleteTenant).
type BackendStorage struct {
	kv interfaces.KVStore

	// creator is kv's guarded create, or nil when kv cannot decide a
	// conditional create. Tenant creation needs it and refuses without it.
	creator tenantCreator

	// deleter is kv's guarded delete, or nil when kv has none. Taking a
	// one-time record needs it and refuses without it.
	deleter linkIndexConditionalDeleter

	// swapper is kv's guarded replace, or nil when kv has none. Restoring an
	// application only while it holds an expected record, and a fleet
	// enrolment claim, need it and refuse without it.
	swapper appSwapper

	// logger receives operator-facing events; nil means they are dropped.
	logger storageLogger
}

// tenantCreator is a store that decides a conditional create itself:
// PutIfAbsent stores value only when key is absent and reports whether it
// did, so of two concurrent creates of one key exactly one stores.
type tenantCreator interface {
	PutIfAbsent(ctx context.Context, key string, value []byte) (stored bool, err error)
}

// NewBackendStorage creates a new IAM storage backed by a KVStore.
// The KVStore abstracts the underlying storage (memory, PebbleDB, Raft).
func NewBackendStorage(kv interfaces.KVStore, opts ...StorageOption) *BackendStorage {
	o := applyStorageOptions(opts)
	// The guarded create is a capability of the store, asserted once here
	// and never emulated: a read followed by a write cannot decide a create.
	creator, _ := kv.(tenantCreator)
	// The guarded delete is asserted the same way: a read followed by a
	// plain delete cannot decide which caller took a one-time record.
	deleter, _ := kv.(linkIndexConditionalDeleter)
	// The guarded replace is asserted the same way.
	swapper, _ := kv.(appSwapper)
	return &BackendStorage{
		kv:      kv,
		creator: creator,
		deleter: deleter,
		swapper: swapper,
		logger:  o.logger,
	}
}

// appSwapper is a store that replaces a key's value only while it holds an
// expected value, and reports whether it did.
type appSwapper interface {
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// Compile-time interface checks. UserStorage is intentionally absent:
// BackendStorage no longer persists users (qrdb owns the user record).
var (
	_ TenantStorage = (*BackendStorage)(nil)
	_ RoleStorage   = (*BackendStorage)(nil)
	_ AppStorage    = (*BackendStorage)(nil)
	_ TokenStorage  = (*BackendStorage)(nil)
	_ PolicyStorage = (*BackendStorage)(nil)
)

// -----------------------------------------------------------------------------
// Key helpers
// -----------------------------------------------------------------------------

// tenantKey returns the key for a tenant record.
func tenantKey(tenantID string) string {
	return KeyPrefixTenant + tenantID
}

// tenantSettingsKey returns the key for tenant settings.
func tenantSettingsKey(tenantID string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixTenantSettings
}

// tenantQuotaKey returns the key for tenant quota.
func tenantQuotaKey(tenantID string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixTenantQuota
}

// roleKey returns the key for a role record.
func roleKey(tenantID, roleID string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixRole + roleID
}

// roleNameIndexKey returns the key of the tenant-scoped role-name index entry.
// The value stored under it is the role ID, mirroring the tenant->app index
// (appTenantKey), whose value is likewise the record's own identifier.
func roleNameIndexKey(tenantID, name string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixRoleNameIndex + name
}

// policyKey returns the key for a policy record.
func policyKey(tenantID, policyName string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixPolicy + policyName
}

// appKey returns the tenant-scoped key for an OAuth2 application. The tenant
// is parsed from the clientID (format app_<tenant>_<suffix>) so two tenants
// cannot collide on a global clientID slot.
func appKey(tenantID, clientID string) string {
	return KeyPrefixIAM + "app:" + tenantID + ":" + clientID
}

// legacyAppKey returns the global key of a client ID. It names no tenant. New
// writes store only the owner under it; an older build stored a full copy of
// the application.
func legacyAppKey(clientID string) string {
	return KeyPrefixIAM + "app:" + clientID
}

// appTenantContext scopes ctx to the tenant an application record names.
//
// The IAM KVStore routes every read and write by the tenant bound to the
// CONTEXT, never by the tenant segment in the key
// (pkg/server/tenant_kvstore.go tenantFromAnyContext), and a barrier-isolated
// tenant's records live in that tenant's own store. An application therefore
// has to be addressed under its OWN tenant on both sides, or the write and the
// read pick different namespaces.
//
// That divergence is go-quicbaas#644: POST /api/v1/fleet/enroll is a public
// route, so it carries no identity and its context named no tenant, while POST
// /oauth2/token scopes its context to the tenant encoded in the client id. The
// record was written into the shared store and looked for in the tenant's, so
// every credential the register endpoint issued was refused with
// invalid_client on its first use. The same shape was fixed for pooled
// accounts in #535 and for projects in #634.
//
// The record's tenant overrides whatever the context carried: the record is the
// authority, and a caller allowed to name another tenant was admitted by the
// management surface (AppManager.GetAppInTenant / UpdateAppInTenant /
// DeleteAppInTenant) before reaching this store.
func appTenantContext(ctx context.Context, tenantID string) context.Context {
	if tenantID == "" {
		return ctx
	}
	return tenantctx.WithTenant(ctx, tenantID)
}

// tenantCatalogContext scopes ctx to the system namespace, where the tenant
// catalog lives.
//
// The IAM KVStore routes by the tenant bound to the context, so a tenant
// record must not be addressed under whichever tenant the caller happens to
// carry: a barrier tenant created from an unbound context (self-registration)
// would be written in the shared store and then looked for in the tenant's
// own store when its admin reads it. Every tenant record read and write goes
// through the system namespace instead, so both sides meet.
func tenantCatalogContext(ctx context.Context) context.Context {
	return tenantctx.WithSystem(ctx)
}

// appTenantKey returns the key for app lookup by tenant.
func appTenantKey(tenantID, clientID string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixApp + clientID
}

// tokenKey returns the tenant-scoped key for a token record. Scoping by tenant
// isolates per-tenant token state and prevents a forged JTI in one tenant from
// resolving a token in another.
func tokenKey(tenantID, jti string) string {
	return KeyPrefixIAM + "token:" + tenantID + ":" + jti
}

// revocationGenerationKey returns the key of an account's revocation
// generation.
func revocationGenerationKey(tenantID string, uid uint64) string {
	return KeyPrefixIAM + "revgen:" + tenantID + ":" + strconv.FormatUint(uid, 10)
}

// tokenValueKey returns the key for token lookup by value.
func tokenValueKey(tokenValue string) string {
	return KeyPrefixIAM + "tokenval:" + tokenValue
}

// tokenValueIndexContext strips the ambient tenant so the refresh-token value
// index is written to, and read from, the SHARED store on both sides.
//
// The index is the ONLY handle a refresh carries. A client presents an opaque
// secret and nothing else, so POST /api/v1/iam/refresh runs with no bearer and
// therefore no tenant in context — while issuance runs inside the login's
// tenant-scoped context. Since the IAM KVStore routes by that context, writing
// the index under the issuing tenant buried it in that tenant's own keyspace
// (its barrier for a dedicated tenant, its namespace within the shared store
// for a prefix tenant), where the untenanted redemption read can never reach
// it: every non-system-tenant session was unrenewable and its first refresh
// 401'd (go-quicbaas #274).
//
// The empty tenant is SAFE to write under, and is not a new keyspace: qrdb's
// store resolver treats "" and the system tenant id as the same tenant and
// canonicalizes both to one namespace (tenant.IdentityNamespace), so this
// reaches exactly the store the system tenant already used on both sides —
// which is why the defect stayed invisible until the first tenant login, and
// why system-tenant credentials issued before this fix keep resolving.
//
// Only this POINTER is global. Its value is "<tenantID>:<jti>" and
// GetTokenByValue re-scopes the context from it before reading the token
// record, so the record itself — subject, scopes, frozen session context —
// stays inside the tenant's own store. The index key is the SHA-256 of a
// 256-bit secret, so resolving an entry requires already holding the
// credential, and a sealed barrier tenant still fails closed on the record read
// that follows.
//
// This assumes no ORCHESTRATION tenant is bound to a token-storage context:
// the routing store reads the orchestration context key when the IAM one is
// empty (pkg/server tenantFromAnyContext), and pkg/iam cannot clear a key it
// must not depend on. Token issuance and refresh are IAM request paths, and
// the orchestration key is stamped only by the orchestrator handlers, so the
// two never meet — a future path that stamps both would have to re-check this.
func tokenValueIndexContext(ctx context.Context) context.Context {
	return tenantctx.WithTenant(ctx, "")
}

// authCodeKey returns the key for an authorization code.
func authCodeKey(code string) string {
	return KeyPrefixIAM + "authcode:" + code
}

// sessionKey returns the key for a session record.
func sessionKey(tenantID, sessionID string) string {
	return KeyPrefixTenant + tenantID + KeyPrefixSession + sessionID
}

// -----------------------------------------------------------------------------
// Storage operations helpers (using clean interfaces.KVStore)
// -----------------------------------------------------------------------------

// put stores a value using the KVStore.
func (s *BackendStorage) put(ctx context.Context, key string, value []byte) error {
	return s.kv.Put(ctx, key, value)
}

// get retrieves a value using the KVStore.
func (s *BackendStorage) get(ctx context.Context, key string) ([]byte, error) {
	data, err := s.kv.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	// Some stores (the qrdb in-memory store among them) answer a missing key
	// with no value and no error. A nil value is not found, so the creates'
	// existence checks do not read it as a record. An empty, non-nil value is
	// still a stored value.
	if data == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.storage.get", Err: fmt.Errorf("key %q not found", key)}
	}
	return data, nil
}

// delete removes a value using the KVStore.
func (s *BackendStorage) delete(ctx context.Context, key string) error {
	return s.kv.Delete(ctx, key)
}

// list retrieves all values with a given key prefix using Scan.
func (s *BackendStorage) list(ctx context.Context, prefix string) ([][]byte, error) {
	var values [][]byte
	err := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		// Make a copy of the value since the callback slice may be reused
		valueCopy := make([]byte, len(value))
		copy(valueCopy, value)
		values = append(values, valueCopy)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

// deleteByPrefix deletes all keys matching the given prefix.
func (s *BackendStorage) deleteByPrefix(ctx context.Context, prefix string) error {
	keys, err := s.kv.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := s.kv.Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// deleteTenantApps deletes every application the index of tenantID names. The
// index entry of an application goes last, so a deletion that failed finds the
// application again when it is repeated.
func (s *BackendStorage) deleteTenantApps(ctx context.Context, tenantID string) error {
	// The tenant's own store holds both the index entries and the records.
	ctx = appTenantContext(ctx, tenantID)
	prefix := appTenantKey(tenantID, "")
	entries, err := s.kv.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := s.deleteTenantApp(ctx, tenantID, strings.TrimPrefix(entry, prefix)); err != nil {
			return err
		}
	}
	return nil
}

// deleteTenantApp deletes one application of a tenant that is being deleted:
// its legacy value, its record or deletion marker, the old global index key and
// its index entry. Every key is the named tenant's; a tenant the client ID
// spells is ignored. The legacy key and the old index key name no tenant, so
// they go only when the legacy value is absent or this tenant's. The record is
// not decoded, so a corrupt one does not block the deletion. An update of this
// build only swaps a record that is there, and a full copy that an older build
// writes back does not answer once the index entry is gone. ctx is already
// scoped to tenantID.
func (s *BackendStorage) deleteTenantApp(ctx context.Context, tenantID, clientID string) error {
	gone, err := s.deleteOwnLegacyApp(ctx, "iam.tenant.delete.app", tenantID, clientID)
	if err != nil {
		return err
	}
	keys := []string{appKey(tenantID, clientID)}
	if gone {
		keys = append(keys, KeyPrefixAppIndex+clientID)
	}
	for _, key := range append(keys, appTenantKey(tenantID, clientID)) {
		if err := s.delete(ctx, key); err != nil && !dberrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// deleteOwnLegacyApp deletes the legacy value of clientID while it is
// tenantID's, and reports whether the legacy key is empty then. ctx is already
// scoped to tenantID.
func (s *BackendStorage) deleteOwnLegacyApp(ctx context.Context, op, tenantID, clientID string) (bool, error) {
	for range guardedAppRounds {
		legacy, err := s.readLegacyApp(ctx, op, clientID)
		if err != nil || !legacy.of(tenantID, clientID) {
			return err == nil && legacy.state == legacyAppAbsent, err
		}
		won, err := s.deleter.CompareAndDelete(ctx, legacyAppKey(clientID), legacy.raw)
		if err != nil || won {
			return won, err
		}
	}
	return false, appChangedError(op)
}

// -----------------------------------------------------------------------------
// TenantStorage implementation
// -----------------------------------------------------------------------------

// CreateTenant stores a new tenant. The record is created atomically with
// the kv's PutIfAbsent, so two creates of one ID cannot both write (the
// second would overwrite the first's SelfRegistration); a kv without
// PutIfAbsent is refused rather than raced with a get-then-put.
func (s *BackendStorage) CreateTenant(ctx context.Context, tenant *Tenant) error {
	data, err := json.Marshal(tenant)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.create", Err: err}
	}

	if s.creator == nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.tenant.create",
			Err:  errTenantCreateUnsupported,
		}
	}

	// The store decides the create once: of two concurrent creates of one
	// id, exactly one stores and the other is told the id is taken.
	stored, err := s.creator.PutIfAbsent(tenantCatalogContext(ctx), tenantKey(tenant.ID), data)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrStorage, Op: "iam.tenant.create", Err: err}
	}
	if !stored {
		return ErrAlreadyExists
	}
	return nil
}

// errTenantCreateUnsupported is CreateTenant's answer on a kv that cannot
// create a record only when its key is absent.
var errTenantCreateUnsupported = errors.New("iam: tenant storage cannot create a tenant record atomically")

// GetTenant retrieves a tenant by ID.
func (s *BackendStorage) GetTenant(ctx context.Context, id string) (*Tenant, error) {
	data, err := s.get(tenantCatalogContext(ctx), tenantKey(id))
	if err != nil {
		return nil, err
	}

	var tenant Tenant
	if err := json.Unmarshal(data, &tenant); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.get", Err: err}
	}

	return &tenant, nil
}

// UpdateTenant updates an existing tenant.
func (s *BackendStorage) UpdateTenant(ctx context.Context, tenant *Tenant) error {
	_, err := s.ModifyTenant(ctx, tenant.ID, func(stored *Tenant) { *stored = *tenant })
	return err
}

// ModifyTenant applies change to the stored tenant and swaps the result
// against the bytes it read; when another writer was first, it reads again and
// applies change to the new record.
func (s *BackendStorage) ModifyTenant(ctx context.Context, id string, change func(*Tenant)) (*Tenant, error) {
	const op = "iam.tenant.update"
	key := tenantKey(id)
	ctx = tenantCatalogContext(ctx)

	// The record's SelfRegistration is owned by the fenced
	// Claim/Finish/DiscardSelfRegistration writers: an update keeps the
	// stored SelfRegistration, so a stale read copy never undoes a committed
	// finish or discard. Without CompareAndSwap the update is refused, never
	// put.
	cas, ok := s.kv.(compareAndSwapKV)
	if !ok {
		return nil, &SelfRegistrationClaimError{TenantID: id, Reason: SelfRegistrationClaimUnsupported}
	}
	for range selfRegistrationClaimAttempts {
		raw, err := s.get(ctx, key)
		if err != nil {
			return nil, err
		}
		var next Tenant
		if err := json.Unmarshal(raw, &next); err != nil {
			return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		// A copy, so a change made in place does not reach it.
		selfRegistration := copySelfRegTenant(&next).SelfRegistration
		change(&next)
		next.SelfRegistration = selfRegistration
		data, err := json.Marshal(&next)
		if err != nil {
			return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		swapped, err := cas.CompareAndSwap(ctx, key, raw, data)
		if err != nil {
			return nil, err
		}
		if swapped {
			return &next, nil
		}
	}
	return nil, &dberrors.QBError{Code: dberrors.ErrConflict, Op: op, Err: fmt.Errorf("tenant %s changed during update", id)}
}

// DeleteTenant removes a tenant and all associated BaaS-owned data (cascade
// delete): roles, policies, apps, sessions, settings, and quotas.
// User records live in qrdb and are deprovisioned by
// DefaultTenantManager.DeleteTenant through the routed UserStorage before this
// storage-level cascade runs.
func (s *BackendStorage) DeleteTenant(ctx context.Context, id string) error {
	key := tenantKey(id)

	// Verify tenant exists
	cctx := tenantCatalogContext(ctx)
	_, err := s.get(cctx, key)
	if err != nil {
		return err
	}

	// An application is deleted with guarded deletes; a store without them is
	// refused before the first write.
	if err := s.requireDeletableTenant(ctx, "iam.tenant.delete", id); err != nil {
		return err
	}

	// Cascade delete all tenant data
	tenantPrefix := KeyPrefixTenant + id

	// 1. Delete roles, and the name index that points at them — an index entry
	// left behind would make a recreated tenant's role name look taken.
	rolePrefix := tenantPrefix + KeyPrefixRole
	if err := s.deleteByPrefix(ctx, rolePrefix); err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.tenant.delete.roles",
			Err:  err,
		}
	}
	if err := s.deleteByPrefix(ctx, tenantPrefix+KeyPrefixRoleNameIndex); err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.tenant.delete.role_name_index",
			Err:  err,
		}
	}

	// 2. Delete policies
	policyPrefix := tenantPrefix + KeyPrefixPolicy
	if err := s.deleteByPrefix(ctx, policyPrefix); err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.tenant.delete.policies",
			Err:  err,
		}
	}

	// 3. Delete apps and their indexes
	if err := s.deleteTenantApps(ctx, id); err != nil {
		return &dberrors.QBError{
			Code: conflictOr(err, dberrors.ErrInternal),
			Op:   "iam.tenant.delete.apps",
			Err:  err,
		}
	}

	// 4. Delete sessions
	sessionPrefix := tenantPrefix + KeyPrefixSession
	if err := s.deleteByPrefix(ctx, sessionPrefix); err != nil {
		return &dberrors.QBError{
			Code: dberrors.ErrInternal,
			Op:   "iam.tenant.delete.sessions",
			Err:  err,
		}
	}

	// 5. Delete tenant settings (ignore not found)
	_ = s.delete(ctx, tenantSettingsKey(id))

	// 6. Delete tenant quota (ignore not found)
	_ = s.delete(ctx, tenantQuotaKey(id))

	// 7. Finally delete the tenant record
	return s.delete(cctx, key)
}

// ListTenants retrieves tenants with pagination.
// Uses key-based filtering to only include actual tenant records, excluding
// sub-resource keys (settings, quotas, users, roles, etc.) that share
// the same key prefix.
func (s *BackendStorage) ListTenants(ctx context.Context, opts ListOptions) ([]*Tenant, error) {
	prefix := KeyPrefixTenant

	// Scan with key filtering: only include keys that represent actual tenant
	// records. Tenant keys are "__iam:tenant:<tenantID>" with no additional
	// colon-separated segments. Sub-resource keys like settings, quotas, users
	// and roles all contain additional ":" separators after the tenant ID.
	var tenants []*Tenant
	err := s.kv.Scan(tenantCatalogContext(ctx), prefix, func(key string, value []byte) error {
		// Extract the portion after the prefix (the tenant ID portion)
		suffix := strings.TrimPrefix(key, prefix)

		// Skip sub-resource keys: settings, quotas, users, roles, etc.
		// These keys contain additional ":" after the tenant ID.
		// Valid tenant IDs contain only [a-z0-9-] and never ":" characters.
		if strings.Contains(suffix, ":") {
			return nil
		}

		// Skip empty suffix (should not happen but defensive)
		if suffix == "" {
			return nil
		}

		valueCopy := make([]byte, len(value))
		copy(valueCopy, value)

		var tenant Tenant
		if err := json.Unmarshal(valueCopy, &tenant); err != nil {
			return nil
		}
		if tenant.ID != "" {
			tenants = append(tenants, &tenant)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if tenants == nil {
		tenants = []*Tenant{}
	}

	// Apply pagination
	if opts.Offset > 0 && opts.Offset < len(tenants) {
		tenants = tenants[opts.Offset:]
	} else if opts.Offset >= len(tenants) {
		return []*Tenant{}, nil
	}

	if opts.Limit > 0 && opts.Limit < len(tenants) {
		tenants = tenants[:opts.Limit]
	}

	return tenants, nil
}

// CountTenants returns the total number of tenants.
func (s *BackendStorage) CountTenants(ctx context.Context, opts ListOptions) (int64, error) {
	tenants, err := s.ListTenants(ctx, ListOptions{})
	if err != nil {
		return 0, err
	}
	return int64(len(tenants)), nil
}

// TenantExists checks if a tenant exists.
func (s *BackendStorage) TenantExists(ctx context.Context, id string) (bool, error) {
	_, err := s.get(tenantCatalogContext(ctx), tenantKey(id))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// GetSettings retrieves tenant settings.
func (s *BackendStorage) GetSettings(ctx context.Context, tenantID string) (*TenantSettings, error) {
	data, err := s.get(ctx, tenantSettingsKey(tenantID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return &TenantSettings{}, nil // Return empty settings if not set
		}
		return nil, err
	}

	if len(data) == 0 {
		return &TenantSettings{}, nil // Return empty settings if data is empty
	}

	var settings TenantSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.settings.get", Err: err}
	}

	return &settings, nil
}

// UpdateSettings updates tenant settings.
func (s *BackendStorage) UpdateSettings(ctx context.Context, tenantID string, settings *TenantSettings) error {
	// Verify tenant exists
	exists, err := s.TenantExists(ctx, tenantID)
	if err != nil {
		return err
	}
	if !exists {
		return &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.tenant.settings.update"}
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.settings.update", Err: err}
	}

	return s.put(ctx, tenantSettingsKey(tenantID), data)
}

// GetQuota retrieves tenant quota.
func (s *BackendStorage) GetQuota(ctx context.Context, tenantID string) (*TenantQuota, error) {
	data, err := s.get(ctx, tenantQuotaKey(tenantID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return &TenantQuota{}, nil // Return empty quota if not set
		}
		return nil, err
	}

	if len(data) == 0 {
		return &TenantQuota{}, nil // Return empty quota if data is empty
	}

	var quota TenantQuota
	if err := json.Unmarshal(data, &quota); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.quota.get", Err: err}
	}

	return &quota, nil
}

// UpdateQuota updates tenant quota.
func (s *BackendStorage) UpdateQuota(ctx context.Context, tenantID string, quota *TenantQuota) error {
	data, err := json.Marshal(quota)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.tenant.quota.update", Err: err}
	}

	return s.put(ctx, tenantQuotaKey(tenantID), data)
}

// IncrementQuotaUsage atomically increments a quota counter.
func (s *BackendStorage) IncrementQuotaUsage(ctx context.Context, tenantID, resource string, delta int64) error {
	quota, err := s.GetQuota(ctx, tenantID)
	if err != nil {
		return err
	}

	// Apply increment based on resource type. Users and roles are tracked by
	// qrdb's TenantServicer (engine-level) and are not tracked here.
	switch resource {
	case QuotaResourcePolicies:
		quota.CurrentPolicies += delta
	case QuotaResourceApps:
		quota.CurrentApps += delta
	}

	return s.UpdateQuota(ctx, tenantID, quota)
}

// DecrementQuotaUsage atomically decrements a quota counter.
func (s *BackendStorage) DecrementQuotaUsage(ctx context.Context, tenantID, resource string, delta int64) error {
	return s.IncrementQuotaUsage(ctx, tenantID, resource, -delta)
}

// -----------------------------------------------------------------------------
// User persistence is owned by qrdb (qrdbadapter.QRDBUserStorage), not by
// BackendStorage. The user-CRUD methods that once lived here (CreateUser,
// GetUser, GetUserByUsername, GetUserByEmail, GetUserByPIVThumbprint,
// UpdateUser, DeleteUser, ListUsers) plus their lookup-index helpers were
// removed in the user-model unification (phase C1-F): every production
// transport routes user storage to the embedded qrdb node, which is the single
// source of truth for the user record. Tenant teardown deprovisions users
// through the routed UserStorage (DefaultTenantManager.DeleteTenant).
// -----------------------------------------------------------------------------

// -----------------------------------------------------------------------------
// RoleStorage implementation
// -----------------------------------------------------------------------------

// CreateRole stores a new role and its tenant-scoped name index entry.
//
// A role whose NAME is already taken in the tenant is refused with
// ErrAlreadyExists, not just one whose ID is. That matches the canonical qrdb
// role store (name-unique per tenant, RoleNameExistsError) and the in-memory
// double, and it is what makes the name index answerable: an index maps one
// name to one role, so a second role wearing the name would either overwrite
// the entry or be invisible to GetRoleByName. Uniqueness is the invariant the
// index encodes, so the store has to hold it.
func (s *BackendStorage) CreateRole(ctx context.Context, role *Role) error {
	key := roleKey(role.TenantID, role.ID)

	_, err := s.get(ctx, key)
	if err == nil {
		return ErrAlreadyExists
	}

	if err := s.roleNameAvailable(ctx, role.TenantID, role.Name, role.ID); err != nil {
		return err
	}

	data, err := json.Marshal(role)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.role.create", Err: err}
	}

	if err := s.put(ctx, key, data); err != nil {
		return err
	}
	return s.putRoleNameIndex(ctx, role.TenantID, role.Name, role.ID)
}

// GetRole retrieves a role by ID.
func (s *BackendStorage) GetRole(ctx context.Context, tenantID, roleID string) (*Role, error) {
	data, err := s.get(ctx, roleKey(tenantID, roleID))
	if err != nil {
		return nil, err
	}

	var role Role
	if err := json.Unmarshal(data, &role); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.role.get", Err: err}
	}

	return &role, nil
}

// GetRoleByName retrieves a role by its tenant-scoped name through the name
// index — one index read plus one record read, independent of how many roles
// the tenant holds.
//
// An index entry that names a missing record surfaces the record read's error
// rather than being reported as "no such role". A dangling pointer is a store
// inconsistency, and answering it as an ordinary absence would let a caller
// that keys idempotency off not-found take the create path against a store
// that still holds the name. This is the same choice GetTokenByValue makes for
// its own value index.
func (s *BackendStorage) GetRoleByName(ctx context.Context, tenantID, name string) (*Role, error) {
	if name == "" {
		return nil, ErrRoleNotFound
	}

	roleID, err := s.get(ctx, roleNameIndexKey(tenantID, name))
	if err != nil {
		if dberrors.IsNotFound(err) {
			// The SENTINEL, matching GetRole on the in-memory store:
			// IsRoleNotFound — and qrdb's role.NameResolver contract, which
			// distinguishes "no such role" from "could not ask" — read the
			// typed inner error, which a bare not-found code does not carry.
			return nil, ErrRoleNotFound
		}
		// A store failure is NOT an absent role. Reporting it as one would let
		// first-boot bind a grant to a derived identifier while the tenant
		// holds the role under another, so it fails closed instead.
		return nil, err
	}
	return s.GetRole(ctx, tenantID, string(roleID))
}

// UpdateRole updates an existing role, moving the name index entry when the
// update RENAMES the role: the old name stops resolving and the new one starts,
// in that order, so no two names ever point at this role at once.
//
// A rename onto a name another role already holds is refused, for the reason
// CreateRole states — the index cannot represent two roles of one name, and
// silently overwriting the entry would make the displaced role unresolvable by
// its own name.
func (s *BackendStorage) UpdateRole(ctx context.Context, role *Role) error {
	key := roleKey(role.TenantID, role.ID)

	existing, err := s.GetRole(ctx, role.TenantID, role.ID)
	if err != nil {
		return err
	}

	renamed := existing.Name != role.Name
	if renamed {
		if err := s.roleNameAvailable(ctx, role.TenantID, role.Name, role.ID); err != nil {
			return err
		}
	}

	data, err := json.Marshal(role)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.role.update", Err: err}
	}

	if err := s.put(ctx, key, data); err != nil {
		return err
	}
	// Written unconditionally: on a rename it establishes the new name, and on
	// an ordinary update it RE-ASSERTS the entry, so a record left unindexed by
	// an earlier partial write is repaired by the next update.
	if err := s.putRoleNameIndex(ctx, role.TenantID, role.Name, role.ID); err != nil {
		return err
	}
	if !renamed {
		return nil
	}
	return s.deleteRoleNameIndex(ctx, role.TenantID, existing.Name)
}

// DeleteRole removes a role and its name index entry, so the name is free for
// a later create and cannot resolve to a record that is gone.
func (s *BackendStorage) DeleteRole(ctx context.Context, tenantID, roleID string) error {
	role, err := s.GetRole(ctx, tenantID, roleID)
	if err != nil {
		return err
	}
	if err := s.delete(ctx, roleKey(tenantID, roleID)); err != nil {
		return err
	}
	return s.deleteRoleNameIndex(ctx, tenantID, role.Name)
}

// roleNameAvailable reports ErrAlreadyExists when a role OTHER than selfID
// already holds name in the tenant. An empty name indexes nothing, so it
// cannot collide.
func (s *BackendStorage) roleNameAvailable(ctx context.Context, tenantID, name, selfID string) error {
	if name == "" {
		return nil
	}
	holder, err := s.get(ctx, roleNameIndexKey(tenantID, name))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return nil
		}
		// A store failure must not be read as "the name is free": that would
		// admit the duplicate the index cannot represent.
		return err
	}
	if string(holder) == selfID {
		return nil
	}
	return ErrAlreadyExists
}

// putRoleNameIndex writes the name -> role ID entry. An empty name is not
// addressable and gets no entry.
func (s *BackendStorage) putRoleNameIndex(ctx context.Context, tenantID, name, roleID string) error {
	if name == "" {
		return nil
	}
	return s.put(ctx, roleNameIndexKey(tenantID, name), []byte(roleID))
}

// deleteRoleNameIndex removes the entry for name. A name that was never
// indexed has nothing to remove.
func (s *BackendStorage) deleteRoleNameIndex(ctx context.Context, tenantID, name string) error {
	if name == "" {
		return nil
	}
	return s.delete(ctx, roleNameIndexKey(tenantID, name))
}

// ListRoles retrieves roles for a tenant.
func (s *BackendStorage) ListRoles(ctx context.Context, tenantID string, opts ListOptions) ([]*Role, error) {
	prefix := KeyPrefixTenant + tenantID + KeyPrefixRole
	values, err := s.list(ctx, prefix)
	if err != nil {
		return nil, err
	}

	roles := make([]*Role, 0, len(values))
	for _, data := range values {
		var role Role
		if err := json.Unmarshal(data, &role); err != nil {
			continue
		}
		roles = append(roles, &role)
	}

	// Apply pagination
	if opts.Offset > 0 && opts.Offset < len(roles) {
		roles = roles[opts.Offset:]
	} else if opts.Offset >= len(roles) {
		return []*Role{}, nil
	}

	if opts.Limit > 0 && opts.Limit < len(roles) {
		roles = roles[:opts.Limit]
	}

	return roles, nil
}

// -----------------------------------------------------------------------------
// AppStorage implementation
// -----------------------------------------------------------------------------

// appRollbackTimeout bounds taking back the record of a create that failed, and
// the end of a delete whose caller may have left.
const appRollbackTimeout = 5 * time.Second

// CreateApp stores a new OAuth2 application: the tenant's record, decided by
// the store's guarded create, then the index entry, then the owner entry under
// the legacy key. Only the record holds the secret. A create takes the place of
// the marker an unfinished delete of its tenant left. When a step after the
// first fails, the record is taken back and the error is returned, so the
// create can be repeated. While another tenant's delete of the client ID is not
// finished, the create is a conflict.
func (s *BackendStorage) CreateApp(ctx context.Context, app *Application) error {
	const op = "iam.app.create"
	if err := s.requireGuardedWrites(op); err != nil {
		return err
	}
	// The tenant on the record is authoritative for BOTH the key and the store
	// the key is written to (appTenantContext, go-quicbaas#644). The clientID
	// encodes the same tenant when it was minted by generateClientID, which is
	// how the read path resolves it when no tenant is on the context.
	ctx = appTenantContext(ctx, app.TenantID)
	data, err := json.Marshal(app)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	// A legacy key that cannot be read stops the create before its first write,
	// and so does an index entry that cannot be read beside a full copy: once
	// this create has written the entry, nothing tells a stale copy any more.
	legacy, err := s.readLegacyApp(ctx, op, app.ClientID)
	if err != nil {
		return err
	}
	staleCopy := false
	if legacy.state == legacyAppFullCopy && legacy.of(app.TenantID, app.ClientID) {
		vouched, err := s.fullCopyVouched(ctx, legacy)
		if err != nil {
			return err
		}
		staleCopy = !vouched
	}

	marker, err := s.storeNewApp(ctx, op, app, data)
	if err != nil {
		return err
	}
	if marker == nil && legacy.state == legacyAppDeleted && legacy.of(app.TenantID, app.ClientID) {
		// The delete this create overtook had its marker under the legacy key
		// only.
		marker = legacy.raw
	}
	if err := s.completeAppCreate(ctx, op, app); err != nil {
		return errors.Join(err, s.takeAppBack(ctx, op, app, data, marker, staleCopy))
	}
	return nil
}

// storeNewApp stores data as the record of app when there is none, or over a
// deletion marker, which it returns. ctx is already scoped to the tenant of
// app.
func (s *BackendStorage) storeNewApp(ctx context.Context, op string, app *Application, data []byte) ([]byte, error) {
	key := appKey(app.TenantID, app.ClientID)
	for range guardedAppRounds {
		stored, err := s.creator.PutIfAbsent(ctx, key, data)
		if err != nil || stored {
			return nil, err
		}
		record, err := s.readAppRecord(ctx, app.TenantID, app.ClientID)
		if err != nil {
			return nil, err
		}
		switch record.state {
		case appRecordLive:
			return nil, ErrAlreadyExists
		case appRecordDeleted:
			won, err := s.swapper.CompareAndSwap(ctx, key, record.raw, data)
			if err != nil {
				return nil, err
			}
			if won {
				return record.raw, nil
			}
		}
	}
	return nil, appChangedError(op)
}

// completeAppCreate writes the index entry and the owner entry of a new
// record. A delete that overtook the create did not see the index entry, so the
// entry goes again when the record is gone. ctx is already scoped to the tenant
// of app.
func (s *BackendStorage) completeAppCreate(ctx context.Context, op string, app *Application) error {
	if app.TenantID != "" {
		if err := s.put(ctx, appTenantKey(app.TenantID, app.ClientID), []byte(app.ClientID)); err != nil {
			return err
		}
	}
	record, err := s.readAppRecord(ctx, app.TenantID, app.ClientID)
	if err != nil {
		return err
	}
	if record.state != appRecordLive {
		return s.dropAppTenantIndex(ctx, op, app.TenantID, app.ClientID)
	}
	return s.writeOwnerEntry(ctx, op, app.TenantID, app.ClientID)
}

// takeAppBack removes the record of a create that failed, while it holds the
// bytes the create stored, and then its owner entry and its index entry. A
// deletion marker the create replaced is put back with its index entry, and a
// full copy of an older build stays with its own. staleCopy says that the full
// copy had no index entry before the create wrote one. Such a copy must not
// answer again, so a deletion marker takes the place of the record and the copy
// goes with it: a fault in the middle leaves an unfinished delete. It runs also
// when the caller has left. ctx is already scoped to the tenant of app.
func (s *BackendStorage) takeAppBack(ctx context.Context, op string, app *Application, data, marker []byte, staleCopy bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appRollbackTimeout)
	defer cancel()
	key := appKey(app.TenantID, app.ClientID)
	if marker != nil {
		_, err := s.swapper.CompareAndSwap(ctx, key, data, marker)
		return err
	}
	if staleCopy {
		tombstone, err := appStub{TenantID: app.TenantID, ClientID: app.ClientID, Deleted: true}.encode(op)
		if err != nil {
			return err
		}
		won, err := s.swapper.CompareAndSwap(ctx, key, data, tombstone)
		if err != nil || !won {
			return err
		}
		return s.finishAppDelete(ctx, op, app.TenantID, app.ClientID, tombstone)
	}
	won, err := s.deleter.CompareAndDelete(ctx, key, data)
	if err != nil || !won {
		return err
	}
	legacy, err := s.readLegacyApp(ctx, op, app.ClientID)
	if err != nil {
		return err
	}
	if legacy.state == legacyAppFullCopy && legacy.of(app.TenantID, app.ClientID) {
		return nil
	}
	return s.finishAppDelete(ctx, op, app.TenantID, app.ClientID, nil)
}

// appStub is what is stored for an application beside its record: the owner
// entry under the legacy key, and the marker that stands in for the record and
// for the legacy value while a delete is not finished. It never holds a secret.
type appStub struct {
	TenantID   string `json:"tenant_id"`
	ClientID   string `json:"client_id"`
	OwnerEntry bool   `json:"owner_entry,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
}

// encode returns the stored form of the stub.
func (e appStub) encode(op string) ([]byte, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	return data, nil
}

// writeOwnerEntry makes the legacy key of clientID name tenantID, so a read by
// the client ID alone finds the tenant's record. It writes when the key is
// empty or ownerEntryReplaces allows it, and leaves any other value. ctx is
// already scoped to tenantID.
func (s *BackendStorage) writeOwnerEntry(ctx context.Context, op, tenantID, clientID string) error {
	entry, err := appStub{TenantID: tenantID, ClientID: clientID, OwnerEntry: true}.encode(op)
	if err != nil {
		return err
	}
	key := legacyAppKey(clientID)
	for range guardedAppRounds {
		legacy, err := s.readLegacyApp(ctx, op, clientID)
		if err != nil {
			return err
		}
		var won bool
		if legacy.state == legacyAppAbsent {
			won, err = s.creator.PutIfAbsent(ctx, key, entry)
		} else {
			replaces, readErr := s.ownerEntryReplaces(ctx, op, legacy, tenantID, clientID)
			if readErr != nil || !replaces {
				return readErr
			}
			won, err = s.swapper.CompareAndSwap(ctx, key, legacy.raw, entry)
		}
		if err != nil || won {
			return err
		}
	}
	return appChangedError(op)
}

// ownerEntryReplaces reports whether the owner entry of tenantID takes the
// place of legacy. This tenant's own full copy or deletion marker goes. Another
// tenant's value stays while that tenant has the application, and goes when it
// certainly has not. While that tenant's delete is not finished, the client ID
// alone must lead a repeat of the delete to that tenant, so the answer is a
// conflict. A failed read is an error: the caller cannot tell.
func (s *BackendStorage) ownerEntryReplaces(ctx context.Context, op string, legacy legacyApp, tenantID, clientID string) (bool, error) {
	if legacy.of(tenantID, clientID) {
		return legacy.state != legacyAppOwnerEntry, nil
	}
	if legacy.state == legacyAppCorrupt || legacy.clientID != clientID {
		return false, nil
	}
	record, err := s.readAppRecord(appTenantContext(ctx, legacy.tenantID), legacy.tenantID, clientID)
	switch {
	case err != nil:
		return false, err
	case record.state == appRecordLive:
		return false, nil
	case record.state == appRecordDeleted || legacy.state == legacyAppDeleted:
		return false, appDeleteUnfinishedError(op)
	case legacy.state == legacyAppFullCopy:
		vouched, err := s.fullCopyVouched(ctx, legacy)
		return err == nil && !vouched, err
	}
	return true, nil
}

// GetApp retrieves an application by client ID.
func (s *BackendStorage) GetApp(ctx context.Context, clientID string) (*Application, error) {
	const op = "iam.app.get"
	found, err := s.locateApp(ctx, op, clientID)
	if err != nil {
		return nil, err
	}
	if found.app == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
	}
	return found.app, nil
}

// locatedApp is where a client ID alone leads: to an application, or to what is
// left of one, which has no app but still names its tenant.
type locatedApp struct {
	tenantID string
	app      *Application
}

// locateApp finds the tenant that holds clientID, and its application.
//
// It resolves the owning tenant, then reads from THAT tenant's store — the key
// segment alone is not enough, because the KVStore routes by the context
// (appTenantContext, go-quicbaas#644). The tenant is parsed from the clientID
// (format app_<tenant>_<suffix>) first; when the clientID encodes no tenant,
// the context tenant is used. Both fall back to the legacy global key. A
// fallback is taken on not-found only: a store fault or a sealed tenant fails
// closed, and a deletion marker is final, so the client ID of a deleted
// application never resolves to another tenant's.
//
// This seam is deliberately NOT an authorization boundary: it answers "who
// owns this client id", and callers holding a tenant must go through
// GetAppByTenant (AppManager.GetAppInTenant) so a client id from one tenant
// cannot address a client in another.
func (s *BackendStorage) locateApp(ctx context.Context, op, clientID string) (locatedApp, error) {
	for _, tenantID := range []string{TenantFromClientID(clientID), contextTenant(ctx)} {
		if tenantID == "" {
			continue
		}
		found, ok, err := s.locateAppIn(ctx, op, tenantID, clientID)
		if err != nil || ok {
			return found, err
		}
	}
	return s.locateLegacyApp(ctx, op, clientID)
}

// locateAppIn reads the record of clientID in tenantID, and reports whether a
// record or a deletion marker is there.
func (s *BackendStorage) locateAppIn(ctx context.Context, op, tenantID, clientID string) (locatedApp, bool, error) {
	record, err := s.readAppRecord(appTenantContext(ctx, tenantID), tenantID, clientID)
	if err != nil {
		return locatedApp{}, false, err
	}
	switch record.state {
	case appRecordDeleted:
		return locatedApp{tenantID: tenantID}, true, nil
	case appRecordLive:
		app, err := decodeApp(op, clientID, record.raw)
		if err != nil {
			return locatedApp{}, false, err
		}
		return locatedApp{tenantID: app.TenantID, app: app}, true, nil
	}
	return locatedApp{}, false, nil
}

// locateLegacyApp follows the legacy key of clientID to its owner. The owner's
// record is the answer when there is one, whatever a full copy says; a full
// copy of an older build is the answer only without one, and while the index of
// its tenant vouches for it. A deletion marker, or a copy nothing vouches for,
// still names the tenant, so that a delete can finish there.
func (s *BackendStorage) locateLegacyApp(ctx context.Context, op, clientID string) (locatedApp, error) {
	missing := &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
	legacy, err := s.readLegacyApp(ctx, op, clientID)
	if err != nil {
		return locatedApp{}, err
	}
	for range guardedAppRounds {
		switch {
		case legacy.corrupt != nil:
			return locatedApp{}, legacy.corrupt
		case legacy.state == legacyAppAbsent || legacy.clientID != clientID:
			return locatedApp{}, missing
		}
		found, ok, err := s.locateAppIn(ctx, op, legacy.tenantID, clientID)
		switch {
		case err != nil:
			return locatedApp{}, err
		case ok && found.tenantID != legacy.tenantID:
			return locatedApp{}, missing
		case ok:
			return found, nil
		}
		vouched := false
		if legacy.state == legacyAppFullCopy {
			if vouched, err = s.fullCopyVouched(ctx, legacy); err != nil {
				return locatedApp{}, err
			}
		}
		// A delete may have finished since the first read: the value counts only
		// when it is still there after the record was not.
		again, err := s.readLegacyApp(ctx, op, clientID)
		switch {
		case err != nil:
			return locatedApp{}, err
		case !bytes.Equal(again.raw, legacy.raw):
			legacy = again
			continue
		case vouched:
			return locatedApp{tenantID: legacy.tenantID, app: legacy.app}, nil
		case legacy.state == legacyAppOwnerEntry:
			return locatedApp{}, missing
		}
		return locatedApp{tenantID: legacy.tenantID}, nil
	}
	return locatedApp{}, appChangedError(op)
}

// GetAppByTenant retrieves an application by tenant and client ID. The named
// tenant is authoritative: only that tenant's store is read, under the
// tenant's own key and, when that key does not exist, a full copy of an older
// build under the legacy global key, while the tenant's index vouches for it. A tenant encoded in the client ID is
// ignored, so it cannot hide the record the named tenant holds. A record whose
// own TenantID or ClientID disagrees with the request is reported as not found,
// and so is a deletion marker. This is the seam every management surface uses,
// so a client id minted for one tenant can never address a client in another.
func (s *BackendStorage) GetAppByTenant(ctx context.Context, tenantID, clientID string) (*Application, error) {
	const op = "iam.app.getbytenant"
	ctx = appTenantContext(ctx, tenantID)
	missing := &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
	record, err := s.readAppRecord(ctx, tenantID, clientID)
	if err != nil {
		return nil, err
	}
	switch record.state {
	case appRecordDeleted:
		return nil, missing
	case appRecordLive:
		app, err := decodeApp(op, clientID, record.raw)
		if err != nil {
			return nil, err
		}
		if app.TenantID != tenantID || app.ClientID != clientID {
			return nil, missing
		}
		return app, nil
	}
	legacy, err := s.readLegacyApp(ctx, op, clientID)
	if err != nil {
		return nil, err
	}
	if legacy.corrupt != nil {
		return nil, legacy.corrupt
	}
	if legacy.state != legacyAppFullCopy || !legacy.of(tenantID, clientID) {
		return nil, missing
	}
	vouched, err := s.fullCopyVouched(ctx, legacy)
	if err != nil {
		return nil, err
	}
	if !vouched {
		return nil, missing
	}
	return legacy.app, nil
}

// decodeApp decodes the stored record of clientID.
func decodeApp(op, clientID string, data []byte) (*Application, error) {
	var app Application
	if err := json.Unmarshal(data, &app); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &appRecordCorruptError{ClientID: clientID, Cause: err}}
	}
	return &app, nil
}

// UpdateApp updates an existing application with one compare-and-swap of the
// tenant's record, the only place its content is stored. An update that loses
// every round to another writer is a conflict.
func (s *BackendStorage) UpdateApp(ctx context.Context, app *Application) error {
	const op = "iam.app.update"
	if err := s.requireGuardedWrites(op); err != nil {
		return err
	}
	ctx = appTenantContext(ctx, app.TenantID)
	data, err := json.Marshal(app)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	for range guardedAppRounds {
		record, err := s.readAppRecord(ctx, app.TenantID, app.ClientID)
		if err != nil {
			return err
		}
		if record.state != appRecordLive {
			return &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
		}
		won, err := s.swapper.CompareAndSwap(ctx, appKey(app.TenantID, app.ClientID), record.raw, data)
		if err != nil || won {
			return err
		}
	}
	return appChangedError(op)
}

// appRecordState says what stands under a tenant's key of a client ID.
type appRecordState int

const (
	// appRecordAbsent: the key does not exist.
	appRecordAbsent appRecordState = iota
	// appRecordLive: the key holds a record, which may not decode.
	appRecordLive
	// appRecordDeleted: the key holds the marker of an unfinished delete.
	appRecordDeleted
)

// appRecord is the value under a tenant's key of a client ID.
type appRecord struct {
	state appRecordState
	// raw is the stored value, which a guarded write expects.
	raw []byte
}

// readAppRecord reads the record of clientID in tenantID. Every reader of the
// key goes through it, so none takes a deletion marker for an application. ctx
// is already scoped to tenantID.
func (s *BackendStorage) readAppRecord(ctx context.Context, tenantID, clientID string) (appRecord, error) {
	raw, err := s.get(ctx, appKey(tenantID, clientID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return appRecord{state: appRecordAbsent}, nil
		}
		return appRecord{}, err
	}
	var stub appStub
	if json.Unmarshal(raw, &stub) == nil && stub.Deleted {
		return appRecord{state: appRecordDeleted, raw: raw}, nil
	}
	return appRecord{state: appRecordLive, raw: raw}, nil
}

// legacyAppState says what the legacy key of a client ID holds.
type legacyAppState int

const (
	// legacyAppAbsent: the key does not exist.
	legacyAppAbsent legacyAppState = iota
	// legacyAppOwnerEntry: the value names the owner and nothing else.
	legacyAppOwnerEntry
	// legacyAppFullCopy: an older build stored the application here.
	legacyAppFullCopy
	// legacyAppDeleted: the value is the marker of an unfinished delete.
	legacyAppDeleted
	// legacyAppCorrupt: the value does not decode, so nothing says whose it is.
	legacyAppCorrupt
)

// legacyApp is the value under the legacy key of a client ID.
type legacyApp struct {
	state legacyAppState
	// raw is the stored value, which a guarded write expects.
	raw []byte
	// tenantID and clientID are the owner the value names.
	tenantID, clientID string
	// app is the application of a full copy.
	app *Application
	// corrupt is why the value does not decode.
	corrupt error
}

// of reports whether the value is the one of clientID in tenantID.
func (l legacyApp) of(tenantID, clientID string) bool {
	return l.state != legacyAppAbsent && l.state != legacyAppCorrupt &&
		l.tenantID == tenantID && l.clientID == clientID
}

// readLegacyApp reads the legacy key of clientID. The key names no tenant, so
// two tenants that hold one client ID share it and only the value tells whose
// it is. Only a store fault is an error. ctx is already scoped to the tenant
// that asks.
func (s *BackendStorage) readLegacyApp(ctx context.Context, op, clientID string) (legacyApp, error) {
	raw, err := s.get(ctx, legacyAppKey(clientID))
	if err != nil {
		if dberrors.IsNotFound(err) {
			return legacyApp{state: legacyAppAbsent}, nil
		}
		return legacyApp{}, err
	}
	app, err := decodeApp(op, clientID, raw)
	if err != nil {
		return legacyApp{state: legacyAppCorrupt, raw: raw, corrupt: err}, nil
	}
	legacy := legacyApp{state: legacyAppFullCopy, raw: raw, tenantID: app.TenantID, clientID: app.ClientID, app: app}
	var stub appStub
	if json.Unmarshal(raw, &stub) == nil {
		switch {
		case stub.Deleted:
			legacy.state, legacy.app = legacyAppDeleted, nil
		case stub.OwnerEntry:
			legacy.state, legacy.app = legacyAppOwnerEntry, nil
		}
	}
	return legacy, nil
}

// fullCopyVouched reports whether the index of the tenant a full copy names
// still has its application. Every build that wrote a full copy wrote the index
// entry with it, and the deletion of a tenant removes the entry last, so a copy
// without one was written back by a node of an older build and never answers. A
// copy that names no tenant has no index. ctx is the one the copy was read
// with.
func (s *BackendStorage) fullCopyVouched(ctx context.Context, legacy legacyApp) (bool, error) {
	if legacy.tenantID == "" {
		return true, nil
	}
	if _, err := s.get(ctx, appTenantKey(legacy.tenantID, legacy.clientID)); err != nil {
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// appDeleteUnfinishedError is the answer of a create whose client ID another
// tenant's unfinished delete still holds.
func appDeleteUnfinishedError(op string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrConflict,
		Op:   op,
		Err:  &IAMMessageError{Message: "a delete of an application with this client ID is not finished"},
	}
}

// appChangedError is the answer of a guarded application change that lost
// every round to another writer.
func appChangedError(op string) error {
	return &dberrors.QBError{
		Code: dberrors.ErrConflict,
		Op:   op,
		Err:  &IAMMessageError{Message: "the application kept changing under a conditional write"},
	}
}

// DeleteApp removes an application, whichever tenant GetApp finds it in. An
// error is returned only while the deletion marker of the record surely leads a
// repeat to the same tenant. Once that marker may be gone, a repeat could find
// the application of another tenant, so an error of a later step is logged and
// the delete succeeds: the application is deleted, and an entry of it may be
// left. A caller that holds a tenant uses DeleteAppByTenant, which returns that
// error and can be repeated.
func (s *BackendStorage) DeleteApp(ctx context.Context, clientID string) error {
	const op = "iam.app.delete"
	found, err := s.locateApp(ctx, op, clientID)
	if err != nil {
		return err
	}
	err = s.deleteAppRecord(ctx, op, found.tenantID, clientID)
	var left *appDeleteLeftError
	if errors.As(err, &left) {
		if s.logger != nil {
			s.logger.Warnf("iam: application deleted, an entry of it is left: client_id=%q tenant=%q: %v", clientID, found.tenantID, left.cause)
		}
		return nil
	}
	return err
}

// appDeleteLeftError reports a delete that failed at or after the removal of the
// record's deletion marker. The application is deleted and an entry of it may be
// left. The client ID alone may no longer lead to its tenant, so only a caller
// that holds the tenant may repeat the delete.
type appDeleteLeftError struct{ cause error }

func (e *appDeleteLeftError) Error() string {
	return "the application is deleted, but an entry of it is left: " + e.cause.Error()
}

func (e *appDeleteLeftError) Unwrap() error { return e.cause }

// DeleteAppByTenant removes the application clientID of tenantID. The named
// tenant is authoritative, as in GetAppByTenant: a tenant encoded in the
// client ID is ignored, a record that names another tenant or client is not
// found, and nothing of another tenant that holds the same client ID is
// touched.
func (s *BackendStorage) DeleteAppByTenant(ctx context.Context, tenantID, clientID string) error {
	return s.deleteAppRecord(ctx, "iam.app.deletebytenant", tenantID, clientID)
}

// deleteAppRecord swaps the tenant's record, over the bytes read, for a marker
// that only names the owner, and then finishes the delete. An application that
// exists only as a full copy of an older build gets the marker with the guarded
// create. Both keys are read before the first write, so a failed read changes
// nothing. Every error is returned, and the delete can be repeated in the same
// tenant: a marker under either key, or the index entry alone, is an unfinished
// delete. After an *appDeleteLeftError it must not be repeated by the client ID
// alone.
func (s *BackendStorage) deleteAppRecord(ctx context.Context, op, tenantID, clientID string) error {
	if err := s.requireGuardedWrites(op); err != nil {
		return err
	}
	marker, err := appStub{TenantID: tenantID, ClientID: clientID, Deleted: true}.encode(op)
	if err != nil {
		return err
	}
	ctx = appTenantContext(ctx, tenantID)
	key := appKey(tenantID, clientID)
	seen := false
	for range guardedAppRounds {
		record, err := s.readOwnApp(ctx, op, tenantID, clientID)
		if err != nil {
			return err
		}
		legacy, err := s.readLegacyApp(ctx, op, clientID)
		if err != nil {
			return err
		}
		if legacy.corrupt != nil {
			return legacy.corrupt
		}
		var won bool
		switch {
		case record.state == appRecordDeleted:
			return s.finishAppDelete(ctx, op, tenantID, clientID, record.raw)
		case record.state == appRecordLive:
			won, err = s.swapper.CompareAndSwap(ctx, key, record.raw, marker)
		case legacy.state == legacyAppFullCopy && legacy.of(tenantID, clientID):
			won, err = s.creator.PutIfAbsent(ctx, key, marker)
		case seen || (legacy.state == legacyAppDeleted && legacy.of(tenantID, clientID)):
			// Another delete removed the record.
			return s.finishAppDelete(ctx, op, tenantID, clientID, nil)
		default:
			return s.dropLeftAppIndex(ctx, op, tenantID, clientID)
		}
		if err != nil {
			return err
		}
		if won {
			return s.finishAppDelete(ctx, op, tenantID, clientID, marker)
		}
		seen = true
	}
	return appChangedError(op)
}

// finishAppDelete does what is left of a delete once marker stands in for the
// record, or, with a nil marker, once there is no record. A marker takes the
// place of the legacy value while that is this tenant's; then removeAppMarkers
// does the rest. Each step can be repeated. An error of the first step is
// returned as it is, because the marker of the record still stands then. Every
// later error is an *appDeleteLeftError: that marker may be gone, whatever the
// store answered, so only a caller that holds the tenant may repeat the delete.
// ctx is already scoped to tenantID.
func (s *BackendStorage) finishAppDelete(ctx context.Context, op, tenantID, clientID string, marker []byte) error {
	tombstone, err := s.markLegacyAppDeleted(ctx, op, tenantID, clientID)
	if err != nil {
		return err
	}
	if err := s.removeAppMarkers(ctx, op, tenantID, clientID, marker, tombstone); err != nil {
		return &appDeleteLeftError{cause: err}
	}
	return nil
}

// removeAppMarkers removes the record's marker, then tombstone under the legacy
// key, and the index entry last, so the deletion of the tenant finds whatever is
// left. A step that fails leaves the later entries in place. An equal
// application created meanwhile keeps its index entry and its owner entry. ctx
// is already scoped to tenantID.
func (s *BackendStorage) removeAppMarkers(ctx context.Context, op, tenantID, clientID string, marker, tombstone []byte) error {
	if marker != nil {
		if err := s.dropDeletionMark(ctx, appKey(tenantID, clientID), marker); err != nil {
			return err
		}
	}
	record, err := s.readAppRecord(ctx, tenantID, clientID)
	switch {
	case err != nil:
		return err
	case record.state == appRecordLive:
		return s.writeOwnerEntry(ctx, op, tenantID, clientID)
	case record.state == appRecordDeleted:
		// The application was created and deleted again meanwhile, and that
		// delete does the rest.
		return nil
	}
	if err := s.dropDeletionMark(ctx, legacyAppKey(clientID), tombstone); err != nil {
		return err
	}
	// The caller may have left while the marker went.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appRollbackTimeout)
	defer cancel()
	return s.dropAppTenantIndex(ctx, op, tenantID, clientID)
}

// markLegacyAppDeleted puts a deletion marker in the place of the legacy value
// while that is tenantID's, and returns the marker. The marker keeps the client
// ID bound to this tenant, so a repeat of the delete by client ID alone finds
// it and another tenant cannot take the ID meanwhile. ctx is already scoped to
// tenantID.
func (s *BackendStorage) markLegacyAppDeleted(ctx context.Context, op, tenantID, clientID string) ([]byte, error) {
	marker, err := appStub{TenantID: tenantID, ClientID: clientID, Deleted: true}.encode(op)
	if err != nil {
		return nil, err
	}
	for range guardedAppRounds {
		legacy, err := s.readLegacyApp(ctx, op, clientID)
		if err != nil {
			return nil, err
		}
		if !legacy.of(tenantID, clientID) {
			return marker, nil
		}
		if legacy.state == legacyAppDeleted {
			return legacy.raw, nil
		}
		won, err := s.swapper.CompareAndSwap(ctx, legacyAppKey(clientID), legacy.raw, marker)
		if err != nil {
			return nil, err
		}
		if won {
			return marker, nil
		}
	}
	return nil, appChangedError(op)
}

// dropDeletionMark removes a deletion marker while key holds it. A marker that
// is gone or changed is no error. A failed removal may have taken effect, so it
// is repeated, and then read, also when the caller has left; the first error is
// returned when neither shows that the marker is gone. ctx is already scoped to
// the tenant.
func (s *BackendStorage) dropDeletionMark(ctx context.Context, key string, marker []byte) error {
	_, err := s.deleter.CompareAndDelete(ctx, key, marker)
	if err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), appRollbackTimeout)
	defer cancel()
	if _, againErr := s.deleter.CompareAndDelete(ctx, key, marker); againErr == nil {
		return nil
	}
	raw, readErr := s.get(ctx, key)
	if dberrors.IsNotFound(readErr) || (readErr == nil && !bytes.Equal(raw, marker)) {
		return nil
	}
	return err
}

// readOwnApp reads the tenant's record. A record that names another tenant or
// client is not found, and one that does not decode is an error. ctx is already
// scoped to tenantID.
func (s *BackendStorage) readOwnApp(ctx context.Context, op, tenantID, clientID string) (appRecord, error) {
	record, err := s.readAppRecord(ctx, tenantID, clientID)
	if err != nil || record.state != appRecordLive {
		return record, err
	}
	app, err := decodeApp(op, clientID, record.raw)
	if err != nil {
		return appRecord{}, err
	}
	if app.TenantID != tenantID || app.ClientID != clientID {
		return appRecord{}, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
	}
	return record, nil
}

// dropLeftAppIndex removes the index entry an earlier delete left behind, with
// an owner entry that leads nowhere, and is not found when there is none. ctx is already scoped to tenantID.
func (s *BackendStorage) dropLeftAppIndex(ctx context.Context, op, tenantID, clientID string) error {
	if _, err := s.get(ctx, appTenantKey(tenantID, clientID)); err != nil {
		if dberrors.IsNotFound(err) {
			return &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
		}
		return err
	}
	return s.finishAppDelete(ctx, op, tenantID, clientID, nil)
}

// guardedAppRounds bounds the rounds of a conditional application change
// that lose their compare-and-swap to another writer.
const guardedAppRounds = 4

// conflictOr returns the code an error that wraps err answers with: a lost
// conditional write stays a conflict, which the caller may repeat, and every
// other failure has the given code.
func conflictOr(err error, code dberrors.ErrorCode) dberrors.ErrorCode {
	var coded *dberrors.QBError
	if errors.As(err, &coded) && coded.Code == dberrors.ErrConflict {
		return dberrors.ErrConflict
	}
	return code
}

// requireGuardedWrites refuses, before anything is written, a change that
// needs the store's guarded create, replace and delete when one is missing.
func (s *BackendStorage) requireGuardedWrites(op string) error {
	if s.creator == nil || s.swapper == nil || s.deleter == nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &guardedDeleteUnsupportedError{op: op}}
	}
	return nil
}

// guardedWriteChecker is a store that routes each call to the store of the
// context's tenant. It has the guarded methods whatever that store can do, so
// it says itself whether the tenant's store decides a guarded write.
type guardedWriteChecker interface {
	RequireGuardedWrites(ctx context.Context) error
}

// requireDeletableTenant refuses, before anything is removed, the deletion of a
// tenant whose own store has no guarded writes or cannot be reached.
func (s *BackendStorage) requireDeletableTenant(ctx context.Context, op, tenantID string) error {
	if err := s.requireGuardedWrites(op); err != nil {
		return err
	}
	router, ok := s.kv.(guardedWriteChecker)
	if !ok {
		return nil
	}
	if err := router.RequireGuardedWrites(appTenantContext(ctx, tenantID)); err != nil {
		return dberrors.Wrapf(err, dberrors.ErrStorage, op, "the store of the tenant cannot delete its applications with guarded writes")
	}
	return nil
}

// ReplaceAppIf stores next over (tenantID, clientID) while owned accepts the
// stored record. The store decides through compare-and-swap of the exact
// bytes owned was shown, so a writer that changed the record meanwhile, on
// any replica, is never overwritten. Only the record is written.
func (s *BackendStorage) ReplaceAppIf(ctx context.Context, tenantID, clientID string, owned func(*Application) bool, next *Application) (bool, error) {
	const op = "iam.app.replace_if"
	if err := s.requireGuardedWrites(op); err != nil {
		return false, err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	ctx = appTenantContext(ctx, tenantID)
	for range guardedAppRounds {
		record, err := s.readAppRecord(ctx, tenantID, clientID)
		if err != nil || record.state != appRecordLive {
			return false, err
		}
		won, settled, err := s.swapOwnedApp(ctx, op, tenantID, clientID, record.raw, owned, data)
		if err != nil || settled {
			return won, err
		}
	}
	return false, appChangedError(op)
}

// DeleteAppIf removes (tenantID, clientID) while owned accepts the stored
// record, under the same guard as ReplaceAppIf. The record becomes a deletion
// marker first, as in deleteAppRecord; an error of a later step is returned,
// and a repeat that finds the marker finishes the delete.
func (s *BackendStorage) DeleteAppIf(ctx context.Context, tenantID, clientID string, owned func(*Application) bool) (bool, error) {
	const op = "iam.app.delete_if"
	if err := s.requireGuardedWrites(op); err != nil {
		return false, err
	}
	marker, err := appStub{TenantID: tenantID, ClientID: clientID, Deleted: true}.encode(op)
	if err != nil {
		return false, err
	}
	ctx = appTenantContext(ctx, tenantID)
	for range guardedAppRounds {
		record, err := s.readAppRecord(ctx, tenantID, clientID)
		if err != nil {
			return false, err
		}
		if record.state == appRecordAbsent {
			legacy, err := s.readLegacyApp(ctx, op, clientID)
			if err != nil || legacy.state != legacyAppDeleted || !legacy.of(tenantID, clientID) {
				return false, err
			}
			record.raw = nil
		}
		if record.state == appRecordLive {
			won, settled, err := s.swapOwnedApp(ctx, op, tenantID, clientID, record.raw, owned, marker)
			if err != nil || (settled && !won) {
				return false, err
			}
			if !won {
				continue
			}
			record.raw = marker
		}
		err = s.finishAppDelete(ctx, op, tenantID, clientID, record.raw)
		return err == nil, err
	}
	return false, appChangedError(op)
}

// swapOwnedApp stores next over raw, the record as it was read, when owned
// accepts it. It is not settled when another writer changed the record since
// the read. ctx is already scoped to tenantID.
func (s *BackendStorage) swapOwnedApp(ctx context.Context, op, tenantID, clientID string, raw []byte, owned func(*Application) bool, next []byte) (won, settled bool, err error) {
	current, err := decodeApp(op, clientID, raw)
	if err != nil {
		return false, false, err
	}
	if current.TenantID != tenantID || !owned(current) {
		return false, true, nil
	}
	won, err = s.swapper.CompareAndSwap(ctx, appKey(tenantID, clientID), raw, next)
	return won, won, err
}

// dropAppTenantIndex removes the tenant index entry of a deleted application
// when nothing else of it is left. It puts the entry back when something was
// written meanwhile, or when that cannot be told: an entry too many is
// harmless, a missing one hides a live application or an unfinished delete. ctx is already scoped to tenantID.
func (s *BackendStorage) dropAppTenantIndex(ctx context.Context, op, tenantID, clientID string) error {
	if tenantID == "" {
		return nil
	}
	if left, err := s.appLeft(ctx, op, tenantID, clientID); err != nil || left {
		return err
	}
	entry := appTenantKey(tenantID, clientID)
	if err := s.delete(ctx, entry); err != nil && !dberrors.IsNotFound(err) {
		return err
	}
	left, err := s.appLeft(ctx, op, tenantID, clientID)
	if err == nil && !left {
		return nil
	}
	return errors.Join(err, s.put(ctx, entry, []byte(clientID)))
}

// appLeft reports whether anything of the application is left that the index
// entry must lead to: a record, a deletion marker under either key, or a full
// copy of an older build. ctx is already scoped to tenantID.
func (s *BackendStorage) appLeft(ctx context.Context, op, tenantID, clientID string) (bool, error) {
	record, err := s.readAppRecord(ctx, tenantID, clientID)
	if err != nil || record.state != appRecordAbsent {
		return err == nil, err
	}
	legacy, err := s.readLegacyApp(ctx, op, clientID)
	if err != nil {
		return false, err
	}
	return legacy.of(tenantID, clientID) && legacy.state != legacyAppOwnerEntry, nil
}

// ClaimFleetEnrolment takes the enrolment claim of (tenantID, nodeName) for
// ttl, in the tenant's own store. It returns ErrFleetEnrolmentClaimed while
// another enrolment holds it. A store without guarded writes refuses before
// anything is written.
func (s *BackendStorage) ClaimFleetEnrolment(ctx context.Context, tenantID, nodeName string, ttl time.Duration) (*FleetEnrolmentClaim, error) {
	const op = "iam.fleet_enrolment.claim"
	if err := s.requireGuardedWrites(op); err != nil {
		return nil, err
	}
	store := backendFleetClaimStore{s: s, tenantID: tenantID}
	return acquireFleetEnrolmentClaim(ctx, store, fleetEnrolmentClaimKey(tenantID, nodeName), ttl, time.Now)
}

// Compile-time checks: BackendStorage decides conditional application
// writes and fleet enrolment claims in the store.
var (
	_ ConditionalAppStorage = (*BackendStorage)(nil)
	_ FleetEnrolmentClaimer = (*BackendStorage)(nil)
)

// ListApps retrieves applications for a tenant.
func (s *BackendStorage) ListApps(ctx context.Context, tenantID string, opts ListOptions) ([]*Application, error) {
	// The listed tenant owns both the index and the records, so the scan and
	// every resolution run against that tenant's store (go-quicbaas#644).
	appCtx := appTenantContext(ctx, tenantID)

	// Get app IDs from tenant index
	prefix := KeyPrefixTenant + tenantID + KeyPrefixApp
	values, err := s.list(appCtx, prefix)
	if err != nil {
		return nil, err
	}
	apps := make([]*Application, 0, len(values))
	for _, clientIDBytes := range values {
		app, err := s.GetAppByTenant(ctx, tenantID, string(clientIDBytes))
		if err != nil {
			continue
		}
		apps = append(apps, app)
	}

	// Apply pagination
	if opts.Offset > 0 && opts.Offset < len(apps) {
		apps = apps[opts.Offset:]
	} else if opts.Offset >= len(apps) {
		return []*Application{}, nil
	}

	if opts.Limit > 0 && opts.Limit < len(apps) {
		apps = apps[:opts.Limit]
	}

	return apps, nil
}

// CountTenantAppIndex counts the tenant's application index entries,
// including any whose record cannot be read, which ListApps skips. The
// self-registration discard reads it so a live application never passes
// as absent. An entry is left out only when reads that succeeded show that
// there is no application behind it (tenantAppIndexStands).
func (s *BackendStorage) CountTenantAppIndex(ctx context.Context, tenantID string) (int, error) {
	appCtx := appTenantContext(ctx, tenantID)
	values, err := s.list(appCtx, KeyPrefixTenant+tenantID+KeyPrefixApp)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return 0, nil
		}
		return 0, err
	}
	count := 0
	for _, clientID := range values {
		if s.tenantAppIndexStands(appCtx, tenantID, string(clientID)) {
			count++
		}
	}
	return count, nil
}

// tenantAppIndexStands reports whether the index entry of clientID in tenantID
// can stand for an application: a live record, a full copy of this tenant under
// the legacy key, or a value that cannot be read or does not decode. A deletion
// marker as the record, or no record and no full copy of this tenant, is an
// entry that a delete left behind.
func (s *BackendStorage) tenantAppIndexStands(appCtx context.Context, tenantID, clientID string) bool {
	const op = "iam.app.count_index"
	record, err := s.readAppRecord(appCtx, tenantID, clientID)
	if err != nil {
		return true
	}
	if record.state != appRecordAbsent {
		return record.state != appRecordDeleted
	}
	legacy, err := s.readLegacyApp(appCtx, op, clientID)
	if err != nil || legacy.state == legacyAppCorrupt {
		return true
	}
	return legacy.state == legacyAppFullCopy && legacy.of(tenantID, clientID)
}

// ValidateClientSecret validates a client secret against the stored digest.
//
// Only the current PBKDF2-HMAC-SHA256 form is verified; a pre-#37 bcrypt
// record is refused with ErrSecretRotationRequired (owner-ruled 2026-08-25).
//
// This path does not rehash, and with the legacy form refused there is nothing
// left to rehash from -- a stored digest changes only when the secret is
// rotated. The previous note about deferring an online upgrade to #119 no
// longer applies and has been removed rather than left to mislead: it
// described a rehash-on-auth this function never performed.
func (s *BackendStorage) ValidateClientSecret(ctx context.Context, clientID, clientSecret string) (bool, error) {
	// This seam is reached before a caller's tenant is known, so the log names
	// the tenant of the record, or the context's when there is no record.
	tenantID := contextTenant(ctx)
	if err := clientSecretCheckable(ctx, clientSecret); err != nil {
		if errors.Is(err, ErrSecretEmpty) {
			s.logClientAuthRefusal(clientID, tenantID, clientAuthReasonEmptySecret, err)
		}
		return false, err
	}

	app, err := s.GetApp(ctx, clientID)
	if err == nil {
		// A record resolved out of a different tenant than the request was
		// scoped to is reported, not refused: enforcement belongs to the
		// tenant-named read seam (GetAppByTenant, which every management
		// surface goes through), and the token endpoints derive their scope
		// from the credential itself, so a mismatch here means the deployment
		// holds a record whose namespace and tenant field disagree. That is
		// the state go-quicbaas#644 created, and an operator who sees this
		// line knows to re-enroll rather than to hunt for a broken token
		// endpoint.
		if tenantID != "" && app.TenantID != "" && app.TenantID != tenantID {
			s.warnClientAuthTenantMismatch(clientID, tenantID, app.TenantID)
		}
		tenantID = app.TenantID
	}

	valid, reason, err := checkRecordSecret(app, err, clientID, clientSecret)
	if !valid {
		s.logClientAuthRefusal(clientID, tenantID, reason, err)
	}
	return valid, err
}

// Reasons a client authentication was refused. They name the check that
// refused, never the material presented, and they are written to the operator
// log only -- the OAuth2 response stays the single opaque invalid_client for
// every one of them.
const (
	clientAuthReasonEmptySecret    = "empty client_secret"
	clientAuthReasonUnknownClient  = "unknown client_id"
	clientAuthReasonSecretMismatch = "client_secret mismatch"
	clientAuthReasonSecretUnusable = "stored client_secret unusable"
	clientAuthReasonTenantMismatch = "tenant mismatch"
	clientAuthReasonRecordCorrupt  = "client record does not decode"

	// The key derivation failed, so the secret was not checked.
	clientAuthReasonDerivationFailed = "key derivation failed"

	// clientAuthReasonCertificateMethod: the secret matched, but the client is
	// registered to authenticate with a certificate.
	clientAuthReasonCertificateMethod = "client registered for certificate authentication"
)

// logClientAuthRefusal implements clientAuthRefusalLogger. A pre-KDF digest
// already names itself, and names the remedy; a second, vaguer line would only
// bury it. A store failure has no reason and is not logged here.
func (s *BackendStorage) logClientAuthRefusal(clientID, tenantID, reason string, err error) {
	switch {
	case errors.Is(err, ErrSecretRotationRequired):
		warnRotationRequired(s.logger, clientID)
	case reason != "":
		s.warnClientAuthFailed(clientID, tenantID, reason)
	}
}

// warnClientAuthFailed records which check refused a client authentication.
//
// Before this, POST /oauth2/token answered 401 invalid_client with NO server
// log line at all, and the grant handler collapsed the lookup error and the
// verdict into one condition -- so an unknown client, a wrong secret and a
// record the store could not reach were indistinguishable to an operator and
// in the code alike (go-quicbaas#644). Diagnosing a fleet-wide enrollment
// outage needed a hand-built reproduction against a live node.
//
// This does NOT weaken the non-enumeration guarantees the response side keeps:
// the OAuth2 error body and status are identical for every reason, and every
// refusal still performs exactly one key derivation, so neither the answer nor
// the time it took distinguishes a client that exists from one that does not.
// The reason exists only in the operator's log, which an unauthenticated caller
// cannot read. No secret, presented or stored, is ever an argument here.
func (s *BackendStorage) warnClientAuthFailed(clientID, tenantID, reason string) {
	if s.logger == nil {
		return
	}
	s.logger.Warnf("oauth2 client authentication failed: client_id=%s tenant=%s reason=%s",
		clientID, tenantID, reason)
}

// warnClientAuthTenantMismatch records a record whose stored tenant disagrees
// with the tenant the request was scoped to. See warnClientAuthFailed for why
// the reason never reaches the caller.
func (s *BackendStorage) warnClientAuthTenantMismatch(clientID, ctxTenant, appTenant string) {
	if s.logger == nil {
		return
	}
	s.logger.Warnf("oauth2 client authentication resolved a mis-homed record: client_id=%s tenant=%s app_tenant=%s reason=%s",
		clientID, ctxTenant, appTenant, clientAuthReasonTenantMismatch)
}

// -----------------------------------------------------------------------------
// TokenStorage implementation
// -----------------------------------------------------------------------------

// StoreAuthCode stores an authorization code with a guarded create when the
// store has one. A store without a guarded delete refuses it, and so does a
// router whose resolved store lacks guarded writes: a code it holds could
// never be consumed.
func (s *BackendStorage) StoreAuthCode(ctx context.Context, code *AuthCodeData) error {
	const op = "iam.authcode.store"
	// A code is issued only where it can be consumed: without a guarded
	// delete every exchange refuses the take and leaves the record behind
	// for good, so the store refuses the issuance before writing anything.
	if s.deleter == nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &guardedDeleteUnsupportedError{op: op}}
	}
	data, err := json.Marshal(code)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	if s.creator == nil {
		return s.put(ctx, authCodeKey(code.Code), data)
	}
	// The issuance is itself a guarded write. A tenant router has the guarded
	// verbs whatever store it resolves, so the outer capability proves
	// nothing about the tenant's store; its guarded create resolves that
	// store and refuses one without guarded writes, so a code the exchange
	// could not take is never handed out (#3671).
	stored, err := s.creator.PutIfAbsent(ctx, authCodeKey(code.Code), data)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrStorage, Op: op, Err: err}
	}
	if !stored {
		return &dberrors.QBError{Code: dberrors.ErrAlreadyExists, Op: op}
	}
	return nil
}

// TakeAuthCode reads an authorization code and removes it with a guarded
// delete of the bytes it read. Only the caller whose delete removes the code
// gets it; every other caller gets a not-found error. A store without a
// guarded delete refuses the take.
func (s *BackendStorage) TakeAuthCode(ctx context.Context, code string) (*AuthCodeData, error) {
	const op = "iam.authcode.take"
	if s.deleter == nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &guardedDeleteUnsupportedError{op: op}}
	}
	key := authCodeKey(code)
	data, err := s.get(ctx, key)
	if err != nil {
		return nil, err
	}
	deleted, err := s.deleter.CompareAndDelete(ctx, key, data)
	if err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrStorage, Op: op, Err: err}
	}
	if !deleted {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: op}
	}

	var authCode AuthCodeData
	if err := json.Unmarshal(data, &authCode); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	return &authCode, nil
}

// StoreToken stores a token.
func (s *BackendStorage) StoreToken(ctx context.Context, token *Token) error {
	if token.UserID == 0 {
		// A pre-owner record that is written again gets its owner filled in.
		if owner := tokenOwner(token); owner != 0 {
			owned := *token
			owned.UserID = owner
			token = &owned
		}
	}
	data, err := json.Marshal(token)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.token.store", Err: err}
	}

	if err := s.put(ctx, tokenKey(token.TenantID, token.JTI), data); err != nil {
		return err
	}

	// Create the token value index for opaque (refresh) tokens. The index is
	// keyed by the SHA-256 of the token's VALUE — the secret the client
	// presents — because that is the only handle a refresh request carries.
	// (Keying it by JTI, as an earlier revision did, made GetTokenByValue
	// unresolvable and silently broke every refresh grant.) The stored value
	// carries the token's tenant so GetTokenByValue can resolve the
	// tenant-scoped token key without an ambient tenant in context:
	// value = "<tenantID>:<jti>". It is written untenanted for the same
	// reason — see tokenValueIndexContext.
	//
	// A failed index write is FATAL, unlike the legacy dual-write above. The
	// index is the credential's only resolution path, so swallowing the error
	// hands the client a refresh token that is already dead and defers the
	// failure to a 401 fifteen minutes later.
	if token.TokenType == TokenTypeRefresh && token.ValueHash != "" {
		if err := s.put(tokenValueIndexContext(ctx), tokenValueKey(token.ValueHash), []byte(token.TenantID+":"+token.JTI)); err != nil {
			return err
		}
		// Dual-write the tenant-scoped entry for the migration window, so a
		// ROLLBACK to the tenant-routed reader still resolves credentials
		// minted while this version was deployed. Best-effort, unlike the
		// shared write above: this copy is only insurance for a downgrade, and
		// the shared entry is what every reader on this version uses.
		_ = s.put(ctx, tokenValueKey(token.ValueHash), []byte(token.TenantID+":"+token.JTI))
	}

	return nil
}

// GetToken retrieves a token by JTI.
func (s *BackendStorage) GetToken(ctx context.Context, jti string) (*Token, error) {
	// Resolve via the tenant-scoped key (tenant from context, set by the
	// handler from the JWT tenant_id claim) with a legacy global fallback.
	tenantID := contextTenant(ctx)
	// The token lives under its tenant-scoped key (an empty tenant still has
	// a distinct scoped key, e.g. "__iam:token::<jti>").
	data, err := s.get(ctx, tokenKey(tenantID, jti))
	if dberrors.IsNotFound(err) {
		return s.getLegacyToken(ctx, tenantID, jti, err)
	}
	if err != nil {
		return nil, err
	}

	var token Token
	if err := json.Unmarshal(data, &token); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.token.get", Err: err}
	}

	return &token, nil
}

// legacyTokenKey returns the global key a token record had before records
// were scoped by tenant.
func legacyTokenKey(jti string) string {
	return KeyPrefixIAM + "token:" + jti
}

// getLegacyToken reads a token record still stored under its pre-tenant
// global key. Such a row keeps its revoked flag: without this read, a
// revoked, unexpired legacy token would read as absent, and absent means
// not revoked. The row is used only when it belongs to tenantID; otherwise
// notFound is returned, so another tenant's row never answers.
func (s *BackendStorage) getLegacyToken(ctx context.Context, tenantID, jti string, notFound error) (*Token, error) {
	data, err := s.get(ctx, legacyTokenKey(jti))
	if dberrors.IsNotFound(err) {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	var token Token
	if err := json.Unmarshal(data, &token); err != nil {
		return nil, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.token.get", Err: err}
	}
	if token.TenantID != tenantID {
		return nil, notFound
	}
	return &token, nil
}

// GetTokenByValue retrieves a token by its opaque string value. The presented
// secret is hashed to derive the index key (see StoreToken).
//
// The index is a POINTER, and a pointer is a claim, not a proof. The record it
// names is therefore re-checked against the presented secret before it is
// returned: the resolved Token.ValueHash must equal the hash of what the caller
// actually holds. Without that check, anything able to write the (now shared)
// index — a corrupted entry, a stale one left by an earlier scheme, a writer
// with shared-store access — could point an attacker-known secret hash at a
// victim's refresh JTI and have RefreshSession redeem that session. The
// comparison is constant-time and the mismatch is reported as not-found, so a
// probe cannot distinguish a bad pointer from an unknown secret.
func (s *BackendStorage) GetTokenByValue(ctx context.Context, tokenValue string) (*Token, error) {
	wantHash := HashTokenValue(tokenValue)

	jtiData, err := s.get(tokenValueIndexContext(ctx), tokenValueKey(wantHash))
	if err != nil {
		// Dual-read for the migration window: entries written before the index
		// moved to the shared store live in the ISSUING tenant's keyspace, and
		// a tenant-scoped caller (the OAuth2 token endpoint scopes itself from
		// the client id) is the only one that can still reach them. Without
		// this, upgrading would strand every non-system-tenant OAuth refresh
		// token that worked before it. The fallback is for not-found only: an
		// outage of the shared index is returned, never answered from the
		// tenant-scoped copy.
		if !dberrors.IsNotFound(err) {
			return nil, err
		}
		if contextTenant(ctx) == "" {
			return nil, err
		}
		jtiData, err = s.get(ctx, tokenValueKey(wantHash))
		if err != nil {
			return nil, err
		}
	}

	// The value index stores "<tenantID>:<jti>" for tenant-scoped resolution.
	// Legacy entries stored only the bare jti; handle both.
	raw := string(jtiData)
	jti := raw
	if idx := strings.Index(raw, ":"); idx >= 0 {
		ctx = tenantctx.WithTenant(ctx, raw[:idx])
		jti = raw[idx+1:]
	}
	token, err := s.GetToken(ctx, jti)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(token.ValueHash), []byte(wantHash)) != 1 {
		return nil, &dberrors.QBError{Code: dberrors.ErrNotFound, Op: "iam.token.get_by_value"}
	}
	return token, nil
}

// RevokeToken marks a token as revoked under its own tenant-scoped key, the
// only copy of the record, and returns that write's error.
func (s *BackendStorage) RevokeToken(ctx context.Context, jti string) error {
	token, err := s.GetToken(ctx, jti)
	if err != nil {
		return err
	}

	token.Revoked = true

	data, err := json.Marshal(token)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.token.revoke", Err: err}
	}

	return s.put(ctx, tokenKey(token.TenantID, jti), data)
}

// RevokeTokenIfLive revokes the credential jti only if it is still live and
// reports whether this call revoked it: a compare-and-swap from the record's
// current unrevoked bytes to the same record marked revoked, on the
// tenant-scoped key of the context's tenant. It returns false when the record
// is absent or already revoked or the swap is lost, so of concurrent
// redemptions of one refresh credential exactly one wins. It never reads or
// writes the retired global key. A kv without CompareAndSwap is refused, never
// written unconditionally. When the token's own tenant-scoped key differs from
// the one swapped, it is written revoked too and that write's error is
// returned.
func (s *BackendStorage) RevokeTokenIfLive(ctx context.Context, jti string) (bool, error) {
	const op = "iam.token.revoke_if_live"
	cas, ok := s.kv.(compareAndSwapKV)
	if !ok {
		return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: &SessionRefreshRotationUnsupportedError{}}
	}
	key := tokenKey(contextTenant(ctx), jti)
	raw, err := s.get(ctx, key)
	if err != nil {
		// A credential with no record under its tenant's key (one written
		// only under the retired global key, or none at all) cannot be
		// revoked atomically, so it is not live: the refresh is refused as
		// an invalid grant, not answered with a server error.
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	var token Token
	if err := json.Unmarshal(raw, &token); err != nil {
		return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	if token.Revoked {
		return false, nil
	}
	token.Revoked = true
	data, err := json.Marshal(&token)
	if err != nil {
		return false, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
	}
	swapped, err := cas.CompareAndSwap(ctx, key, raw, data)
	if err != nil {
		return false, &dberrors.QBError{Code: dberrors.ErrStorage, Op: op, Err: err}
	}
	if !swapped {
		return false, nil
	}
	if scoped := tokenKey(token.TenantID, jti); scoped != key {
		if err := s.put(ctx, scoped, data); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ConsumeRefreshToken is the earlier name of RevokeTokenIfLive, kept for
// callers that use it.
func (s *BackendStorage) ConsumeRefreshToken(ctx context.Context, jti string) (bool, error) {
	return s.RevokeTokenIfLive(ctx, jti)
}

// IsTokenRevoked checks if a token is revoked.
func (s *BackendStorage) IsTokenRevoked(ctx context.Context, jti string) (bool, error) {
	token, err := s.GetToken(ctx, jti)
	if err != nil {
		if dberrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}

	return token.Revoked, nil
}

// DeleteExpiredTokens removes expired tokens.
func (s *BackendStorage) DeleteExpiredTokens(ctx context.Context) error {
	prefix := KeyPrefixIAM + "token:"
	type scanned struct {
		key  string
		data []byte
	}
	var entries []scanned
	if err := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		entries = append(entries, scanned{key: key, data: append([]byte(nil), value...)})
		return nil
	}); err != nil {
		return err
	}

	now := time.Now()
	for _, entry := range entries {
		var token Token
		if err := json.Unmarshal(entry.data, &token); err != nil {
			continue
		}
		if token.Expires.Before(now) {
			// Delete the row the scan found, which for a record written
			// before the upgrade is its legacy global key, as well as the
			// tenant-scoped key; deleting only the latter left every expired
			// legacy row to be scanned again on each run.
			_ = s.delete(ctx, entry.key)
			if scoped := tokenKey(token.TenantID, token.JTI); scoped != entry.key {
				_ = s.delete(ctx, scoped)
			}
			// Also clean up the value index for refresh tokens. It is keyed by
			// the token's ValueHash — deleting tokenValueKey(JTI), as this once
			// did, matched nothing and leaked an entry per expired token. BOTH
			// copies StoreToken writes are removed: the shared one every reader
			// on this version uses, and the tenant-scoped rollback copy. Leaving
			// the second behind would reintroduce the same leak one store over.
			if token.TokenType == TokenTypeRefresh && token.ValueHash != "" {
				indexKey := tokenValueKey(token.ValueHash)
				_ = s.delete(tokenValueIndexContext(ctx), indexKey)
				_ = s.delete(withTokenTenant(ctx, token.TenantID), indexKey)
			}
		}
	}

	return nil
}

// ListTokensByUser retrieves tokens for a user.
func (s *BackendStorage) ListTokensByUser(ctx context.Context, userID string) ([]*Token, error) {
	prefix := KeyPrefixIAM + "token:"
	values, err := s.list(ctx, prefix)
	if err != nil {
		return nil, err
	}

	// The prefix scan spans every tenant's token keys; de-duplicate by JTI so
	// a token is listed once.
	tokens := make([]*Token, 0)
	seen := make(map[string]struct{})
	for _, data := range values {
		var token Token
		if err := json.Unmarshal(data, &token); err != nil {
			continue
		}
		if token.Subject != userID {
			continue
		}
		if _, dup := seen[token.JTI]; dup {
			continue
		}
		seen[token.JTI] = struct{}{}
		tokens = append(tokens, &token)
	}

	return tokens, nil
}

// AccountRevocationGeneration returns the account's revocation generation;
// zero when none was ever recorded.
func (s *BackendStorage) AccountRevocationGeneration(ctx context.Context, tenantID string, uid uint64) (uint64, error) {
	data, err := s.get(ctx, revocationGenerationKey(tenantID, uid))
	if dberrors.IsNotFound(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	gen, err := strconv.ParseUint(string(data), 10, 64)
	if err != nil {
		return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.revocationGeneration.get", Err: err}
	}
	return gen, nil
}

// maxRevocationGenerationBumpAttempts bounds the retries of one generation
// bump that keeps losing its conditional write to concurrent bumps.
const maxRevocationGenerationBumpAttempts = 32

// errRevocationGenerationUnsupported refuses a kv that cannot write the
// generation conditionally.
var errRevocationGenerationUnsupported = errors.New("iam: token storage cannot move a revocation generation atomically")

// errRevocationGenerationContended is returned when every attempt of a bump
// lost its conditional write.
var errRevocationGenerationContended = errors.New("iam: revocation generation bump lost every conditional write")

// BumpAccountRevocationGeneration moves the account's revocation generation
// on by one with a conditional write: the first bump creates the generation
// with PutIfAbsent, every later one swaps the value it read for the next one
// with CompareAndSwap, and a bump that loses to a concurrent one reads again
// and retries. So every bump lands on its own value, and a token minted from
// a generation between two concurrent bumps is older than the second one. A
// kv without both conditional writes is refused, never written blindly.
func (s *BackendStorage) BumpAccountRevocationGeneration(ctx context.Context, tenantID string, uid uint64) (uint64, error) {
	const op = "iam.revocationGeneration.bump"
	cas, ok := s.kv.(compareAndSwapKV)
	if !ok || s.creator == nil {
		return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: errRevocationGenerationUnsupported}
	}
	key := revocationGenerationKey(tenantID, uid)
	for range maxRevocationGenerationBumpAttempts {
		raw, err := s.get(ctx, key)
		if dberrors.IsNotFound(err) {
			stored, err := s.creator.PutIfAbsent(ctx, key, []byte("1"))
			if err != nil {
				return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
			}
			if stored {
				return 1, nil
			}
			continue
		}
		if err != nil {
			return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		cur, err := strconv.ParseUint(string(raw), 10, 64)
		if err != nil {
			return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		next := cur + 1
		swapped, err := cas.CompareAndSwap(ctx, key, raw, []byte(strconv.FormatUint(next, 10)))
		if err != nil {
			return 0, &dberrors.QBError{Code: dberrors.ErrInternal, Op: op, Err: err}
		}
		if swapped {
			return next, nil
		}
	}
	return 0, &dberrors.QBError{Code: dberrors.ErrConflict, Op: op, Err: errRevocationGenerationContended}
}

// ListTokensByOwner lists the tokens issued to account uid in tenantID,
// matched on the recorded owner (Token.UserID) and not on the subject
// string. A token with no recorded owner, such as a service-account token,
// is never listed for any account.
func (s *BackendStorage) ListTokensByOwner(ctx context.Context, tenantID string, uid uint64) ([]*Token, error) {
	if uid == 0 {
		return nil, dberrors.New(dberrors.ErrInvalidInput, "iam.BackendStorage.ListTokensByOwner", "uid is required")
	}
	values, err := s.list(ctx, KeyPrefixIAM+"token:")
	if err != nil {
		return nil, err
	}
	tokens := make([]*Token, 0)
	seen := make(map[string]struct{})
	for _, data := range values {
		var token Token
		if err := json.Unmarshal(data, &token); err != nil {
			continue
		}
		if !tokenOwnedBy(&token, tenantID, uid) {
			continue
		}
		if _, dup := seen[token.JTI]; dup {
			continue
		}
		seen[token.JTI] = struct{}{}
		tokens = append(tokens, &token)
	}
	return tokens, nil
}

// tokenOwnedBy reports whether token was issued to account uid in tenantID,
// by its recorded owner (see tokenOwner). A token with no owner, such as a
// service-account token, is never attributed to an account.
func tokenOwnedBy(token *Token, tenantID string, uid uint64) bool {
	return token != nil && uid != 0 && token.TenantID == tenantID && tokenOwner(token) == uid
}

// tokenOwner returns the account uid a token was issued to. Token.UserID is
// the owner record. A refresh token written before that field existed
// carries its owner only in the login session it renews: when the frozen
// session names an account, that account owns it, as
// prepareRefreshCredential would have recorded, whether or not the session
// also names a login (its sid): renewal accepts both shapes. Zero means no
// owner.
func tokenOwner(token *Token) uint64 {
	if token.UserID != 0 {
		return token.UserID
	}
	if token.TokenType != TokenTypeRefresh {
		return 0
	}
	if sess := token.Session; sess != nil {
		return sess.UserID
	}
	return 0
}

// RevokeUserTokens revokes all tokens for a user.
func (s *BackendStorage) RevokeUserTokens(ctx context.Context, userID string) error {
	tokens, err := s.ListTokensByUser(ctx, userID)
	if err != nil {
		return err
	}

	for _, token := range tokens {
		// Revoke under the token's own tenant so GetToken inside RevokeToken
		// resolves the tenant-scoped key.
		tokenCtx := tenantctx.WithTenant(ctx, token.TenantID)
		if err := s.RevokeToken(tokenCtx, token.JTI); err != nil {
			continue // Best effort
		}
	}

	return nil
}

// -----------------------------------------------------------------------------
// PolicyStorage implementation
// -----------------------------------------------------------------------------

// CreatePolicy creates a new policy.
func (s *BackendStorage) CreatePolicy(ctx context.Context, tenantID string, policy *Policy) error {
	key := policyKey(tenantID, policy.Metadata.Name)

	_, err := s.get(ctx, key)
	if err == nil {
		return ErrAlreadyExists
	}

	data, err := encodeStoredPolicy(policy)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.policy.create", Err: err}
	}

	return s.put(ctx, key, data)
}

// GetPolicy retrieves a policy by name.
func (s *BackendStorage) GetPolicy(ctx context.Context, tenantID, name string) (*Policy, error) {
	data, err := s.get(ctx, policyKey(tenantID, name))
	if err != nil {
		return nil, err
	}

	policy, loadErr := decodeStoredPolicy(tenantID, name, data)
	if loadErr != nil {
		warnPolicyNotApplied(s.logger, loadErr)
		return nil, loadErr
	}

	return policy, nil
}

// UpdatePolicy updates an existing policy.
func (s *BackendStorage) UpdatePolicy(ctx context.Context, tenantID string, policy *Policy) error {
	key := policyKey(tenantID, policy.Metadata.Name)

	_, err := s.get(ctx, key)
	if err != nil {
		return err
	}

	data, err := encodeStoredPolicy(policy)
	if err != nil {
		return &dberrors.QBError{Code: dberrors.ErrInternal, Op: "iam.policy.update", Err: err}
	}

	return s.put(ctx, key, data)
}

// DeletePolicy deletes a policy.
func (s *BackendStorage) DeletePolicy(ctx context.Context, tenantID, name string) error {
	_, err := s.get(ctx, policyKey(tenantID, name))
	if err != nil {
		return err
	}
	return s.delete(ctx, policyKey(tenantID, name))
}

// ListPolicies lists policies for a tenant.
func (s *BackendStorage) ListPolicies(ctx context.Context, tenantID string, opts ListOptions) ([]*Policy, error) {
	prefix := KeyPrefixTenant + tenantID + KeyPrefixPolicy
	// A record that does not decode strictly is listed as a flagged entry
	// (LoadError set, no rules), never dropped, so no caller applies it
	// unawares.
	var policies []*Policy
	err := s.kv.Scan(ctx, prefix, func(key string, value []byte) error {
		policy, loadErr := decodeStoredPolicy(tenantID, strings.TrimPrefix(key, prefix), value)
		if loadErr != nil {
			warnPolicyNotApplied(s.logger, loadErr)
			policy = flaggedPolicy(loadErr)
		}
		policies = append(policies, policy)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Apply pagination
	if opts.Offset > 0 && opts.Offset < len(policies) {
		policies = policies[opts.Offset:]
	} else if opts.Offset >= len(policies) {
		return []*Policy{}, nil
	}

	if opts.Limit > 0 && opts.Limit < len(policies) {
		policies = policies[:opts.Limit]
	}

	return policies, nil
}
