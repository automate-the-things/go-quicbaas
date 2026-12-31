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

package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/lease"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// errNoSystemCredentialStore is returned for a system call when the node has
// no system credential service.
var errNoSystemCredentialStore = errors.New("dynamic secrets: no system credential service")

// errNoTenantBarrierRegistry refuses a tenant call when the node has no
// barrier registry: it is never routed to the system store instead.
var errNoTenantBarrierRegistry = errors.New("dynamic secrets: no tenant barrier registry for a tenant call")

// errNoCredentialTenantLookup refuses every call when no tenant lookup is
// configured: the caller's tenant cannot be told apart from system scope.
var errNoCredentialTenantLookup = errors.New("dynamic secrets: no tenant lookup for credential routing")

// systemCredentialStore is the part of go-qrdb's service-layer credential
// service the credential generator writes through for a call with no tenant.
type systemCredentialStore interface {
	CredentialStore(ctx context.Context, name string, value []byte) error
	CredentialDelete(ctx context.Context, name string) error
	CredentialRetrieve(ctx context.Context, name string) ([]byte, error)
}

// tenantCredentialStore writes to one tenant's barrier-backed credential
// service.
type tenantCredentialStore struct {
	svc *qrdbsdk.VersionedCredentialService
}

func (t tenantCredentialStore) Put(ctx context.Context, name string, value []byte) error {
	return t.svc.StoreCredential(ctx, name, value)
}

func (t tenantCredentialStore) Delete(ctx context.Context, name string) error {
	return t.svc.DeleteCredential(ctx, name)
}

func (t tenantCredentialStore) Retrieve(ctx context.Context, name string) ([]byte, error) {
	return t.svc.RetrieveCredential(ctx, name)
}

func (t tenantCredentialStore) ListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	return t.svc.ListCredentialVersions(ctx, name)
}

func (t tenantCredentialStore) RetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error) {
	return t.svc.RetrieveCredentialVersion(ctx, name, version)
}

// systemStoreAdapter writes to the system credential service.
type systemStoreAdapter struct {
	svc systemCredentialStore
}

func (a systemStoreAdapter) Put(ctx context.Context, name string, value []byte) error {
	return a.svc.CredentialStore(ctx, name, value)
}

func (a systemStoreAdapter) Delete(ctx context.Context, name string) error {
	return a.svc.CredentialDelete(ctx, name)
}

func (a systemStoreAdapter) Retrieve(ctx context.Context, name string) ([]byte, error) {
	return a.svc.CredentialRetrieve(ctx, name)
}

// systemCredentialVersions is the part of the system credential service that
// reads a credential's retained versions.
type systemCredentialVersions interface {
	CredentialListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error)
	CredentialRetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error)
}

// systemVersionedStoreAdapter is the system store of a system credential
// service that reads retained versions. Only it is a credstore.VersionReader:
// a service that cannot read them gives the plain systemStoreAdapter, so the
// generator's teardown check refuses to mint into it.
type systemVersionedStoreAdapter struct {
	systemStoreAdapter
	versions systemCredentialVersions
}

func (a systemVersionedStoreAdapter) ListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error) {
	return a.versions.CredentialListVersions(ctx, name)
}

func (a systemVersionedStoreAdapter) RetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error) {
	return a.versions.CredentialRetrieveVersion(ctx, name, version)
}

// systemStoreFor is the credential store over the system credential service
// sys: one that reads retained versions when sys can, and one that cannot
// otherwise.
func systemStoreFor(sys systemCredentialStore) credstore.Store {
	plain := systemStoreAdapter{svc: sys}
	if v, ok := sys.(systemCredentialVersions); ok {
		return systemVersionedStoreAdapter{systemStoreAdapter: plain, versions: v}
	}
	return plain
}

// dynamicCredentialStores routes the credential generator's writes the way
// go-qrdb's tenant-scoped credential retrieve routes its reads, so a
// generated credential resolves where it was written: a call with a tenant
// goes to that tenant's barrier, a call bound to the system tenant to the
// system credential service, and a call with no tenant is refused. A tenant with no registered barrier is an error; it never falls
// back to the system store, and neither does a call whose tenant lookup
// fails. The tenant's credential service is built fresh
// on every call, because a rekey can replace a tenant barrier.
func dynamicCredentialStores(
	br *qrdbsdk.BarrierRegistry,
	system systemCredentialStore,
	lookup func(context.Context) (string, error),
) credstore.StoreFor {
	return dynamicCredentialStoresFrom(
		func() *qrdbsdk.BarrierRegistry { return br },
		func() systemCredentialStore { return system },
		lookup,
	)
}

