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

	"github.com/jeremyhahn/go-qrdb/pkg/credentials"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"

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
	resp, err := svc.GetSecret(ctx, &service.GetSecretRequest{SecretID: secretID})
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
	resp, err := svc.EnsureSecret(ctx, &service.EnsureSecretRequest{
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

	// 1. credential:// — tenant-scoped when the node exposes its barrier
	// registry, its tenant home stores and its concrete system credential
	// service; otherwise the servicer-backed resolver.
	//
	// Guard against a nil qrdbNode (test-stub / external-CA path where the
	// node is not built): no credential resolver is registered in that case,
	// so credential:// URIs fall through to the literal strategy.
	if node := s.getQRDBNode(); node != nil {
		if svcs := node.Services(); svcs != nil && svcs.Credential != nil {
			br := node.BarrierRegistry()
			homes := qrdbTenantHomes(node)
			system := qrdbSystemCredentialService(svcs.Credential)
			if br != nil && homes != nil && system != nil {
				// Tenant-scoped: a request carrying a tenant reads that
				// tenant's home store under its barrier and fails closed
				// (ErrTenantCredentialStoreUnavailable) when the tenant has
				// no barrier or it is sealed; it never falls back to the
				// system store. A request without a tenant reads the system
				// service. The tenant is go-qrdb's central binding
				// (tenantctx.Lookup).
				reg.Register(qrdbsecret.NewCredentialResolver(
					qrdbsecret.NewTenantScopedCredentialRetrieve(
						br,
						homes,
						system,
						tenantctx.Lookup,
					),
				))
			} else {
				// Seal disabled, barrier registry not yet built (sealed
				// state), or the node exposes no home-store source or
				// concrete system credential service: use the node's
				// credential servicer, which resolves each verb's store from
				// the caller's tenant itself.
				reg.Register(qrdbsecret.CredentialResolverFromServicer(svcs.Credential))
			}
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

// qrdbTenantHomesSource is the node accessor for the tenant home-store
// source. go-qrdb v0.58.7-alpha's node exposes none (lifecycle.Node has no
// HomeStoreSource field and node.Node no accessor), so the check is a type
// assertion: until the pinned go-qrdb carries it, qrdbTenantHomes returns nil
// and buildSecretRegistry keeps the servicer-backed resolver.
type qrdbTenantHomesSource interface {
	TenantHomes() tenant.HomeStoreSource
}

// qrdbSystemCredentialSource is the accessor for the concrete system
// credentials.CredentialService behind the node's CredentialServicer. In
// go-qrdb v0.58.7-alpha service.CredentialService keeps it unexported, so
// qrdbSystemCredentialService returns nil until go-qrdb exposes it.
type qrdbSystemCredentialSource interface {
	SystemCredentialService() *credentials.CredentialService
}

// qrdbTenantHomes returns the node's tenant home-store source, or nil when the
// node does not expose one.
func qrdbTenantHomes(node any) tenant.HomeStoreSource {
	src, ok := node.(qrdbTenantHomesSource)
	if !ok {
		return nil
	}
	return src.TenantHomes()
}

// qrdbSystemCredentialService returns the concrete system credential service
// behind svc, or nil when svc does not expose one.
func qrdbSystemCredentialService(svc any) *credentials.CredentialService {
	src, ok := svc.(qrdbSystemCredentialSource)
	if !ok {
		return nil
	}
	return src.SystemCredentialService()
}

// GetSecretRegistry returns the unified secret resolver registry. It is nil
// until after initializeCA has run (i.e. after the qrdb node is online). SDK
// consumers (e.g. go-trusted-platform) should call this after Server.Start has
// returned to obtain a fully-populated registry.
func (s *Server) GetSecretRegistry() *qrdbsecret.ResolverRegistry {
	return s.secretRegistry
}
