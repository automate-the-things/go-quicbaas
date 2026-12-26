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

package quicbaas

import (
	dane "github.com/jeremyhahn/go-xkms/sdk/go/dane"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/profile"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc/workerimage"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// =============================================================================
// Server Type Aliases
// =============================================================================

// Server is the QuicBaaS server that orchestrates all components including
// storage, Raft consensus, API servers, KMS, secrets, and more. Use NewServer
// to create an instance and call Start to begin serving.
//
// Lifecycle: every Server that was constructed must be shut down, including
// one whose Start returned an error — Start leaves its partial work standing
// (see Server.Start), and only Shutdown releases it.
type Server = server.Server

// QuicBaaSService is the unified service facade providing all database operations.
// Returned by Server.Service() for direct in-process access to the database.
type QuicBaaSService = service.QuicBaaS

// ServerOption configures optional behavior on the Server during construction.
// Use WithCA and WithTLSCertificate to inject external components.
type ServerOption = server.ServerOption

// DANEPublisher publishes DANE TLSA records to a DNS provider. xkms defines
// this interface but provides NO DNS implementation: the embedding application
// supplies one and registers it via WithDANEPublisher. It is re-exported here
// so consumers can implement the publisher without importing go-xkms directly.
type DANEPublisher = dane.DANEPublisher

// =============================================================================
// Configuration Type Aliases
// =============================================================================

// ServerFullConfig is the complete QuicBaaS configuration. It is named
// ServerFullConfig to avoid conflict with the numerous request/response
// Config types already exported in this package.
type ServerFullConfig = config.Config

// ServerNodeConfig contains HTTP/gRPC/MCP server listener configuration.
type ServerNodeConfig = config.ServerConfig

// ServerGRPCConfig contains gRPC server configuration.
type ServerGRPCConfig = config.ServerGRPCConfig

// ServerRESTConfig contains REST/HTTP server configuration.
type ServerRESTConfig = config.ServerRESTConfig

// ServerMCPConfig contains MCP (Model Context Protocol) server configuration.
type ServerMCPConfig = config.ServerMCPConfig

// ServerUnixConfig contains Unix domain socket server configuration.
type ServerUnixConfig = config.ServerUnixConfig

// DevClusterConfig configures local multi-node development clusters.
type DevClusterConfig = config.DevClusterConfig

// DevClusterPorts defines base ports for DevCluster auto-increment.
type DevClusterPorts = config.DevClusterPorts

// RaftConfig contains QuicRaft cluster configuration.
type RaftConfig = config.RaftConfig

// StorageConfig contains storage engine configuration.
type StorageConfig = config.StorageConfig

// SecurityConfig contains security and encryption settings.
type SecurityConfig = config.SecurityConfig

// AuthConfig contains authentication configuration.
type AuthConfig = config.AuthConfig

// AuthorizationConfig contains authorization provider configuration.
type AuthorizationConfig = config.AuthorizationConfig

// RBACAuthzConfig contains RBAC-specific authorization settings.
type RBACAuthzConfig = config.RBACAuthzConfig

// ABACAuthzConfig contains ABAC-specific authorization settings.
type ABACAuthzConfig = config.ABACAuthzConfig

// AuthzAuditConfig contains authorization audit logging settings.
type AuthzAuditConfig = config.AuthzAuditConfig

// LoggingConfig contains logging configuration.
type LoggingConfig = config.LoggingConfig

// DiscoveryConfig contains service discovery configuration.
type DiscoveryConfig = config.DiscoveryConfig

// MulticastDiscoveryConfig configures UDP multicast peer discovery.
type MulticastDiscoveryConfig = config.MulticastDiscoveryConfig

// MetricsConfig contains metrics and observability configuration.
type MetricsConfig = config.MetricsConfig

// BackupConfig contains backup and restore configuration.
type BackupConfig = config.BackupConfig

// ObjectStorageConfig defines named storage backends referenced by components.
type ObjectStorageConfig = config.ObjectStorageConfig

// StorageBackendConfig defines configuration for a single storage backend.
type StorageBackendConfig = config.StorageBackendConfig

// EnhancedCacheConfig provides entity-level cache configuration support.
type EnhancedCacheConfig = config.EnhancedCacheConfig

// EntityCacheConfig defines cache configuration for a specific entity type.
type EntityCacheConfig = config.EntityCacheConfig

// SchedulerConfig contains job scheduler configuration.
type SchedulerConfig = config.SchedulerConfig

// MessagingConfig contains messaging and watch bridge configuration.
type MessagingConfig = config.MessagingConfig

// WatchBridgeConfig contains watch bridge specific configuration.
type WatchBridgeConfig = config.WatchBridgeConfig

// WatchBridgeMappingConfig defines a single key prefix to channel mapping.
type WatchBridgeMappingConfig = config.WatchBridgeMappingConfig

// KMSConfig contains all KMS-related configuration.
type KMSConfig = config.KMSConfig

// KMSBackendType is an alias for go-xkms's BackendType used in KMS configuration.
type KMSBackendType = config.BackendType

// KMSAVRConfig configures the trusted-firmware device backend (KMSBackendAVR): its serial port, baud rate, key common name and request timeout. It is KMSConfig.AVR.
type KMSAVRConfig = config.AVRBackendConfig

// AVRPortOpener opens a trusted-firmware device's serial port at a baud rate.
// The SDK links no device transport: an embedding application that configures
// KMSBackendAVR supplies its own and composes it with SetAVRPortOpener.
type AVRPortOpener = server.AVRPortOpener

// SetAVRPortOpener composes the serial transport of the KMSBackendAVR device
// backend. Call it before NewServer's Start resolves the KMS backend; without
// it an avr backend is refused with a BackendConstructError.
var SetAVRPortOpener = server.SetAVRPortOpener

// SecretsConfig contains configuration for the secrets engine.
type SecretsConfig = config.SecretsConfig

// VectorConfig contains complete Vector Database configuration.
type VectorConfig = config.VectorConfig

// HNSWConfig configures the HNSW index parameters.
type HNSWConfig = config.HNSWConfig

// OllamaConfig holds Ollama integration configuration.
type OllamaConfig = config.OllamaConfig

// RAGConfig holds RAG system configuration.
type RAGConfig = config.RAGConfig

// PartitionsConfig maps partition names to their configurations.
type PartitionsConfig = config.PartitionsConfig

// PartitionConfig defines a storage partition with its own data directory.
type PartitionConfig = config.PartitionConfig

// MCPAuthorizationConfig contains MCP authorization settings.
type MCPAuthorizationConfig = config.MCPAuthorizationConfig

// MCPDynamicRegistrationConfig contains DCR settings.
type MCPDynamicRegistrationConfig = config.MCPDynamicRegistrationConfig

// ConfigLoader handles configuration loading from multiple sources.
type ConfigLoader = config.Loader

// =============================================================================
// Server Constructor
// =============================================================================

// NewServer creates a new QuicBaaS server instance from the provided configuration.
// After creation, call Start() to initialize and run all server components.
//
// A FAILED Start must still be shut down. Start does not unwind: it returns
// at the first component that fails and leaves everything started before it
// running — an embedded qrdb node, an open audit log, background pollers and
// cleanup goroutines. Shutdown is safe on a server that never started, on one
// that started fully, and on one that stopped anywhere in between, so the
// deferred Shutdown belongs BEFORE the error check, not after it. See
// Server.Start for the full contract.
//
// Example (embedded mode):
//
//	cfg := quicbaas.EmbeddedServerConfig()
//	cfg.Storage.Backend = "memory"
//	cfg.Server.Mode = "standalone"
//
//	srv, err := quicbaas.NewServer(cfg)
//	if err != nil {
//	    log.Fatal(err)
//	}
//	// Registered before Start, so it also releases a PARTIAL start.
//	defer srv.Shutdown(context.Background())
//
//	if err := srv.Start(); err != nil {
//	    return err // Shutdown above releases whatever Start did bring up
//	}
//
//	svc := srv.Service() // Direct in-process database access
var NewServer = server.NewServer

// WithCA returns a ServerOption that injects an external Certificate Authority.
// When provided, the server skips its internal CA bootstrap and uses the given
// CA for TLS certificate operations.
var WithCA = server.WithCA

// WithSPIFFETrustDomain returns a ServerOption that sets the node's SPIFFE
// trust domain, overriding iam.spiffe_trust_domain. NewServer validates the
// name with go-xkms's SPIFFE rules (errors.Is matches the sdk/go/xkms/spiffe
// ErrTrustDomain* sentinels) and leaves the caller's config unmodified;
// Server.SPIFFETrustDomain reports the name in effect.
var WithSPIFFETrustDomain = server.WithSPIFFETrustDomain

// WithTLSCertificate returns a ServerOption that provides a pre-issued TLS
// certificate, skipping certificate issuance from the CA.
var WithTLSCertificate = server.WithTLSCertificate

// WithDANEPublisher returns a ServerOption that registers the
// application-supplied DANE TLSA publisher used by Security().Trust().PublishDANE.
// xkms derives the TLSA records server-side via dane.BuildRecords before calling
// the publisher; the publisher only writes the records to its DNS provider.
// Until a publisher is registered, PublishDANE returns a typed not-configured
// error across every transport.
var WithDANEPublisher = server.WithDANEPublisher

// WithContainerAttestor returns a ServerOption that registers the
// application-supplied container attestor behind
// Security().Attestation().AttestContainer. QuicBaaS implements image digest
// pinning, host TPM quote and measured launch itself and can fill this seam
// with them via service.NewRuntimeContainerAttestor; fleet automation —
// device registry, scheduled re-attestation, quarantine on drift — belongs to
// the embedding application, which registers its own attestor here.
// Until an attestor is registered, AttestContainer returns a typed
// not-configured error across every transport.
var WithContainerAttestor = server.WithContainerAttestor

// WithMeasuredLaunch returns a ServerOption that fills the container
// attestor seam with QuicBaaS's measured-launch runtime, extending through
// the host's HostTPM under default deny (signature, provenance and the
// signed cluster manifest, or an audited allow-unsigned grant). It and
// WithContainerAttestor are exclusive.
var WithMeasuredLaunch = server.WithMeasuredLaunch

// Profile is an engine profile: a bundle of task sources, validators, job
// runners, hooks and prompts that gives the orchestration engine one kind of
// work.
type Profile = profile.Profile

// ProfileHost is the engine as a Profile sees it.
type ProfileHost = profile.Host

// ProfileRegistrations is what a Profile adds to the engine's registries.
type ProfileRegistrations = profile.Registrations

// ProfileNotComposedError refuses the start of a server on a store that
// records an engine profile it was not composed with.
type ProfileNotComposedError = profile.ProfileNotComposedError

// WithProfile returns a ServerOption that composes an engine profile. A
// server refuses to start on a store that records a profile it was not
// composed with, so compose a profile that is turned off too.
var WithProfile = server.WithProfile

// FactoryProvenance configures the software factory's provenance
// publishing: the publisher, the factory's image-signing key and chain, and
// its SLSA builder ID.
type FactoryProvenance = workerimage.Provenance

// WithFactoryProvenance returns a ServerOption that makes the worker-image
// refresher sign and publish the factory's provenance of every image it
// pushes, as a DSSE referrer of the pushed digest: the provenance a
// measured launch requires. It needs a worker-image registry.
var WithFactoryProvenance = server.WithFactoryProvenance

// WithAttestationTrustAnchors returns a ServerOption that sets the root
// certificates every Security().Attestation() verification is anchored
// against. Callers may still supply additional per-request anchors in the
// verify options; these are the deployment-wide defaults.
var WithAttestationTrustAnchors = server.WithAttestationTrustAnchors

// WithAttestationVerifier registers the attestation Verifier (endorsement
// and reference-values CRUD and quote appraisal) the Verifier verbs of
// Security().Attestation() delegate to on every transport. The go-xkms
// Verifier is supplied through it; when none is registered, or v is nil,
// the in-tree appraisal answers.
var WithAttestationVerifier = server.WithAttestationVerifier

// =============================================================================
// Configuration Factory Functions
// =============================================================================

// EmbeddedServerConfig returns a configuration optimized for embedded mode usage.
// All network listeners are disabled; access the database directly via Server.Service().
var EmbeddedServerConfig = config.EmbeddedConfig

// DefaultServerConfig returns the default configuration with all features enabled.
var DefaultServerConfig = config.DefaultConfig

// DevelopmentServerConfig returns a development-friendly configuration with
// relaxed security settings and debug logging.
var DevelopmentServerConfig = config.DevelopmentConfig

// ProductionServerConfig returns a production-ready configuration using cluster
// mode for distributed Raft consensus with PebbleDB storage.
var ProductionServerConfig = config.ProductionConfig

// TestServerConfig returns a configuration suitable for testing with in-memory
// storage, random ports, and minimal resource usage.
var TestServerConfig = config.TestConfig

// NewConfigLoader creates a new configuration loader that supports loading
// from files, environment variables, and CLI flags.
var NewConfigLoader = config.NewLoader

// LoadConfigFromFile is a convenience function to load configuration from a specific file.
var LoadConfigFromFile = config.LoadFromFile

// LoadConfigFromEnv loads configuration from environment variables only,
// using defaults as a base.
var LoadConfigFromEnv = config.LoadFromEnv

// DefaultKMSConfig returns the default KMS configuration with all sub-configs
// (Cache, Safety, Defaults, Raft, Software, TPM2, PKCS11, etc.)
// properly initialized.
var DefaultKMSConfig = config.DefaultKMSConfig

// =============================================================================
// KMS Backend Type Variables
// =============================================================================
//
// Note: Server mode constants (ServerModeStandalone, ServerModeCluster,
// ServerModeDevCluster) and storage backend constants (StorageBackendMemory,
// StorageBackendFile, StorageBackendPebble) are declared in constants.go.

var (
	// KMSBackendSoftware uses go-xkms's software backend with KVStore persistence.
	KMSBackendSoftware = config.BackendTypeSoftware

	// KMSBackendPKCS11 uses PKCS#11 (HSM) for key management.
	KMSBackendPKCS11 = config.BackendTypePKCS11

	// KMSBackendTPM2 uses TPM 2.0 hardware for key protection.
	KMSBackendTPM2 = config.BackendTypeTPM2

	// KMSBackendAWSKMS uses AWS Key Management Service.
	KMSBackendAWSKMS = config.BackendTypeAWSKMS

	// KMSBackendGCPKMS uses Google Cloud KMS.
	KMSBackendGCPKMS = config.BackendTypeGCPKMS

	// KMSBackendAzureKV uses Azure Key Vault.
	KMSBackendAzureKV = config.BackendTypeAzureKV

	// KMSBackendVault uses HashiCorp Vault.
	KMSBackendVault = config.BackendTypeVault

	// KMSBackendAVR uses a trusted-firmware device (go-xkms's AVR backend) on its
	// serial port. quicbaasd composes the serial transport; the SDK links none.
	KMSBackendAVR = config.BackendTypeAVR
)
