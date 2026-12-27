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

// Package secret re-exports go-qrdb's config-time secret-reference resolution
// SPI so platform consumers (go-trusted-platform) reach these through the
// quicbaas SDK rather than importing go-qrdb directly — the Layer-5 "quicbaas
// SDK only" boundary. Every symbol below is a type alias / value forwarder, so
// they are the SAME types go-qrdb defines; a value produced by qrdb's resolver
// registry is assignable to these names and vice versa with no conversion.
//
// Keeping these in a subpackage (rather than flattened into the root quicbaas
// SDK package) preserves their natural names without risking collisions with
// other subsystems in the root namespace.
package secret

import qrdbsecret "github.com/jeremyhahn/go-qrdb/sdk/go/secret"

// Resolver and value types.
type (
	// ResolverRegistry dispatches secret resolution to the first registered
	// resolver that recognizes a URI scheme. (Aliases qrdb's ResolverRegistry.)
	ResolverRegistry = qrdbsecret.ResolverRegistry
	// SecretResolver resolves a single secret URI to a SecretValue.
	SecretResolver = qrdbsecret.SecretResolver
	// SecretValue holds resolved plaintext plus resolution metadata; call Clear().
	SecretValue = qrdbsecret.SecretValue
	// ConfigProcessor walks a config struct and resolves credential:// URIs in place.
	ConfigProcessor = qrdbsecret.ConfigProcessor
	// ProcessResult reports what a ConfigProcessor resolved.
	ProcessResult = qrdbsecret.ProcessResult
	// ProcessorOption configures a ConfigProcessor.
	ProcessorOption = qrdbsecret.ProcessorOption
	// ResolvedStrategy identifies how a secret value was resolved.
	ResolvedStrategy = qrdbsecret.ResolvedStrategy
	// CredentialRetrieveFunc retrieves a credential by reference.
	CredentialRetrieveFunc = qrdbsecret.CredentialRetrieveFunc
	// CredentialRetriever retrieves credentials backing a credential:// resolver.
	CredentialRetriever = qrdbsecret.CredentialRetriever
)

// Constructors.
var (
	NewResolverRegistry               = qrdbsecret.NewResolverRegistry
	NewCredentialResolver             = qrdbsecret.NewCredentialResolver
	NewSecretValue                    = qrdbsecret.NewSecretValue
	NewConfigProcessor                = qrdbsecret.NewConfigProcessor
	WithFailClosed                    = qrdbsecret.WithFailClosed
	CredentialResolverFromServicer    = qrdbsecret.CredentialResolverFromServicer
	NewTenantScopedCredentialRetrieve = qrdbsecret.NewTenantScopedCredentialRetrieve
)

// Resolved-strategy constants.
const (
	StrategyLiteral    = qrdbsecret.StrategyLiteral
	StrategyCredential = qrdbsecret.StrategyCredential
	StrategyLocalKMS   = qrdbsecret.StrategyLocalKMS
	StrategyRemoteKMS  = qrdbsecret.StrategyRemoteKMS
	StrategyAutoGen    = qrdbsecret.StrategyAutoGen
)

// Secret error types and sentinels.
type (
	InvalidSecretURIError = qrdbsecret.InvalidSecretURIError
	SecretNotFoundError   = qrdbsecret.SecretNotFoundError
	ResolutionFailedError = qrdbsecret.ResolutionFailedError
	ProcessorInputError   = qrdbsecret.ProcessorInputError
)

var (
	ErrNilContext          = qrdbsecret.ErrNilContext
	ErrUnresolvedSecretURI = qrdbsecret.ErrUnresolvedSecretURI
)