// dynamicCredentialStoresFrom is dynamicCredentialStores over resolvers that
// are asked on every call for the node's current barrier registry and system
// credential service. A re-unseal or an encryption migration replaces the
// node's service graph and closes the old storage, so neither is captured.
func dynamicCredentialStoresFrom(
	registry func() *qrdbsdk.BarrierRegistry,
	system func() systemCredentialStore,
	lookup func(context.Context) (string, error),
) credstore.StoreFor {
	return func(ctx context.Context) (credstore.Store, error) {
		// The caller is resolved first, whatever is configured: a named
		// tenant never reaches the system store, even when the barrier
		// registry is missing.
		if lookup == nil {
			return nil, errNoCredentialTenantLookup
		}
		tid, err := lookup(ctx)
		if err != nil {
			return nil, err
		}
		if tid != "" {
			var br *qrdbsdk.BarrierRegistry
			if registry != nil {
				br = registry()
			}
			if br == nil {
				return nil, errNoTenantBarrierRegistry
			}
			tb, err := br.GetTenant(tid)
			if err != nil {
				return nil, err
			}
			svc, err := qrdbsdk.NewVersionedCredentialService(
				&qrdbsdk.CredentialConfig{Strategy: qrdbsdk.CredentialStrategyBarrier},
				tb.Barrier(),
				slog.Default(),
			)
			if err != nil {
				return nil, err
			}
			return tenantCredentialStore{svc: svc}, nil
		}
		var sys systemCredentialStore
		if system != nil {
			sys = system()
		}
		if sys == nil {
			return nil, errNoSystemCredentialStore
		}
		return systemStoreFor(sys), nil
	}
}

// credentialTenantOp names the operation in a tenant refusal.
const credentialTenantOp = "dynamic secrets credential store"

// credentialTenantScope is the tenant credential routing uses: the caller's
// tenant, read as tenantctx.FromContext reads it. That is go-qrdb's central
// tenant binding first, then the tenant of the authenticated go-qrdb
// identity. Both bindings are set by authentication, never supplied by the
// request, and the result is the tenant the dynamic-secrets service scopes
// its roles and leases to.
//
// ("", nil) is system scope, and only a call bound to the system tenant
// (tenantctx.WithSystem) has it. A call with no tenant at all is refused
// with the MissingTenantError, like every other failure, so it never
// reaches the system credential service.
func credentialTenantScope(ctx context.Context) (string, error) {
	return resolveCredentialTenant(ctx, tenantctx.FromContext)
}

// resolveCredentialTenant reads the tenant through from and returns its
// error. A central binding that disagrees with the authenticated identity's
// tenant is a CrossTenantError.
func resolveCredentialTenant(ctx context.Context, from func(context.Context, string) (string, error)) (string, error) {
	bound, hasBinding := tenantctx.Lookup(ctx)
	identityTenant := ""
	if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil {
		identityTenant = identity.TenantID
	}
	if hasBinding && identityTenant != "" &&
		qrdbsdk.NormalizeTenantID(bound) != qrdbsdk.NormalizeTenantID(identityTenant) {
		return "", &tenantctx.CrossTenantError{
			Operation:    credentialTenantOp,
			CallerTenant: identityTenant,
			TargetTenant: bound,
		}
	}

	tid, err := from(ctx, credentialTenantOp)
	if err != nil {
		return "", err
	}
	if tid == "" || tenantctx.IsSystem(tid) {
		return "", nil
	}
	return tid, nil
}

// credentialReadTenantScope is the tenant a credential:// read is routed by.
// A read of a stored credential with no tenant anywhere keeps the
// system-scoped resolution it had before tenant routing; a dynamic
// credential's read is checked by enforceDynamicCredentialLease, which does
// not accept it.
func credentialReadTenantScope(ctx context.Context) (string, error) {
	tid, err := credentialTenantScope(ctx)
	if err == nil {
		return tid, nil
	}
	var missing *tenantctx.MissingTenantError
	if errors.As(err, &missing) {
		if _, bound := tenantctx.Lookup(ctx); !bound && qrdbsdk.IdentityFromContext(ctx) == nil {
			return "", nil
		}
	}
	return "", err
}

