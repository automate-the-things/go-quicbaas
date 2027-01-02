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
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	// secretsKeyRoot is the root the secrets backend keeps its keys under.
	secretsKeyRoot = "_qb/secrets/"
	// secretsTenantRoot starts the path of every secret that belongs to a
	// tenant: tenant/<id>/<secret>. A path without it is a platform secret.
	secretsTenantRoot = "tenant/"
)

// SecretTenantMismatchError refuses a secrets operation on a key of a tenant
// the call was not authorized for.
type SecretTenantMismatchError struct{ Operation string }

// Error implements the error interface.
func (e *SecretTenantMismatchError) Error() string {
	return "secrets " + e.Operation + ": the secret belongs to another tenant than the call"
}

// SecretCallerRequiredError refuses a secrets operation, on a tenant's key or
// a platform one, whose context carries no caller and is not the platform's
// own work.
type SecretCallerRequiredError struct{ Operation string }

// Error implements the error interface.
func (e *SecretCallerRequiredError) Error() string {
	return "secrets " + e.Operation + ": the call carries no authenticated caller"
}

// tenantSecretsKVStore keeps each secret in the store of the tenant its key
// names, and a platform secret in the system tenant's.
//
// Every call must carry a caller or be marked as the platform's own work
// (auth.NewSystemContext), for a platform secret as for a tenant's. The secrets
// service puts the tenant of the authorized call in the key, and the store
// checks it again: the key's tenant must be the one bound to the context. Both
// are checked before a store is opened.
type tenantSecretsKVStore struct {
	store *tenantRoutingKVStore
	// tenants lists the node's tenants, whose stores the platform's sweep
	// visits one by one: the system tenant's store holds none of their keys.
	tenants func(ctx context.Context) ([]string, error)
	// skipped is told of a tenant a sweep could not list.
	skipped func(tenantID string, err error)
}

var _ secrets.KVStoreWriter = (*tenantSecretsKVStore)(nil)

// newTenantSecretsKVStore returns the store the secrets backend runs on.
func (s *Server) newTenantSecretsKVStore() *tenantSecretsKVStore {
	return &tenantSecretsKVStore{
		store:   s.ownTenantStore(),
		tenants: s.secretTenants,
		skipped: func(tenantID string, err error) {
			s.logger.Warnf("secrets: tenant %s is left out of the sweep: %v", tenantID, err)
		},
	}
}

// secretTenants lists the node's tenants without the system tenant. A node
// that runs no tenant service yet cannot say which tenants it has, and the
// error says so.
func (s *Server) secretTenants(ctx context.Context) ([]string, error) {
	if s.tenantUnsealRouter == nil {
		return nil, errTenantServiceUnavailable
	}
	infos, err := s.tenantUnsealRouter.ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(infos))
	for i := range infos {
		if !qrdbsdk.IsSystemTenant(infos[i].ID) {
			ids = append(ids, infos[i].ID)
		}
	}
	return ids, nil
}

// secretPathTenant returns the tenant a secret's path names, or false for a
// platform secret.
func secretPathTenant(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, secretsTenantRoot)
	if !ok {
		return "", false
	}
	tenantID, _, ok := strings.Cut(rest, "/")
	return tenantID, ok && tenantID != ""
}

// scope returns the context key is reached with, or refuses the call.
func (s *tenantSecretsKVStore) scope(ctx context.Context, op, key string) (context.Context, error) {
	if !service.CallerBound(ctx) {
		return nil, &dberrors.QBError{Code: dberrors.ErrUnauthorized, Op: "secrets." + op, Err: &SecretCallerRequiredError{Operation: op}}
	}
	owner, ok := secretPathTenant(strings.TrimPrefix(key, secretsKeyRoot))
	if !ok {
		return tenantctx.WithSystem(ctx), nil
	}
	tenantID, err := tenantctx.FromContext(ctx, "secrets."+op)
	if err != nil {
		return nil, err
	}
	if tenantID != owner {
		return nil, &dberrors.QBError{Code: dberrors.ErrCrossTenantAccess, Op: "secrets." + op, Err: &SecretTenantMismatchError{Operation: op}}
	}
	return tenantctx.WithTenant(ctx, owner), nil
}

