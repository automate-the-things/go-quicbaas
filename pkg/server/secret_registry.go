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

	qrdbsecure "github.com/jeremyhahn/go-qrdb/pkg/secure"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// ErrKMSUnavailableError is returned by the lazy kms:// resolver when the
// SecretsService has not yet been started (i.e. before startSecrets completes).
// This is expected at CA bring-up time: the credential:// and literal resolvers
// are the only usable strategies during that window.
type ErrKMSUnavailableError struct{}

// Error implements the error interface.
func (e *ErrKMSUnavailableError) Error() string {
	return "kms: secrets service is not yet available (startSecrets has not run)"
}

// nodeResolutionContext marks the resolution of a reference in the node's own
// configuration, which has no caller and no tenant, as the platform's work.
// Every other context is returned as it is.
func nodeResolutionContext(ctx context.Context) context.Context {
	if _, bound := tenantctx.Lookup(ctx); bound || service.CallerBound(ctx) {
		return ctx
	}
	return auth.NewSystemContext(ctx)
}

// lazyKMSSecretsClient implements secrets.SecretsClient backed by the Server's
// quicBaaSService.Secrets(). The service may be nil at CA bring-up time
// (before startSecrets runs); when it is nil, GetSecret returns
// ErrKMSUnavailableError so callers receive a clear typed error instead of a
// nil-pointer panic.
type lazyKMSSecretsClient struct {
	s *Server
}

// Compile-time check that lazyKMSSecretsClient satisfies secrets.SecretsClient.
var _ secrets.SecretsClient = (*lazyKMSSecretsClient)(nil)

