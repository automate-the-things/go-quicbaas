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
	"log/slog"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"

	"github.com/jeremyhahn/go-quicbaas/pkg/config/secrets"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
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

	// 1. credential:// — tenant-scoped when a BarrierRegistry is present;
	// falls back to system-scoped when the node has no barrier registry
	// (seal disabled, or sealed state before Unseal completes).
	//
	// Guard against a nil qrdbNode (test-stub / external-CA path where the
	// node is not built): no credential resolver is registered in that case,
	// so credential:// URIs fall through to the literal strategy.
	if node := s.getQRDBNode(); node != nil {
		if svcs := node.Services(); svcs != nil && svcs.Credential != nil {
			br := node.BarrierRegistry()
			if br != nil {
				// Tenant-scoped: routes to the per-tenant barrier-backed
				// CredentialService when the request context carries a tenant ID,
				// falls back to the system-scoped Credential service otherwise.
				// The tenant is the caller's authenticated tenant, read through
				// credentialTenant: the system tenant is system scope and
				// resolves from the system Credential service, the same store
				// dynamic credentials are minted into.
				// A call whose tenant does not resolve is refused before
				// it is routed (refuseUnresolvedCredentialTenant), and a
				// generated credential is read only while its lease is
				// active (enforceDynamicCredentialLease).
				// The barrier registry and system credential service are
				// read from the node on every call, as the generator reads
				// them, so a graph replacement never leaves reads on the
				// store it replaced.
				reg.Register(qrdbsecret.NewCredentialResolver(
					refuseUnresolvedCredentialTenant(enforceDynamicCredentialLease(
						s.dynamicCredentialLeaseValidator,
						s.currentCredentialRetrieve,
					)),
				))
			} else {
				// System-scoped fallback: seal disabled or barrier registry not
				// yet built (sealed state). Reads from the system credential
				// service, matching the pre-tenant-routing behaviour; the
				// service is read from the node on every call
				// (currentSystemCredentialRetrieve), so a graph replacement
				// never leaves reads on the store it replaced.
				// A generated credential is read only while its lease is
				// active.
				reg.Register(qrdbsecret.NewCredentialResolver(
					enforceDynamicCredentialLease(s.dynamicCredentialLeaseValidator, s.currentSystemCredentialRetrieve),
				))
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

// GetSecretRegistry returns the unified secret resolver registry. It is nil
// until after initializeCA has run (i.e. after the qrdb node is online). SDK
// consumers (e.g. go-trusted-platform) should call this after Server.Start has
// returned to obtain a fully-populated registry.
func (s *Server) GetSecretRegistry() *qrdbsecret.ResolverRegistry {
	return s.secretRegistry
}

// currentCredentialRetrieve reads name through the node's barrier registry
// and system credential service as they are at the time of the call.
func (s *Server) currentCredentialRetrieve(ctx context.Context, name string) ([]byte, error) {
	return credentialRetrieveFrom(s.currentBarrierRegistry, s.currentSystemCredentialRetriever)(ctx, name)
}

// currentSystemCredentialRetrieve reads name from the node's system
// credential service as it is at the time of the call, whatever tenant the
// caller carries.
func (s *Server) currentSystemCredentialRetrieve(ctx context.Context, name string) ([]byte, error) {
	system := s.currentSystemCredentialRetriever()
	if system == nil {
		return nil, qrdbsecret.ErrNilSystemCredentialService
	}
	return system.CredentialRetrieve(ctx, name)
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
// A call made while there is no system credential service answers
// qrdbsecret.ErrNilSystemCredentialService.
func credentialRetrieveFrom(
	registry func() *qrdbsdk.BarrierRegistry,
	system func() qrdbsecret.CredentialRetriever,
) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		var br *qrdbsdk.BarrierRegistry
		if registry != nil {
			br = registry()
		}
		var svc qrdbsecret.CredentialRetriever
		if system != nil {
			svc = system()
		}
		if svc == nil {
			return nil, qrdbsecret.ErrNilSystemCredentialService
		}
		return qrdbsecret.NewTenantScopedCredentialRetrieve(br, svc, credentialTenant, slog.Default())(ctx, name)
	}
}