// secretStoreError reports a sealed tenant as unavailable and returns every
// other error as it is.
func secretStoreError(err error) error {
	if errors.Is(err, qrdbsdk.ErrTenantStoreSealed) {
		return &dberrors.QBError{Code: dberrors.ErrUnavailable, Op: "secrets.store", Err: err}
	}
	return err
}

// Put stores value at key in its tenant's store.
func (s *tenantSecretsKVStore) Put(ctx context.Context, key string, value []byte) error {
	ctx, err := s.scope(ctx, "put", key)
	if err != nil {
		return err
	}
	return secretStoreError(s.store.Put(ctx, key, value))
}

// Get reads key from its tenant's store.
func (s *tenantSecretsKVStore) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, err := s.scope(ctx, "get", key)
	if err != nil {
		return nil, err
	}
	data, err := s.store.Get(ctx, key)
	return data, secretStoreError(err)
}

// Delete removes key from its tenant's store.
func (s *tenantSecretsKVStore) Delete(ctx context.Context, key string) error {
	ctx, err := s.scope(ctx, "delete", key)
	if err != nil {
		return err
	}
	return secretStoreError(s.store.Delete(ctx, key))
}

// Scan iterates the pairs under prefix.
//
// A prefix inside a tenant's keys reads that tenant's store. Any other prefix
// reads the platform's secrets only, except for the platform's own sweep
// (auth.NewSystemContext), which then gets the keys of every tenant, unless the
// context asks for the platform's secrets only. A tenant that cannot be read,
// such as a sealed one, is reported and does not stop the sweep.
func (s *tenantSecretsKVStore) Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error {
	path := strings.TrimPrefix(prefix, secretsKeyRoot)
	scoped, err := s.scope(ctx, "scan", prefix)
	if err != nil {
		return err
	}
	if _, ok := secretPathTenant(path); ok {
		return secretStoreError(s.store.Scan(scoped, prefix, fn))
	}
	err = s.store.Scan(scoped, prefix, func(key string, value []byte) error {
		if _, ok := secretPathTenant(strings.TrimPrefix(key, secretsKeyRoot)); ok {
			return nil
		}
		return fn(key, value)
	})
	sweep := auth.IsSystemContext(ctx) && ctx.Value(platformSecretsOnlyKey{}) == nil
	if err != nil || !sweep || !strings.HasPrefix(secretsTenantRoot, path) {
		return secretStoreError(err)
	}
	return s.scanTenants(ctx, fn)
}

// scanTenants iterates the secrets of every tenant, each in its own store.
func (s *tenantSecretsKVStore) scanTenants(ctx context.Context, fn func(key string, value []byte) error) error {
	tenants, err := s.tenants(ctx)
	if err != nil {
		return err
	}
	for _, tenantID := range tenants {
		var stop error
		err := s.store.Scan(tenantctx.WithTenant(ctx, tenantID), secretsKeyRoot+secretsTenantRoot+tenantID+"/",
			func(key string, value []byte) error {
				stop = fn(key, value)
				return stop
			})
		if stop != nil {
			return stop
		}
		if err != nil {
			s.skipped(tenantID, err)
		}
	}
	return nil
}

// List returns the keys Scan iterates.
func (s *tenantSecretsKVStore) List(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	err := s.Scan(ctx, prefix, func(key string, _ []byte) error {
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// PutIfAbsent forwards the guarded put to the key's tenant's store.
func (s *tenantSecretsKVStore) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	ctx, err := s.scope(ctx, "put", key)
	if err != nil {
		return false, err
	}
	stored, err := s.store.PutIfAbsent(ctx, key, value)
	return stored, secretStoreError(err)
}

// CompareAndDelete forwards the guarded delete to the key's tenant's store.
func (s *tenantSecretsKVStore) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	ctx, err := s.scope(ctx, "delete", key)
	if err != nil {
		return false, err
	}
	deleted, err := s.store.CompareAndDelete(ctx, key, expected)
	return deleted, secretStoreError(err)
}

// CompareAndSwap forwards the guarded swap to the key's tenant's store.
func (s *tenantSecretsKVStore) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	ctx, err := s.scope(ctx, "put", key)
	if err != nil {
		return false, err
	}
	swapped, err := s.store.CompareAndSwap(ctx, key, expected, next)
	return swapped, secretStoreError(err)
}