// credentialTenant is credentialReadTenantScope in the shape go-qrdb's
// tenant-scoped credential retrieve takes: a tenant, or none for system
// scope. It is used only behind refuseUnresolvedCredentialTenant, which has
// already refused a call whose tenant does not resolve.
func credentialTenant(ctx context.Context) (string, bool) {
	tid, err := credentialReadTenantScope(ctx)
	if err != nil || tid == "" {
		return "", false
	}
	return tid, true
}

// refuseUnresolvedCredentialTenant refuses a credential read whose tenant
// does not resolve, before retrieve can route it to the system store.
func refuseUnresolvedCredentialTenant(retrieve func(context.Context, string) ([]byte, error)) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		if _, err := credentialReadTenantScope(ctx); err != nil {
			return nil, err
		}
		return retrieve(ctx, name)
	}
}

// errNoDynamicCredentialLeases refuses a dynamic credential read when the
// node has no dynamic-secrets service to check its lease with.
var errNoDynamicCredentialLeases = errors.New("dynamic secrets: no lease validator for a dynamic credential read")

// enforceDynamicCredentialLease refuses a read of a generated credential
// (credential://dynamic-<id>) unless its lease is active now. The lease is
// checked on every read, so a credential is unreadable from the moment its
// lease expires or is revoked, before the reaper deletes the material. The
// caller's tenant is resolved strictly, as for minting, and bound for the
// lease lookup. Any other name, and a dynamic-<id> name the service never
// minted (a credential stored under it by hand), is passed to retrieve
// unchanged.
func enforceDynamicCredentialLease(
	validator func() service.DynamicCredentialLeaseValidator,
	retrieve func(context.Context, string) ([]byte, error),
) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		if err := checkDynamicCredentialLease(ctx, validator, credentialReadTenantScope, credentialTenantScope, name); err != nil {
			return nil, err
		}
		return retrieve(ctx, name)
	}
}

// systemCredentialScope is the scope of a read through the node's own
// credential service: the system store, whatever tenant the caller carries.
func systemCredentialScope(context.Context) (string, error) { return "", nil }

// checkDynamicCredentialLease returns nil when name may be read from the
// store readScope resolves for ctx: it is not a generated credential's name,
// the service never minted it in that store's tenant, or its lease is active
// now. A generated credential is also refused when strictScope (the tenant
// resolution minting uses; nil for none) does not resolve, so the caller's
// tenant is never guessed for one.
func checkDynamicCredentialLease(
	ctx context.Context,
	validator func() service.DynamicCredentialLeaseValidator,
	readScope, strictScope func(context.Context) (string, error),
	name string,
) error {
	credentialID, dynamic := credstore.ParseReferenceName(name)
	if !dynamic {
		return nil
	}
	_, err := dynamicCredentialLease(ctx, validator, readScope, strictScope, credentialID)
	return err
}

// dynamicCredentialLease is checkDynamicCredentialLease for the credential
// credentialID, and also reports whether the service minted it in the
// tenant readScope resolves: false, with a nil error, for a credential
// stored by hand under a generated name.
func dynamicCredentialLease(
	ctx context.Context,
	validator func() service.DynamicCredentialLeaseValidator,
	readScope, strictScope func(context.Context) (string, error),
	credentialID string,
) (bool, error) {
	tid, err := readScope(ctx)
	if err != nil {
		return false, err
	}
	var strictErr error
	if strictScope != nil {
		_, strictErr = strictScope(ctx)
	}
	var v service.DynamicCredentialLeaseValidator
	if validator != nil {
		v = validator()
	}
	if v == nil {
		if strictErr != nil {
			return false, strictErr
		}
		return false, errNoDynamicCredentialLeases
	}
	lctx := tenantctx.WithSystem(ctx)
	if tid != "" {
		lctx = tenantctx.WithTenant(ctx, tid)
	}
	err = v.ValidateCredentialLease(lctx, credentialID)
	if errors.Is(err, service.ErrNotGeneratedCredential) {
		return false, nil
	}
	if strictErr != nil {
		return false, strictErr
	}
	return err == nil, err
}

