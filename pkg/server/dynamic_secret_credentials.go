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
	"log/slog"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
	"github.com/jeremyhahn/go-quicbaas/pkg/credentials/credstore"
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

// dynamicCredentialStores routes the credential generator's writes the way
// go-qrdb's tenant-scoped credential retrieve routes its reads, so a
// generated credential resolves where it was written: a call with a tenant
// goes to that tenant's barrier, a call without one to the system credential
// service. A tenant with no registered barrier is an error; it never falls
// back to the system store, and neither does a call whose tenant lookup
// fails. The tenant's credential service is built fresh
// on every call, because a rekey can replace a tenant barrier.
func dynamicCredentialStores(
	br *qrdbsdk.BarrierRegistry,
	system systemCredentialStore,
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
		if system == nil {
			return nil, errNoSystemCredentialStore
		}
		return systemStoreAdapter{svc: system}, nil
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
// ("", nil) is system scope: the system tenant, or a call with no tenant at
// all. Every other failure is returned, so a call is refused rather than
// sent to the system credential service.
func credentialTenantScope(ctx context.Context) (string, error) {
	return resolveCredentialTenant(ctx, tenantctx.FromContext)
}

// resolveCredentialTenant reads the tenant through from. Only a
// MissingTenantError on a context that carries no tenant binding at all
// means system scope. A central binding that disagrees with the
// authenticated identity's tenant is a CrossTenantError.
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
		var missing *tenantctx.MissingTenantError
		if errors.As(err, &missing) && !hasBinding && identityTenant == "" {
			return "", nil
		}
		return "", err
	}
	if tid == "" || tenantctx.IsSystem(tid) {
		return "", nil
	}
	return tid, nil
}

// credentialTenant is credentialTenantScope in the shape go-qrdb's
// tenant-scoped credential retrieve takes: a tenant, or none for system
// scope. It is used only behind refuseUnresolvedCredentialTenant, which has
// already refused a call whose tenant does not resolve.
func credentialTenant(ctx context.Context) (string, bool) {
	tid, err := credentialTenantScope(ctx)
	if err != nil || tid == "" {
		return "", false
	}
	return tid, true
}

// refuseUnresolvedCredentialTenant refuses a credential read whose tenant
// does not resolve, before retrieve can route it to the system store.
func refuseUnresolvedCredentialTenant(retrieve func(context.Context, string) ([]byte, error)) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		if _, err := credentialTenantScope(ctx); err != nil {
			return nil, err
		}
		return retrieve(ctx, name)
	}
}

// registerDynamicSecretGenerators registers the production dynamic-secret
// generators. The credential generator needs the node's credential service
// (seal enabled); without one nothing is registered, and CreateRole refuses
// the type as an unknown generator.
func (s *Server) registerDynamicSecretGenerators(gens *credentials.GeneratorRegistry) error {
	node := s.getQRDBNode()
	if node == nil {
		return nil
	}
	svcs := node.Services()
	if svcs == nil || svcs.Credential == nil {
		return nil
	}
	gen, err := credstore.NewGenerator(dynamicCredentialStores(node.BarrierRegistry(), svcs.Credential, credentialTenantScope))
	if err != nil {
		return err
	}
	return gens.Register(gen)
}