// nodeWorkKey marks a context as work the node started by itself.
type nodeWorkKey struct{}

// nodeWorkContext marks ctx as work the node started by itself, such as a
// sweep or a dispatch. The mark only says who started the work: it changes
// neither the tenant nor the caller of ctx. It is set where the node starts
// the work, never on the context of a request and never because a context
// lacks a caller. The one delivery that gets it is a webhook's, after its
// signature was verified.
func nodeWorkContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, nodeWorkKey{}, true)
}

// nodeWorkSecrets is the secrets manager the pooled provider accounts are read
// and written through. A call that nodeWorkContext marked and that has no
// caller runs as the platform's own work; every other call goes through as it
// is, so one without a caller is refused by the store.
type nodeWorkSecrets struct{ interfaces.SecretsManager }

// newPooledAccountSecrets returns the credential store of the node's pooled
// provider accounts over manager.
func newPooledAccountSecrets(manager interfaces.SecretsManager) *orchestration.AccountSecretStore {
	return orchestration.NewAccountSecretStore(&nodeWorkSecrets{SecretsManager: manager})
}

// bind returns the context path is reached with.
func (n *nodeWorkSecrets) bind(ctx context.Context, path string) context.Context {
	if ctx.Value(nodeWorkKey{}) == nil || service.CallerBound(ctx) {
		return ctx
	}
	return nodeSecretContext(ctx, path)
}

// StoreWithOptions implements interfaces.SecretsManager.
func (n *nodeWorkSecrets) StoreWithOptions(ctx context.Context, path string, data map[string][]byte, metadata map[string]string, opts *interfaces.StoreOptions) error {
	return n.SecretsManager.StoreWithOptions(n.bind(ctx, path), path, data, metadata, opts)
}

// Get implements interfaces.SecretsManager.
func (n *nodeWorkSecrets) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	return n.SecretsManager.Get(n.bind(ctx, path), path)
}

// Destroy implements interfaces.SecretsManager.
func (n *nodeWorkSecrets) Destroy(ctx context.Context, path string) error {
	return n.SecretsManager.Destroy(n.bind(ctx, path), path)
}

// nodeSecrets is the secrets manager as the node's own service plane uses it:
// it issues and delivers the credentials of the node's services with no caller
// behind it. Each operation runs in the tenant the path names, as the
// platform's own work.
type nodeSecrets struct{ manager *secrets.Manager }

var _ grants.SecretStore = (*nodeSecrets)(nil)

// platformSecretsOnlyKey marks a context whose listing stays in the platform's
// own secrets, although it is the platform's own work.
type platformSecretsOnlyKey struct{}

// nodeSecretContext marks ctx as the platform's own work, in the tenant path
// names or in the system tenant when it names none.
func nodeSecretContext(ctx context.Context, path string) context.Context {
	if tenantID, ok := secretPathTenant(path); ok {
		return auth.NewSystemContext(tenantctx.WithTenant(ctx, tenantID))
	}
	return auth.NewSystemContext(tenantctx.WithSystem(ctx))
}

// Store implements grants.SecretStore.
func (n *nodeSecrets) Store(ctx context.Context, path string, data map[string][]byte, metadata map[string]string) error {
	return n.manager.Store(nodeSecretContext(ctx, path), path, data, metadata)
}

// Get implements grants.SecretStore.
func (n *nodeSecrets) Get(ctx context.Context, path string) (map[string][]byte, map[string]string, error) {
	return n.manager.Get(nodeSecretContext(ctx, path), path)
}

// Destroy implements grants.SecretStore.
func (n *nodeSecrets) Destroy(ctx context.Context, path string) error {
	return n.manager.Destroy(nodeSecretContext(ctx, path), path)
}

// List implements grants.SecretStore. A prefix that names no tenant lists the
// platform's secrets only.
func (n *nodeSecrets) List(ctx context.Context, prefix string) ([]string, error) {
	if _, ok := secretPathTenant(prefix); !ok {
		ctx = context.WithValue(ctx, platformSecretsOnlyKey{}, true)
	}
	return n.manager.List(nodeSecretContext(ctx, prefix), prefix)
}