// leaseGuardedCredentialServicer is the node's system credential service as
// every direct credential API serves it (the qrdb protocol servers through
// the credential proxy, gRPC, MCP and the sealed-window REST routes): a
// generated credential's value and its versions are readable only while its
// lease is active, as through credential://.
type leaseGuardedCredentialServicer struct {
	qrdbsdk.ServiceCredentialServicer
	validator func() service.DynamicCredentialLeaseValidator
	// tenantStores resolves a tenant caller's barrier-backed credential
	// store, where the credential generator wrote that tenant's credential.
	tenantStores credstore.StoreFor
}

// guardCredentialServicer wraps cs in the lease check; nil stays nil.
func (s *Server) guardCredentialServicer(cs qrdbsdk.ServiceCredentialServicer) qrdbsdk.ServiceCredentialServicer {
	if cs == nil {
		return nil
	}
	if _, guarded := cs.(*leaseGuardedCredentialServicer); guarded {
		return cs
	}
	return &leaseGuardedCredentialServicer{
		ServiceCredentialServicer: cs,
		validator:                 s.dynamicCredentialLeaseValidator,
		tenantStores:              dynamicCredentialStoresFrom(s.currentBarrierRegistry, s.currentSystemCredentialStore, credentialTenantScope),
	}
}

// tenantCredentialVersions is the read side of a tenant's barrier-backed
// credential store.
type tenantCredentialVersions interface {
	Retrieve(ctx context.Context, name string) ([]byte, error)
	RetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error)
}

// generatedCredentialReader checks name's lease in the caller's tenant and
// returns the store the credential generator wrote it to: nil for the
// node's own credential service (any name that is not generated, a system
// caller, or a dynamic-<id> name the tenant's service never minted), or the
// tenant's barrier-backed store for a tenant caller's generated credential.
// The tenant is resolved once, as for minting and credential:// reads, and
// the same tenant scopes the lease check and the material read.
func (g *leaseGuardedCredentialServicer) generatedCredentialReader(ctx context.Context, name string) (tenantCredentialVersions, error) {
	credentialID, dynamic := credstore.ParseReferenceName(name)
	if !dynamic {
		return nil, nil
	}
	tid, err := credentialReadTenantScope(ctx)
	if err != nil {
		return nil, err
	}
	scope := func(context.Context) (string, error) { return tid, nil }
	minted, err := dynamicCredentialLease(ctx, g.validator, scope, credentialTenantScope, credentialID)
	if err != nil || tid == "" {
		return nil, goneCredentialNotFound(name, err)
	}
	if !minted {
		// The node's own service holds the value: its system lease, if
		// the system scope minted it, still governs the read.
		_, err := dynamicCredentialLease(ctx, g.validator, systemCredentialScope, nil, credentialID)
		return nil, goneCredentialNotFound(name, err)
	}
	if g.tenantStores == nil {
		return nil, errNoTenantBarrierRegistry
	}
	st, err := g.tenantStores(tenantctx.WithTenant(ctx, tid))
	if err != nil {
		return nil, err
	}
	r, ok := st.(tenantCredentialVersions)
	if !ok {
		return nil, fmt.Errorf("dynamic secrets: credential %q: the tenant credential store cannot be read", name)
	}
	return r, nil
}

// goneCredentialNotFound gives a lease check's answer for a generated
// credential that is gone the class the credential store gives a name it does
// not hold: a revoked or expired lease, or a destroyed credential, is
// qrdbsdk.ErrCredentialNotFound, which every transport answers as not found.
// Any other error, a failed lease or storage read among them, keeps its own
// class.
func goneCredentialNotFound(name string, err error) error {
	if err == nil {
		return nil
	}
	var revoked *lease.LeaseRevokedError
	var expired *lease.LeaseExpiredError
	if errors.As(err, &revoked) || errors.As(err, &expired) || qberrors.IsNotFound(err) {
		return fmt.Errorf("%w: %s", qrdbsdk.ErrCredentialNotFound, name)
	}
	return err
}

func (g *leaseGuardedCredentialServicer) CredentialRetrieve(ctx context.Context, name string) ([]byte, error) {
	r, err := g.generatedCredentialReader(ctx, name)
	if err != nil {
		return nil, err
	}
	if r != nil {
		return r.Retrieve(ctx, name)
	}
	return g.ServiceCredentialServicer.CredentialRetrieve(ctx, name)
}

func (g *leaseGuardedCredentialServicer) CredentialRetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error) {
	r, err := g.generatedCredentialReader(ctx, name)
	if err != nil {
		return nil, err
	}
	if r != nil {
		return r.RetrieveVersion(ctx, name, version)
	}
	return g.ServiceCredentialServicer.CredentialRetrieveVersion(ctx, name, version)
}