// GetSecret retrieves a secret by secretID. Returns ErrKMSUnavailableError
// when the SecretsService has not yet been initialized.
func (c *lazyKMSSecretsClient) GetSecret(ctx context.Context, secretID string) ([]byte, error) {
	if c.s.quicBaaSService == nil {
		return nil, &ErrKMSUnavailableError{}
	}
	svc := c.s.quicBaaSService.Secrets()
	if svc == nil {
		return nil, &ErrKMSUnavailableError{}
	}
	resp, err := svc.GetSecret(nodeResolutionContext(ctx), &service.GetSecretRequest{SecretID: secretID})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// Compile-time check that lazyKMSSecretsClient supports ensure=true.
var _ secrets.SecretsEnsurer = (*lazyKMSSecretsClient)(nil)

// EnsureSecret implements secrets.SecretsEnsurer: it returns the secret at
// secretID, generating and persisting a fresh high-entropy value on first use.
// This backs the `kms://...?ensure=true&len=N&enc=E` form that platform configs
// use for CA key passwords, TPM SRK auth, ACME account keys, and similar — so a
// first boot provisions them automatically instead of failing "not found".
// EnsureSecret is idempotent: later calls return the same stored value.
func (c *lazyKMSSecretsClient) EnsureSecret(ctx context.Context, secretID string, length int, encoding string) ([]byte, error) {
	if c.s.quicBaaSService == nil {
		return nil, &ErrKMSUnavailableError{}
	}
	svc := c.s.quicBaaSService.Secrets()
	if svc == nil {
		return nil, &ErrKMSUnavailableError{}
	}
	resp, err := svc.EnsureSecret(nodeResolutionContext(ctx), &service.EnsureSecretRequest{
		SecretID: secretID,
		Length:   length,
		Encoding: encoding,
	})
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// buildSecretRegistry constructs the unified secret resolver registry for this
// Server. It is called after the qrdb node is online (so the credential store
// is available) but before startSecrets, giving the kms:// and remote-kms://
// resolvers a lazy initialization path that defers SecretsService access until
// the service has been started.
//
// Registration order:
//  1. credential:// — system-scoped credential store via the embedded qrdb node.
//     Usable immediately after node init. Returns ErrNilContext / ResolutionFailedError.
//  2. kms:// — local KMS via a lazy SecretsClient that returns ErrKMSUnavailableError
//     before startSecrets completes. After startSecrets the full KMS is available.
//  3. remote-kms:// — remote KMS (nil client = returns InvalidSecretURIError on resolve).
//
// A value that matches no registered scheme is NOT a secret reference: the
// registry returns it verbatim under StrategyLiteral. Generate-on-first-use is
// expressed with `kms://<path>?ensure=true`, never by pattern-matching the
// value itself.
//
// The returned registry is stored on s.secretRegistry and also accessible via
// GetSecretRegistry() for SDK consumers.
func (s *Server) buildSecretRegistry() *qrdbsecret.ResolverRegistry {
	reg := qrdbsecret.NewResolverRegistry()

	// 1. credential:// — the caller's tenant's barrier-backed store, or the
	// system store for a system caller; a tenant caller is refused while the
	// node has no barrier registry (seal disabled, or sealed before Unseal).
	//
	// Guard against a nil qrdbNode (test-stub / external-CA path where the
	// node is not built): no credential resolver is registered in that case,
	// so credential:// URIs fall through to the literal strategy.
	if node := s.getQRDBNode(); node != nil {
		if svcs := node.Services(); svcs != nil && svcs.Credential != nil {
			// The store and the lease scope are resolved together on
			// every call (resolveCredentialRead): a tenant read goes to the
			// tenant's barrier-backed store, and its lease is looked up in
			// that tenant; a system read goes to the system store, and its
			// lease is looked up in system scope. A tenant read while the
			// node has no barrier registry (seal disabled, or sealed before
			// Unseal completes) is refused, never served from the system
			// store. The barrier registry and system credential service are
			// read from the node on every call, as the generator reads them,
			// so a graph replacement never leaves reads on the store it
			// replaced.
			reg.Register(qrdbsecret.NewCredentialResolver(
				resolveCredentialRead(s.currentBarrierRegistry, s.currentSystemCredentialRetriever, s.dynamicCredentialLeaseValidator),
			))
		}
	}

	// 2. kms:// — lazy, backed by the quicbaas SecretsService (available after
	// startSecrets). The LocalKMSResolver is always non-nil because
	// lazyKMSSecretsClient is never nil. secrets.SecretResolver is now an alias
	// for qrdbsecret.SecretResolver so concrete resolvers register directly.
	reg.Register(secrets.NewLocalKMSResolver(&lazyKMSSecretsClient{s: s}))

	// 3. remote-kms:// — remote KMS with a nil client. The RemoteKMSResolver
	// guards against a nil client in Resolve, returning an appropriate error.
	reg.Register(secrets.NewRemoteKMSResolver(nil))

	return reg
}

// GetSecretRegistry returns the unified secret resolver registry. It is nil
// until after initializeCA has run (i.e. after the qrdb node is online). SDK
// consumers (e.g. go-trusted-platform) should call this after Server.Start has
// returned to obtain a fully-populated registry.
func (s *Server) GetSecretRegistry() *qrdbsecret.ResolverRegistry {
	return s.secretRegistry
}

// currentSystemCredentialRetriever is the node's system credential service as
// it is now, or nil when the node has none.
func (s *Server) currentSystemCredentialRetriever() qrdbsecret.CredentialRetriever {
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

// credentialRetrieveFrom is the tenant-scoped credential:// read over
// resolvers that are asked on every call for the node's current barrier
// registry and system credential service, as dynamicCredentialStoresFrom
// asks them for minting: a re-unseal or an encryption migration replaces the
// node's service graph and closes the old storage, so neither is captured.
// The node's credential service reads the store of the tenant bound on the
// request context (go-qrdb's tenantctx binding), so a tenant caller's read is
// made with its tenant bound and a system caller's with none. A tenant read
// while there is no barrier registry, or for a tenant with no barrier in it,
// is refused, never served from the
// system store. A call made while there is no system credential service
// answers errNilSystemCredentialService.
func credentialRetrieveFrom(
	registry func() *qrdbsdk.BarrierRegistry,
	system func() qrdbsecret.CredentialRetriever,
) qrdbsecret.CredentialRetrieveFunc {
	return func(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
		var svc qrdbsecret.CredentialRetriever
		if system != nil {
			svc = system()
		}
		if svc == nil {
			return nil, errNilSystemCredentialService
		}
		if tid, ok := credentialTenant(ctx); ok {
			var br *qrdbsdk.BarrierRegistry
			if registry != nil {
				br = registry()
			}
			if br == nil {
				return nil, fmt.Errorf("%w: tenant %q, credential %q", errTenantCredentialStoreUnavailable, tid, name)
			}
			// A tenant with no barrier of its own has no store, as the
			// credential generator finds: it is refused here, before the
			// node's credential service is asked.
			if _, err := br.GetTenant(tid); err != nil {
				return nil, fmt.Errorf("%w: tenant %q, credential %q: %w", errTenantCredentialStoreUnavailable, tid, name, err)
			}
			ctx = tenantctx.WithTenant(ctx, tid)
		}
		return svc.CredentialRetrieveBuffer(ctx, name)
	}
}

// errNilSystemCredentialService refuses a credential:// read made while the
// node has no system credential service.
var errNilSystemCredentialService = errors.New("credential: no system credential service")

// errTenantCredentialStoreUnavailable refuses a tenant's credential:// read
// while the node has no barrier registry to reach the tenant's store.
var errTenantCredentialStoreUnavailable = errors.New("credential: the tenant's credential store is unavailable")

// resolveCredentialRead is the credential:// read. On every call it resolves
// the caller's tenant (refusing one that does not resolve), then the store
// for that tenant and the lease scope for it together: a tenant caller's
// store is its barrier-backed store, and the lease of a generated
// credential is looked up in that tenant; a system caller's store is the
// system credential service, and the lease is looked up in system scope.
// A tenant caller is refused while there is no barrier registry, so its
// read never reaches the system store under a lease lookup made in its own
// tenant.
func resolveCredentialRead(
	registry func() *qrdbsdk.BarrierRegistry,
	system func() qrdbsecret.CredentialRetriever,
	validator func() service.DynamicCredentialLeaseValidator,
) qrdbsecret.CredentialRetrieveFunc {
	return func(ctx context.Context, name string) (*qrdbsecure.Buffer, error) {
		tid, err := credentialReadTenantScope(ctx)
		if err != nil {
			return nil, err
		}
		var br *qrdbsdk.BarrierRegistry
		if registry != nil {
			br = registry()
		}
		if br == nil && tid != "" {
			return nil, fmt.Errorf("%w: tenant %q, credential %q", errTenantCredentialStoreUnavailable, tid, name)
		}
		scope := func(context.Context) (string, error) { return tid, nil }
		if err := checkDynamicCredentialLease(ctx, validator, scope, credentialTenantScope, name); err != nil {
			return nil, err
		}
		return credentialRetrieveFrom(func() *qrdbsdk.BarrierRegistry { return br }, system)(ctx, name)
	}
}