// errGeneratedCredentialWrite refuses a direct write, rotation or delete of
// a credential the dynamic-secrets service minted.
var errGeneratedCredentialWrite = errors.New("dynamic secrets: a generated credential is written and deleted only through its lease")

// refuseGeneratedCredentialWrite returns nil when the direct credential API
// may write, rotate or delete name: it is not a generated credential's name,
// or the dynamic-secrets service never minted it. A credential the service
// minted is changed only by its generator and its lease's teardown, so no
// direct writer can rotate a leased value into a version history that
// outlives the lease, or replace it between the teardown's check of the
// minted value and its delete. A name the service cannot classify (no lease
// validator, or a failed lookup) is refused.
func (g *leaseGuardedCredentialServicer) refuseGeneratedCredentialWrite(ctx context.Context, name string) error {
	credentialID, dynamic := credstore.ParseReferenceName(name)
	if !dynamic {
		return nil
	}
	var v service.DynamicCredentialLeaseValidator
	if g.validator != nil {
		v = g.validator()
	}
	if v == nil {
		return fmt.Errorf("%w: credential %q: %w", errGeneratedCredentialWrite, name, errNoDynamicCredentialLeases)
	}
	err := v.ValidateCredentialLease(tenantctx.WithSystem(ctx), credentialID)
	if errors.Is(err, service.ErrNotGeneratedCredential) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: credential %q: %w", errGeneratedCredentialWrite, name, err)
	}
	return fmt.Errorf("%w: credential %q", errGeneratedCredentialWrite, name)
}

func (g *leaseGuardedCredentialServicer) CredentialStore(ctx context.Context, name string, value []byte) error {
	if err := g.refuseGeneratedCredentialWrite(ctx, name); err != nil {
		return err
	}
	return g.ServiceCredentialServicer.CredentialStore(ctx, name, value)
}

func (g *leaseGuardedCredentialServicer) CredentialSubmit(ctx context.Context, name string, value []byte) error {
	if err := g.refuseGeneratedCredentialWrite(ctx, name); err != nil {
		return err
	}
	return g.ServiceCredentialServicer.CredentialSubmit(ctx, name, value)
}

func (g *leaseGuardedCredentialServicer) CredentialDelete(ctx context.Context, name string) error {
	if err := g.refuseGeneratedCredentialWrite(ctx, name); err != nil {
		return err
	}
	return g.ServiceCredentialServicer.CredentialDelete(ctx, name)
}

func (g *leaseGuardedCredentialServicer) CredentialRotate(ctx context.Context, name string, opts qrdbsdk.RotateOptions) (*qrdbsdk.RotateResult, error) {
	if err := g.refuseGeneratedCredentialWrite(ctx, name); err != nil {
		return nil, err
	}
	return g.ServiceCredentialServicer.CredentialRotate(ctx, name, opts)
}

// dynamicCredentialLeaseValidator is the dynamic-secrets service's lease
// check, or nil before startDynamicSecrets has attached it.
func (s *Server) dynamicCredentialLeaseValidator() service.DynamicCredentialLeaseValidator {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dynamicCredentialLeases
}

// registerDynamicSecretGenerators registers the production dynamic-secret
// generators. The credential generator needs the node's credential service
// (seal enabled); without one nothing is registered, and CreateRole refuses
// the type as an unknown generator.
func (s *Server) registerDynamicSecretGenerators(gens *credentials.GeneratorRegistry) error {
	if s.currentSystemCredentialStore() == nil {
		return nil
	}
	gen, err := credstore.NewGenerator(dynamicCredentialStoresFrom(
		s.currentBarrierRegistry, s.currentSystemCredentialStore, credentialTenantScope))
	if err != nil {
		return err
	}
	return gens.Register(gen)
}

// currentBarrierRegistry is the node's barrier registry as it is now, or nil.
func (s *Server) currentBarrierRegistry() *qrdbsdk.BarrierRegistry {
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	return node.BarrierRegistry()
}

// currentSystemCredentialStore is the node's system credential service as it
// is now, or nil when the node has none.
func (s *Server) currentSystemCredentialStore() systemCredentialStore {
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	svcs := node.Services()
	if svcs == nil || svcs.Credential == nil {
		return nil
	}
	return svcs.Credential
}
