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

package config

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	xkmsresolver "github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/trust/resolver"
)

// validStorageBackends contains the set of valid storage backend types.
// NOTE: "raft" is NOT a valid backend. Use server.mode=cluster for Raft consensus.
var validStorageBackends = map[string]bool{
	StorageBackendMemory: true,
	StorageBackendFile:   true,
	StorageBackendPebble: true,
}

// validServerModes contains the set of valid server mode types.
var validServerModes = map[string]bool{
	ServerModeStandalone: true,
	ServerModeCluster:    true,
	ServerModeDevCluster: true,
	"":                   true, // Empty defaults to standalone
}

// ValidationError represents a configuration validation error.
type ValidationError struct {
	Field   string
	Message string

	// Cause is the typed error this validation failure came from, when there
	// is one. It lets a caller tell failures apart with errors.As instead of
	// matching on Message.
	Cause error
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	return fmt.Sprintf("validation error for field '%s': %s", e.Field, e.Message)
}

// Unwrap exposes Cause to errors.Is and errors.As.
func (e *ValidationError) Unwrap() error {
	return e.Cause
}

// ValidationErrors represents multiple validation errors.
type ValidationErrors []ValidationError

// Error implements the error interface.
func (e ValidationErrors) Error() string {
	if len(e) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("configuration validation failed with %d error(s):\n", len(e)))
	for i, err := range e {
		sb.WriteString(fmt.Sprintf("  %d. %s\n", i+1, err.Error()))
	}
	return sb.String()
}

// Unwrap exposes each aggregated failure to errors.Is and errors.As, so a
// typed cause recorded by a section validator (for example
// *fips.AEADNotApprovedError) stays reachable from the top-level Validate
// result instead of surviving only as message text.
func (e ValidationErrors) Unwrap() []error {
	if len(e) == 0 {
		return nil
	}
	errs := make([]error, len(e))
	for i := range e {
		errs[i] = &e[i]
	}
	return errs
}

// Validator validates configuration.
type Validator struct {
	errors ValidationErrors
}

// NewValidator creates a new configuration validator.
func NewValidator() *Validator {
	return &Validator{
		errors: make(ValidationErrors, 0),
	}
}

// Errors returns the accumulated validation errors, or nil when none were
// recorded. It lets callers run an individual section validator (e.g.
// validateAuth) and inspect the result without driving the full Validate pass.
func (v *Validator) Errors() error {
	if len(v.errors) > 0 {
		return v.errors
	}
	return nil
}

// Validate validates the entire configuration.
func (v *Validator) Validate(cfg *Config) error {
	if cfg == nil {
		return api.NewNilConfigError("config.Validator.Validate")
	}

	// Each call reports the configuration it is given: errors recorded by
	// an earlier call on this validator are dropped, so they neither reach
	// this result nor stop the sections below from being checked.
	v.errors = make(ValidationErrors, 0)

	// The bootstrap block is checked first, and a refusal returns before
	// any other section: validateStorage creates directories and probes
	// them with a write, and a node refusing its seed writes nothing
	// (docs/SPEC.md, bootstrap.seed). The return rests on this call's
	// bootstrap check alone.
	before := len(v.errors)
	v.validateBootstrap(cfg.Bootstrap)
	if len(v.errors) > before {
		return v.errors
	}

	// Validate each section
	v.validateServer(&cfg.Server)
	v.validateStorage(&cfg.Storage)
	v.validateRaft(&cfg.Raft, &cfg.Server)
	v.validateSecurity(&cfg.Security)
	v.validateAuthzPosture(&cfg.Security, &cfg.Server)
	v.validateNetworkServingTLS(&cfg.Server, &cfg.Security)
	v.validateAuth(&cfg.Auth)
	v.validateLogging(&cfg.Logging)
	v.validateKMS(&cfg.KMS)
	v.validateCA(&cfg.CA)
	v.validateCrypto(&cfg.Crypto)
	v.validateOrchestration(&cfg.Orchestration)
	v.validateSDLC(&cfg.SDLC)
	v.validateTrust(cfg.Trust)
	v.validateIAM(&cfg.IAM)
	v.validateAddressBindings(cfg)
	v.validateWebAuthnRPIDSource(cfg)

	// Return errors if any
	if len(v.errors) > 0 {
		return v.errors
	}

	return nil
}

// validateServer validates server configuration.
func (v *Validator) validateServer(cfg *ServerConfig) {
	// Validate mode
	if !validServerModes[cfg.Mode] {
		v.addError("server.mode", fmt.Sprintf("invalid server mode: %s (valid: standalone, cluster, devcluster)", cfg.Mode))
	}

	if cfg.Host == "" {
		v.addError("server.host", "host cannot be empty")
	}

	// An entry that is not an IP would never reach the server certificate.
	for _, entry := range cfg.AdditionalSANIPs {
		if net.ParseIP(entry) == nil {
			v.addError("server.additional_san_ips", fmt.Sprintf("invalid IP address: %q", entry))
		}
	}

	// Validate REST configuration
	if cfg.REST.Enabled {
		if cfg.REST.Port < 1 || cfg.REST.Port > 65535 {
			v.addError("server.rest.port", fmt.Sprintf("REST port must be between 1 and 65535, got %d", cfg.REST.Port))
		}
		// -1 is the one documented opt-out; any other negative value is a
		// typo whose meaning the operator did not state.
		if cfg.REST.RateLimit < -1 {
			v.addError("server.rest.rate_limit", fmt.Sprintf("REST rate limit must be -1 (disabled), 0 (default) or positive, got %d", cfg.REST.RateLimit))
		}
	}

	// Validate gRPC configuration
	if cfg.GRPC.Enabled {
		if cfg.GRPC.Port < 1 || cfg.GRPC.Port > 65535 {
			v.addError("server.grpc.port", fmt.Sprintf("gRPC port must be between 1 and 65535, got %d", cfg.GRPC.Port))
		}
	}

	// Validate MCP configuration
	if cfg.MCP.Enabled {
		if cfg.MCP.Port < 1 || cfg.MCP.Port > 65535 {
			v.addError("server.mcp.port", fmt.Sprintf("MCP port must be between 1 and 65535, got %d", cfg.MCP.Port))
		}
	}

	// The embedded qrdb node binds every listener on one host, so the
	// enabled protocols' bind_address overrides must agree.
	if _, key, ok := cfg.NodeListenHost(); !ok {
		v.addError(key, "the REST, gRPC and MCP listeners share one bind host on the embedded qrdb node; set the same bind_address on every enabled protocol")
	}

	// Validate port conflicts when both REST and gRPC are enabled
	if cfg.REST.Enabled && cfg.GRPC.Enabled && cfg.REST.Port == cfg.GRPC.Port {
		v.addError("server.grpc.port", "gRPC port must be different from REST port")
	}

	if cfg.ReadTimeout <= 0 {
		v.addError("server.read_timeout", "read timeout must be positive")
	}

	if cfg.WriteTimeout <= 0 {
		v.addError("server.write_timeout", "write timeout must be positive")
	}

	if cfg.IdleTimeout <= 0 {
		v.addError("server.idle_timeout", "idle timeout must be positive")
	}

	if cfg.ShutdownTimeout <= 0 {
		v.addError("server.shutdown_timeout", "shutdown timeout must be positive")
	}

	if cfg.MaxConnections < 1 {
		v.addError("server.max_connections", "max connections must be at least 1")
	}
}

// validateAuth validates authentication configuration. OIDC token TTLs are
// additive and backward-compatible: zero means "use the default" and is not an
// error. When an explicit access-token TTL is set it must stay within the
// short-lived [DefaultOIDCAccessTokenTTLMin, DefaultOIDCAccessTokenTTLMax]
// replay window. Refresh/ID/auth-code TTLs, when set, must be positive.
func (v *Validator) validateAuth(cfg *AuthConfig) {
	if cfg.AccessTokenTTL != 0 {
		if cfg.AccessTokenTTL < DefaultOIDCAccessTokenTTLMin || cfg.AccessTokenTTL > DefaultOIDCAccessTokenTTLMax {
			v.addError("auth.access_token_ttl", fmt.Sprintf(
				"access token TTL must be between %s and %s, got %s",
				DefaultOIDCAccessTokenTTLMin, DefaultOIDCAccessTokenTTLMax, cfg.AccessTokenTTL))
		}
	}
	if cfg.RefreshTokenTTL < 0 {
		v.addError("auth.refresh_token_ttl", "refresh token TTL must not be negative")
	}
	if cfg.IDTokenTTL < 0 {
		v.addError("auth.id_token_ttl", "ID token TTL must not be negative")
	}
	if cfg.AuthCodeTTL < 0 {
		v.addError("auth.auth_code_ttl", "auth code TTL must not be negative")
	}
}

// validateRaft validates Raft configuration.
// It takes server config to conditionally validate based on server mode.
func (v *Validator) validateRaft(cfg *RaftConfig, serverCfg *ServerConfig) {
	mode := serverCfg.Mode
	if mode == "" {
		mode = ServerModeStandalone
	}

	// When server mode is cluster or devcluster, Raft configuration is required
	if IsClusterLikeMode(mode) {
		if cfg.NodeID == 0 {
			v.addError("raft.node_id", "node ID must be greater than 0 when server.mode is 'cluster' or 'devcluster'")
		}
		if cfg.RaftAddress == "" {
			v.addError("raft.raft_address", "Raft address cannot be empty when server.mode is 'cluster' or 'devcluster'")
		}
	}

	// Skip remaining validation if standalone mode and no Raft values are set
	if mode == ServerModeStandalone && cfg.NodeID == 0 {
		return
	}

	// Full raft validation when raft is being used
	if cfg.NodeID == 0 {
		v.addError("raft.node_id", "node ID must be greater than 0")
	}

	if cfg.ElectionRTT < 1 {
		v.addError("raft.election_rtt", "election RTT must be at least 1")
	}

	if cfg.HeartbeatRTT < 1 {
		v.addError("raft.heartbeat_rtt", "heartbeat RTT must be at least 1")
	}

	if cfg.ElectionRTT <= cfg.HeartbeatRTT {
		v.addError("raft.election_rtt", "election RTT must be greater than heartbeat RTT")
	}

	if cfg.SnapshotEntries < 1 {
		v.addError("raft.snapshot_entries", "snapshot entries must be at least 1")
	}

	if cfg.CompactionOverhead < 1 {
		v.addError("raft.compaction_overhead", "compaction overhead must be at least 1")
	}

	if cfg.RequestTimeout <= 0 {
		v.addError("raft.request_timeout", "request timeout must be positive")
	}

	if cfg.RTTMillisecond < 1 {
		v.addError("raft.rtt_millisecond", "RTT millisecond must be at least 1")
	}

	if cfg.RaftAddress == "" {
		v.addError("raft.raft_address", "Raft address cannot be empty")
	}

	if _, err := cfg.ListenAddr(); err != nil {
		// Keep the typed cause so a caller can tell an unset or wildcard
		// advertised host (*RaftAdvertisedHostError) apart with errors.As.
		v.errors = append(v.errors, ValidationError{
			Field:   "raft.listen_address",
			Message: err.Error(),
			Cause:   err,
		})
	}

	if cfg.MaxInMemLogSize < 1024*1024 { // At least 1MB
		v.addError("raft.max_in_mem_log_size", "max in-memory log size must be at least 1MB")
	}

	if cfg.MaxSendQueueSize < 1 {
		v.addError("raft.max_send_queue_size", "max send queue size must be at least 1")
	}

	if cfg.MaxReceiveQueueSize < 1 {
		v.addError("raft.max_receive_queue_size", "max receive queue size must be at least 1")
	}
}

// validateStorage validates storage configuration.
func (v *Validator) validateStorage(cfg *StorageConfig) {
	// Validate storage backend
	switch {
	case cfg.Backend == "":
		v.addError("storage.backend", "storage backend cannot be empty")
	case cfg.Backend == "raft":
		// Special error message for legacy "raft" backend usage
		v.addError("storage.backend", "storage backend 'raft' is no longer valid; use server.mode='cluster' or 'devcluster' for Raft consensus with any storage backend (memory, file, pebble)")
	case !validStorageBackends[cfg.Backend]:
		v.addError("storage.backend", fmt.Sprintf("invalid storage backend: %s (valid: memory, file, pebble)", cfg.Backend))
	}

	// Skip directory validation for memory backend
	if cfg.Backend == StorageBackendMemory {
		return
	}

	if cfg.DataDir == "" {
		v.addError("storage.data_dir", "data directory cannot be empty")
	} else {
		// Check if data directory is writable (create if doesn't exist)
		if err := v.ensureDirectoryWritable(cfg.DataDir); err != nil {
			v.addError("storage.data_dir", fmt.Sprintf("data directory error: %v", err))
		}
	}

	if cfg.WALDir == "" {
		v.addError("storage.wal_dir", "WAL directory cannot be empty")
	} else {
		// Check if WAL directory is writable (create if doesn't exist)
		if err := v.ensureDirectoryWritable(cfg.WALDir); err != nil {
			v.addError("storage.wal_dir", fmt.Sprintf("WAL directory error: %v", err))
		}
	}

	if cfg.CacheSize < 1024*1024 { // At least 1MB
		v.addError("storage.cache_size", "cache size must be at least 1MB")
	}

	if cfg.MaxOpenFiles < 10 {
		v.addError("storage.max_open_files", "max open files must be at least 10")
	}

	if cfg.MaxConcurrentReads < 1 {
		v.addError("storage.max_concurrent_reads", "max concurrent reads must be at least 1")
	}

	if cfg.MaxConcurrentWrites < 1 {
		v.addError("storage.max_concurrent_writes", "max concurrent writes must be at least 1")
	}

	if cfg.BytesPerSync < 0 {
		v.addError("storage.bytes_per_sync", "bytes per sync cannot be negative")
	}

	if cfg.MemTableSize < 1024*1024 { // At least 1MB
		v.addError("storage.mem_table_size", "MemTable size must be at least 1MB")
	}

	if cfg.MemTableStopWrites < 1 {
		v.addError("storage.mem_table_stop_writes", "MemTable stop writes must be at least 1")
	}

	if cfg.L0CompactionThreshold < 1 {
		v.addError("storage.l0_compaction_threshold", "L0 compaction threshold must be at least 1")
	}

	if cfg.L0StopWritesThreshold < 1 {
		v.addError("storage.l0_stop_writes_threshold", "L0 stop writes threshold must be at least 1")
	}

	if cfg.L0StopWritesThreshold <= cfg.L0CompactionThreshold {
		v.addError("storage.l0_stop_writes_threshold", "L0 stop writes threshold must be greater than L0 compaction threshold")
	}

	if cfg.BlockSize < 1024 { // At least 1KB
		v.addError("storage.block_size", "block size must be at least 1KB")
	}

	if cfg.TargetFileSize < 1024*1024 { // At least 1MB
		v.addError("storage.target_file_size", "target file size must be at least 1MB")
	}

	validCompressionTypes := map[string]bool{
		"none":   true,
		"snappy": true,
		"zstd":   true,
	}
	if !validCompressionTypes[cfg.CompressionType] {
		v.addError("storage.compression_type", fmt.Sprintf("invalid compression type: %s (valid: none, snappy, zstd)", cfg.CompressionType))
	}
}

// validateSecurity validates security configuration.
func (v *Validator) validateSecurity(cfg *SecurityConfig) {
	// TLS validation. Empty cert/key paths are valid: the server lifecycle
	// auto-provisions a per-node xkms CA and issues the server certificate at
	// boot when no operator-provided material is configured (see
	// pkg/server/lifecycle.go). Operator-provided paths must exist and must be
	// supplied as a complete cert+key pair.
	if cfg.TLSEnabled {
		if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
			v.addError("security.tls_cert_file", "TLS cert file and key file must be configured together (leave both empty to auto-provision via the built-in CA)")
		}

		if cfg.TLSCertFile != "" && !v.fileExists(cfg.TLSCertFile) {
			v.addError("security.tls_cert_file", fmt.Sprintf("TLS cert file does not exist: %s", cfg.TLSCertFile))
		}

		if cfg.TLSKeyFile != "" && !v.fileExists(cfg.TLSKeyFile) {
			v.addError("security.tls_key_file", fmt.Sprintf("TLS key file does not exist: %s", cfg.TLSKeyFile))
		}

		if cfg.TLSClientAuth && cfg.TLSCAFile == "" {
			v.addError("security.tls_ca_file", "TLS CA file is required when client auth is enabled")
		}

		// An auto-provisioned node (no operator cert/key) writes its CA chain
		// to TLSCAFile on every boot (pkg/server/lifecycle.go), so the file
		// need not exist yet. Operator-supplied material must be complete.
		autoProvisioned := cfg.TLSCertFile == "" && cfg.TLSKeyFile == ""
		if cfg.TLSCAFile != "" && !autoProvisioned && !v.fileExists(cfg.TLSCAFile) {
			v.addError("security.tls_ca_file", fmt.Sprintf("TLS CA file does not exist: %s", cfg.TLSCAFile))
		}
	}

	// FIPS mode validation
	if cfg.FIPSMode {
		// Check if FIPS mode is available (this is a runtime check)
		if !v.isFIPSAvailable() {
			v.addError("security.fips_mode", "FIPS mode is not available on this system")
		}
	}
}

// validateAuthzPosture enforces a fail-closed authorization posture for
// compliance regimes (FedRAMP/HIPAA/PCI/IL4-5): a server must never silently
// reach a fail-open state on a network-reachable surface. When the default-deny
// authorization gate is disabled (RequireAuthz == false) AND at least one
// network transport (REST, gRPC, MCP) is enabled, startup is REFUSED
// unless the operator has explicitly acknowledged insecure development mode via
// Security.InsecureDevMode. The Unix domain socket is an in-host transport and
// is intentionally excluded — it does not expose a network-reachable surface.
func (v *Validator) validateAuthzPosture(sec *SecurityConfig, server *ServerConfig) {
	if sec.RequireAuthz || sec.InsecureDevMode {
		return
	}

	enabled := make([]string, 0, 4)
	if server.REST.Enabled {
		enabled = append(enabled, "server.rest")
	}
	if server.GRPC.Enabled {
		enabled = append(enabled, "server.grpc")
	}
	if server.MCP.Enabled {
		enabled = append(enabled, "server.mcp")
	}

	if len(enabled) == 0 {
		return
	}

	v.addError("security.require_authz", fmt.Sprintf(
		"authorization is disabled (require_authz=false) while network transport(s) [%s] are enabled, "+
			"which would expose a fail-open surface on a network-reachable listener; "+
			"set security.require_authz=true for production, "+
			"or set security.insecure_dev_mode=true to explicitly acknowledge running without authorization for local development only",
		strings.Join(enabled, ", ")))
}

// validateNetworkServingTLS enforces that network serving requires security
// TLS. Network serving runs exclusively on the embedded qrdb node's unified
// multi-protocol server (see (*Config).NetworkServing): whenever
// server.rest.enabled, server.grpc.enabled, or server.mcp.enabled is true,
// the node's own listener for that protocol comes up on the configured
// port — and qrdb's transports are TLS-only, so enabling any of them without
// security TLS would compose a listener that can never serve a handshake.
// Per-protocol port range validation is already performed by validateServer;
// this check only adds the TLS requirement.
func (v *Validator) validateNetworkServingTLS(server *ServerConfig, sec *SecurityConfig) {
	if sec.TLSEnabled {
		return
	}

	enabled := make([]string, 0, 3)
	if server.REST.Enabled {
		enabled = append(enabled, "server.rest.enabled")
	}
	if server.GRPC.Enabled {
		enabled = append(enabled, "server.grpc.enabled")
	}
	if server.MCP.Enabled {
		enabled = append(enabled, "server.mcp.enabled")
	}
	if len(enabled) == 0 {
		return
	}

	v.addError("security.tls_enabled", fmt.Sprintf(
		"network serving requires TLS (security.tls_enabled=false) while [%s] are enabled; "+
			"the embedded qrdb node's unified server transports are TLS-only",
		strings.Join(enabled, ", ")))
}

// validateLogging validates logging configuration.
func (v *Validator) validateLogging(cfg *LoggingConfig) {
	validLevels := map[string]bool{
		"debug": true,
		"info":  true,
		"warn":  true,
		"error": true,
	}
	if !validLevels[cfg.Level] {
		v.addError("logging.level", fmt.Sprintf("invalid log level: %s (valid: debug, info, warn, error)", cfg.Level))
	}

	validFormats := map[string]bool{
		"json":    true,
		"text":    true,
		"console": true,
	}
	if !validFormats[cfg.Format] {
		v.addError("logging.format", fmt.Sprintf("invalid log format: %s (valid: json, text, console)", cfg.Format))
	}

	validOutputs := map[string]bool{
		"stdout": true,
		"file":   true,
	}
	if !validOutputs[cfg.Output] {
		v.addError("logging.output", fmt.Sprintf("invalid log output: %s (valid: stdout, file)", cfg.Output))
	}

	if cfg.Output == "file" && cfg.File == "" {
		v.addError("logging.file", "log file is required when output is set to 'file'")
	}
}

// validateKMS validates KMS configuration.
func (v *Validator) validateKMS(cfg *KMSConfig) {
	// Skip validation if KMS is disabled
	if !cfg.Enabled {
		return
	}

	// Use the KMSConfig's own Validate method which validates
	// backend type and backend-specific configuration
	if err := cfg.Validate(); err != nil {
		var validationErr *ValidationError
		if errors.As(err, &validationErr) {
			// Keep the whole error, Cause included, so the typed failure it
			// carries reaches the caller of Validate.
			v.errors = append(v.errors, *validationErr)
		} else {
			v.addError("kms", err.Error())
		}
	}
}

// validateTrust validates the optional trust resolver configuration. The section
// is not required; when nil the outbound connections use the OS trust store.
// The parameter is the concrete pointer (not an interface) so a nil *Config is
// caught by the guard instead of being boxed into a non-nil interface value.
func (v *Validator) validateTrust(cfg *xkmsresolver.Config) {
	if cfg == nil {
		return
	}
	if err := cfg.Validate(); err != nil {
		v.addError("trust", err.Error())
	}
}

// The refusals of a ca.tcg.trust_anchor_paths entry. Each is reachable with
// errors.Is from the error Validate returns.
var (
	// ErrTCGAnchorUnreadable: the anchor path is empty or cannot be read.
	ErrTCGAnchorUnreadable = errors.New("config: TCG EK trust anchor file cannot be read")
	// ErrTCGAnchorNoCertificate: the file holds no PEM certificate, a block
	// that is not a certificate, or a certificate that does not parse.
	ErrTCGAnchorNoCertificate = errors.New("config: TCG EK trust anchor file holds no valid certificate")
	// ErrTCGAnchorNotCA: a certificate in the file is not a CA certificate.
	ErrTCGAnchorNotCA = errors.New("config: TCG EK trust anchor is not a CA certificate")
	// ErrTCGAnchorIsPlatformRoot: a certificate in the file is the
	// go-quicbaas root, which is never an EK anchor (TCG EK Credential
	// Profile v2.6 §2.2: the EK issuer is not the root).
	ErrTCGAnchorIsPlatformRoot = errors.New("config: the go-quicbaas root CA is never a TCG EK trust anchor")
)

// validateCA checks the ca section. Each ca.tcg.trust_anchor_paths entry
// must name a readable PEM file of CA certificates, none of which is the
// go-quicbaas root: a self-issued certificate whose subject is the
// configured root subject (ca.root_common_name, ca.root_organization) or
// the default one. An empty list is accepted: with no anchors every EK
// chain check is refused downstream.
func (v *Validator) validateCA(cfg *CAConfig) {
	if cfg == nil {
		return
	}
	roots := caRootSubjects(cfg)
	for i, path := range cfg.TCG.TrustAnchorPaths {
		if err := checkTCGTrustAnchorFile(path, roots); err != nil {
			v.errors = append(v.errors, ValidationError{
				Field:   fmt.Sprintf("ca.tcg.trust_anchor_paths[%d]", i),
				Message: err.Error(),
				Cause:   err,
			})
		}
	}
}

// caRootSubject is the common name and organization of a go-quicbaas root.
// An empty organization is a root whose subject names none.
type caRootSubject struct {
	commonName   string
	organization string
}

// caRootSubjects returns the root subjects the server creates from cfg and
// the default root subject. An empty name takes the default. An empty
// organization takes the default on a standalone start, and is left out of
// the subject when a cluster's first node creates the root, so both forms
// are returned.
func caRootSubjects(cfg *CAConfig) []caRootSubject {
	def := DefaultCAConfig()
	configured := caRootSubject{commonName: cfg.RootCommonName, organization: cfg.RootOrganization}
	if configured.commonName == "" {
		configured.commonName = def.RootCommonName
	}
	if configured.organization == "" {
		configured.organization = def.RootOrganization
	}
	roots := []caRootSubject{
		configured,
		{commonName: def.RootCommonName, organization: def.RootOrganization},
	}
	if cfg.RootOrganization == "" {
		roots = append(roots, caRootSubject{commonName: configured.commonName})
	}
	return roots
}

// checkTCGTrustAnchorFile reads one anchor file and checks every PEM block
// in it. Any block that is not an acceptable anchor refuses the whole file.
func checkTCGTrustAnchorFile(path string, roots []caRootSubject) error {
	if path == "" {
		return fmt.Errorf("%w: the path is empty", ErrTCGAnchorUnreadable)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrTCGAnchorUnreadable, path, err)
	}
	count := 0
	for rest := data; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		count++
		if block.Type != "CERTIFICATE" {
			return fmt.Errorf("%w: %s: block %d is %q, not CERTIFICATE", ErrTCGAnchorNoCertificate, path, count, block.Type)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("%w: %s: block %d: %w", ErrTCGAnchorNoCertificate, path, count, err)
		}
		if isCARootSubject(cert, roots) {
			return fmt.Errorf("%w: %s: block %d is the self-issued root %q", ErrTCGAnchorIsPlatformRoot, path, count, cert.Subject.String())
		}
		if !cert.BasicConstraintsValid || !cert.IsCA {
			return fmt.Errorf("%w: %s: block %d (%q)", ErrTCGAnchorNotCA, path, count, cert.Subject.String())
		}
	}
	if count == 0 {
		return fmt.Errorf("%w: %s: no PEM block found", ErrTCGAnchorNoCertificate, path)
	}
	return nil
}

// isCARootSubject reports whether cert is self-issued (its subject is its
// issuer) and its subject is one of the go-quicbaas root subjects. The
// signature is not checked: a self-issued certificate with the root's
// subject is refused whether or not its signature verifies.
func isCARootSubject(cert *x509.Certificate, roots []caRootSubject) bool {
	if !bytes.Equal(cert.RawSubject, cert.RawIssuer) {
		return false
	}
	for _, r := range roots {
		if cert.Subject.CommonName != r.commonName {
			continue
		}
		if r.organization == "" && len(cert.Subject.Organization) == 0 {
			return true
		}
		if slices.Contains(cert.Subject.Organization, r.organization) {
			return true
		}
	}
	return false
}

// validateBootstrap checks the bootstrap block, so a node refuses to start
// with a seed that has no pinned public key or with a seed_trust that is
// not one. A well-formed seed is refused too (errSeedNotApplied): this
// build does not apply a seed at first boot yet, and starting without it
// would initialise a cluster that silently ignores the configured seed.
// The typed error stays reachable through errors.Is.
func (v *Validator) validateBootstrap(cfg BootstrapConfig) {
	if err := cfg.checkStartup(); err != nil {
		v.errors = append(v.errors, ValidationError{
			Field:   "bootstrap",
			Message: err.Error(),
			Cause:   err,
		})
	}
}

// validateIAM validates the IAM section. It is always run: the sub-sections it
// covers have no "enabled" flag to gate on, because the IAM surface is mounted
// whenever IAM is compiled in.
//
// The WebAuthn block is validated for shape only — an empty relying-party
// identity is the supported derive-from-issuer deployment, not an error. See
// IAMWebAuthnConfig.Validate for the required-versus-derived contract, and
// IAMWebAuthnConfig.ValidateResolved for the check applied to the value the
// relying party is actually built from.
func (v *Validator) validateIAM(cfg *IAMConfig) {
	if cfg == nil {
		return
	}
	v.addSectionError(cfg.WebAuthn.Validate(), "iam.webauthn")
	v.addSectionError(cfg.SelfServiceRegistration.Validate(), "iam.self_service_registration")
	v.addSectionError(cfg.DynamicClientRegistration.Validate(), "iam.dynamic_client_registration")
	if cfg.LoginRatePerMin < 0 {
		v.addError("iam.login_rate_per_min", "must not be negative; zero takes the module default")
	}
	v.addSectionError(cfg.GDPR.Validate(), "iam.gdpr")
}

// addSectionError records err from a section's own Validate method. A
// ConfigValidationError keeps the field it names; any other error is filed
// under the section's field.
func (v *Validator) addSectionError(err error, sectionField string) {
	if err == nil {
		return
	}
	var cve *ConfigValidationError
	if errors.As(err, &cve) {
		v.addError(cve.Field, cve.Message)
		return
	}
	v.addError(sectionField, err.Error())
}

// addError adds a validation error.
// validateCrypto validates the process-wide crypto backend policy. It is
// always run (the zero value is valid = software everywhere); an unknown
// backend type in any slot yields a typed validation error.
func (v *Validator) validateCrypto(cfg *CryptoConfig) {
	if err := cfg.Validate(); err != nil {
		var validationErr *ValidationError
		if errors.As(err, &validationErr) {
			v.addError(validationErr.Field, validationErr.Message)
		} else {
			v.addError("crypto", err.Error())
		}
	}
}

func (v *Validator) addError(field, message string) {
	v.errors = append(v.errors, ValidationError{
		Field:   field,
		Message: message,
	})
}

// fileExists checks if a file exists.
func (v *Validator) fileExists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// ensureDirectoryWritable checks if a directory exists and is writable
// If it doesn't exist, it attempts to create it.
func (v *Validator) ensureDirectoryWritable(path string) error {
	// Get absolute path
	absPath, err := filepath.Abs(path)
	if err != nil {
		return api.NewPathOperationError("config.Validator.ensureDirectoryWritable", "get absolute path", err)
	}

	// Check if directory exists
	info, err := os.Stat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			// Try to create directory with stricter permissions (0750)
			if err := os.MkdirAll(absPath, 0o750); err != nil {
				return api.NewPathOperationError("config.Validator.ensureDirectoryWritable", "create directory", err)
			}
			return nil
		}
		return api.NewPathOperationError("config.Validator.ensureDirectoryWritable", "stat directory", err)
	}

	// Check if it's actually a directory
	if !info.IsDir() {
		return api.NewNotADirectoryError("config.Validator.ensureDirectoryWritable")
	}

	// Check if writable by trying to create a temp file
	testFile := filepath.Join(absPath, ".write_test")
	f, err := os.Create(testFile)
	if err != nil {
		return api.NewDirectoryNotWritableError("config.Validator.ensureDirectoryWritable", err)
	}
	if err := f.Close(); err != nil {
		return api.NewDirectoryNotWritableError("config.Validator.ensureDirectoryWritable", err)
	}
	if err := os.Remove(testFile); err != nil {
		return api.NewPathOperationError("config.Validator.ensureDirectoryWritable", "remove write probe", err)
	}

	return nil
}

// validateOrchestration validates orchestration configuration. The only
// configurable nested policy at present is host_affinity.mode which must be
// either "soft" (warn-and-fallback) or "hard" (typed-error). Empty maps to
// "soft" for backward compatibility with existing deployments.
func (v *Validator) validateOrchestration(cfg *OrchestrationConfig) {
	if cfg == nil {
		return
	}
	switch cfg.HostAffinity.Mode {
	case "", HostAffinityModeSoft, HostAffinityModeHard:
		// valid
	default:
		v.addError("orchestration.host_affinity.mode",
			fmt.Sprintf("invalid mode: %q (valid: %q, %q)",
				cfg.HostAffinity.Mode, HostAffinityModeSoft, HostAffinityModeHard))
	}

	// The managed-workspace root and every extra-mount allowlist entry are
	// compared against container mount sources by absolute-path prefix, so a
	// relative entry could never match and would silently disable the policy
	// it was meant to configure. Reject them up front.
	if cfg.ProjectsRoot != "" && !filepath.IsAbs(cfg.ProjectsRoot) {
		v.addError("orchestration.projects_root",
			fmt.Sprintf("must be an absolute path: %q", cfg.ProjectsRoot))
	}
	// The sockets root is the parent of every per-session agent socket
	// directory and is compared against mount sources the same way, so a
	// relative entry could never match either.
	if cfg.SocketsRoot != "" && !filepath.IsAbs(cfg.SocketsRoot) {
		v.addError("orchestration.sockets_root",
			fmt.Sprintf("must be an absolute path: %q", cfg.SocketsRoot))
	}
	for i, root := range cfg.Sandbox.AllowedMountRoots {
		if root == "" || !filepath.IsAbs(root) {
			v.addError(fmt.Sprintf("orchestration.sandbox.allowed_mount_roots[%d]", i),
				fmt.Sprintf("must be an absolute path: %q", root))
		}
	}
	if dir := cfg.Sandbox.GoCacheDir; dir != "" && !filepath.IsAbs(dir) {
		v.addError("orchestration.sandbox.go_cache_dir",
			fmt.Sprintf("must be an absolute path: %q", dir))
	}

	// An unrecognized trust policy must fail the config rather than fall back
	// to the zero value: the fallback is the WEAKEST policy, so a typo in
	// "attested" would silently disable the integrity floor the operator
	// believed they had configured. Empty is the documented default.
	if cfg.TrustPolicy != "" && !slices.Contains(OrchestrationTrustPolicies, cfg.TrustPolicy) {
		v.addError("orchestration.trust_policy",
			fmt.Sprintf("invalid policy: %q (valid: %s)",
				cfg.TrustPolicy, strings.Join(OrchestrationTrustPolicies, ", ")))
	}

	// A negative lease TTL would make every holder stale on the read after
	// it took the lease; zero is the documented "take the default".
	if cfg.ReapLeaseTTL < 0 {
		v.addError("orchestration.reap_lease_ttl",
			fmt.Sprintf("must not be negative: %s", cfg.ReapLeaseTTL))
	}

	// A threshold on a state the detector does not watch would leave the
	// operator believing a state is bounded that is not. Negative values are
	// the documented off switch and are accepted.
	for state := range cfg.IdleThresholds {
		if !slices.Contains(OrchestrationWatchedJobStates, state) {
			v.addError("orchestration.idle_thresholds."+state,
				fmt.Sprintf("no job state is named %q (valid: %s)",
					state, strings.Join(OrchestrationWatchedJobStates, ", ")))
		}
	}

	v.validateAccountProviders(cfg.AccountProviders)
	v.validatePricing(cfg.Pricing)

	// The task-source poller's cadence. Zero means unset and takes the
	// default (EffectiveSweepInterval); a negative interval is a value
	// somebody wrote on purpose and got wrong, and is refused.
	if cfg.SweepInterval < 0 {
		v.addError("orchestration.sweep_interval", "must not be negative; zero takes the default")
	}

	// The deployment's worker-slot bound. Zero leaves the fleet axis
	// undeclared, which is the default; a negative count is a number somebody
	// wrote on purpose and got wrong, and a bound below zero cannot be
	// distinguished downstream from the undeclared case.
	if cfg.Fleet.MaxConcurrentJobs < 0 {
		v.addError("orchestration.fleet.max_concurrent_jobs",
			fmt.Sprintf("must not be negative: %d; zero leaves the fleet capacity undeclared",
				cfg.Fleet.MaxConcurrentJobs))
	}

	// The command allowlist is matched exactly, so an empty entry would
	// allow the empty command and hide a typo; the guard refuses it and so
	// does the config.
	for i, c := range cfg.VerificationCommands {
		if strings.TrimSpace(c) == "" {
			v.addError(fmt.Sprintf("orchestration.verification_commands[%d]", i),
				"must not be empty; an empty allowlist entry would allow the empty command")
		}
	}

	// Each shell allowlist entry becomes one permission rule in the worker
	// settings file. An empty entry would be a rule allowing every command,
	// and a line break would let one entry smuggle a second rule.
	for i, prefix := range cfg.AgentShellAllow {
		if strings.TrimSpace(prefix) == "" {
			v.addError(fmt.Sprintf("orchestration.agent_shell_allow[%d]", i),
				"must not be empty; an empty prefix would allow every shell command")
		} else if strings.ContainsAny(prefix, "\r\n") {
			v.addError(fmt.Sprintf("orchestration.agent_shell_allow[%d]", i),
				fmt.Sprintf("must not contain a line break: %q", prefix))
		}
	}

	// The agent configuration directory is put on a session's environment
	// verbatim, so a relative path would resolve against whatever the
	// session's working directory is — a different directory per session.
	if cfg.AgentConfigDir != "" && !filepath.IsAbs(cfg.AgentConfigDir) {
		v.addError("orchestration.agent_config_dir",
			fmt.Sprintf("must be an absolute path: %q", cfg.AgentConfigDir))
	}

	v.validateOrchestrationStageTimeouts(cfg.StageTimeouts)
}

// validateOrchestrationStageTimeouts refuses a per-moment bound a job cannot
// be held to.
//
// NEGATIVE IS REFUSED, ZERO IS NOT. Zero means the operator did not set this
// moment and takes the engine's defaults layer; a negative duration is a value
// somebody wrote on purpose and got wrong, and it would expire the moment
// before it began — every job failing at its first hook, reporting a timeout
// nobody configured.
func (v *Validator) validateOrchestrationStageTimeouts(cfg OrchestrationStageTimeouts) {
	bounds := map[string]time.Duration{
		"prepare":    cfg.Prepare,
		"reviewable": cfg.Reviewable,
		"complete":   cfg.Complete,
		"cleanup":    cfg.Cleanup,
		"blocked":    cfg.Blocked,
	}
	stages := make([]string, 0, len(bounds))
	for stage := range bounds {
		stages = append(stages, stage)
	}
	// Sorted so an operator with two bad bounds is told about them in the same
	// order every time; the validator accumulates rather than failing fast.
	sort.Strings(stages)
	for _, stage := range stages {
		if bounds[stage] < 0 {
			v.addError("orchestration.stage_timeouts."+stage,
				"must not be negative; a negative bound expires before the moment begins, and zero takes the default")
		}
	}
}

// isFIPSAvailable checks if FIPS mode is available on the host system.
// On Linux, it reads /proc/sys/crypto/fips_enabled to determine FIPS status.
// On non-Linux systems, FIPS is reported as unavailable.
func (v *Validator) isFIPSAvailable() bool {
	// Check for FIPS mode via procfs (Linux)
	if _, err := os.Stat("/proc/sys/crypto/fips_enabled"); err == nil {
		data, err := os.ReadFile("/proc/sys/crypto/fips_enabled")
		if err == nil && len(data) > 0 && data[0] == '1' {
			return true
		}
	}

	// Non-Linux systems do not expose FIPS status through procfs
	return false
}

// Validate is a convenience function to validate a configuration.
func Validate(cfg *Config) error {
	validator := NewValidator()
	return validator.Validate(cfg)
}

// validateSDLCPublicURL refuses a node that could onboard a project into the
// void.
//
// The value is OPTIONAL: an empty one means this node takes no webhook
// deliveries, and only poll-only bindings onboard on it (go-quicbaas#2225).
// A non-empty but malformed one is refused AT LOAD rather than at the first
// onboarding, because the alternative is twenty-eight repositories
// configured to deliver somewhere that does not answer, each reported
// provisioned.
func (v *Validator) validateSDLCPublicURL(public string) {
	if err := ValidateSDLCWebhookPublicURL(public); err != nil {
		v.addError("sdlc.webhook.public_url", err.Error())
	}
}

// ValidateSDLCWebhookPublicURL reports whether a value is usable as this
// node's public webhook origin. It is PURE — it reads no filesystem and no
// environment — so the rule can be exercised on its own, which is what lets a
// drift test pin it against the module's own refusal
// (sdlc.NormalizeWebhookPublicURL). pkg/config cannot import pkg/sdlc, so the
// rule is stated twice and the drift test is what keeps the two the same.
//
// An empty (all-space) value is valid: it means the node takes no webhook
// deliveries, so only poll-only bindings onboard (go-quicbaas#2225).
func ValidateSDLCWebhookPublicURL(public string) error {
	trimmed := strings.TrimSpace(public)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	switch {
	case err != nil:
		return &SDLCWebhookPublicURLError{Reason: "must be a URL: " + err.Error()}
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return &SDLCWebhookPublicURLError{Reason: "must be an absolute http or https URL; a forge delivers over neither scheme otherwise"}
	case parsed.Host == "":
		return &SDLCWebhookPublicURLError{Reason: "must name a host a forge can reach"}

	// AN ORIGIN, NOT MERELY A URL. The module appends the webhook route to
	// this value textually, so "https://factory.example?x=1" — which has a
	// scheme and a host and passes every check above — yields a delivery URL
	// whose path is "/" and whose query holds the route. A fragment swallows
	// it the same way. Neither fails loudly: the delivery is provisioned,
	// read-back verification compares the same malformed string and agrees,
	// and conformance calls the repository healthy while nothing arrives. A
	// PATH is allowed, for a node mounted behind a reverse proxy.
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return &SDLCWebhookPublicURLError{Reason: "must carry no query string; the webhook route is appended to it, and a query swallows the route"}
	case parsed.Fragment != "":
		return &SDLCWebhookPublicURLError{Reason: "must carry no fragment; the webhook route is appended to it, and a fragment swallows the route"}
	case parsed.User != nil:
		return &SDLCWebhookPublicURLError{Reason: "must carry no userinfo; the forge stores and displays the delivery URL, so a credential in it is a credential published"}
	}
	return nil
}

// SDLCWebhookPublicURLError is a public webhook origin the node cannot
// append its webhook route to.
type SDLCWebhookPublicURLError struct {
	// Reason says which property of an origin the value does not have.
	Reason string
}

func (e *SDLCWebhookPublicURLError) Error() string { return e.Reason }

// validateSDLC validates the SDLC module's settings when the module is
// enabled. Every zero that would mean "never" or "unbounded" is refused.
func (v *Validator) validateSDLC(cfg *SDLCConfig) {
	if cfg == nil || !cfg.Enabled {
		return
	}
	if cfg.IssuePageLimit <= 0 {
		v.addError("sdlc.issue_page_limit", "must be positive; a sweep that lists no issues adopts nothing")
	}
	if cfg.MergeAttempts <= 0 {
		v.addError("sdlc.merge_attempts", "must be positive; a merge must be attempted at least once")
	}
	if cfg.Webhook.MaxBody <= 0 {
		v.addError("sdlc.webhook.max_body", "must be positive; verification buffers the whole body, so an unbounded one is an unauthenticated memory sink")
	}
	v.validateSDLCPublicURL(cfg.Webhook.PublicURL)
	for i, host := range cfg.RepoHosts {
		if strings.TrimSpace(host) == "" {
			v.addError("sdlc.repo_hosts["+strconv.Itoa(i)+"]", "must not be empty; an empty entry matches no host and hides a typo")
		}
	}
	// NEGATIVE IS REFUSED, ZERO IS NOT here too: zero takes the module's
	// default cadence, while a negative interval would make a ticker the
	// runtime panics on.
	if cfg.LabelReconcile.Interval < 0 {
		v.addError("sdlc.label_reconcile.interval",
			"must not be negative; zero takes the default and a negative cadence runs no sweep at all")
	}
	if cfg.LabelReconcile.ForgeInterval < 0 {
		v.addError("sdlc.label_reconcile.forge_interval",
			"must not be negative; zero takes the default and a negative spacing paces nothing")
	}
	if cfg.SecurityScanSweepInterval > SDLCSecurityScanMaxSweepInterval {
		v.addError("sdlc.security_scan_sweep_interval",
			"must be at most 24h; a longer one can pass over a whole week's scan. Zero takes the default (1h)")
	}
	v.validateSDLCForge(&cfg.Forge)
	// NEGATIVE IS REFUSED, ZERO IS NOT: zero takes the module's defaults
	// layer, while a negative value would abandon a parked task's question
	// before its first post.
	if cfg.Surfacing.RetryAttempts < 0 {
		v.addError("sdlc.surfacing.retry_attempts",
			"must not be negative; zero takes the default and a negative budget abandons every park before its first post")
	}
	if cfg.Surfacing.RetryInterval < 0 {
		v.addError("sdlc.surfacing.retry_interval",
			"must not be negative; zero takes the default and a negative interval paces nothing")
	}
	switch {
	case cfg.Surfacing.PostTimeout < 0:
		v.addError("sdlc.surfacing.post_timeout",
			"must not be negative; zero takes the default and a negative deadline cancels every post before it is made")
	case cfg.Surfacing.PostTimeout > 0 && cfg.Surfacing.PostTimeout < SDLCSurfacingMinPostTimeout:
		v.addError("sdlc.surfacing.post_timeout",
			"a deadline this short cannot carry a forge round trip; zero takes the default")
	case cfg.Surfacing.PostTimeout > SDLCSurfacingMaxPostTimeout:
		v.addError("sdlc.surfacing.post_timeout",
			"a single post allowed more than a day is not a deadline; zero takes the default")
	}
	v.validateSDLCWorkerImage(&cfg.WorkerImage)
	v.validateSDLCFirstResponder(&cfg.FirstResponder)
	// sdlc.inference is not checked here. The module checks it as it starts
	// (sdlc.Inference.Validate), which is the one place the refusal of a node
	// with no provider is sdlc.ErrNoInferenceProvider; a check here would
	// refuse the boot first with a message that carries neither.
}

// SDLCSecurityScanMaxSweepInterval is the longest accepted interval between
// two weekly security scan passes. Each week then gets several passes, so one
// that fails does not cost the week.
const SDLCSecurityScanMaxSweepInterval = 24 * time.Hour

// SDLCFirstResponderMinInterval mirrors sdlc.MinFirstResponderInterval: the
// shortest sweep interval the first responder accepts.
const SDLCFirstResponderMinInterval = 5 * time.Second

// validateSDLCFirstResponder validates the first responder when it is
// enabled: a sweep interval it accepts, and each tenant named once with
// somewhere to send its notifications. The secret reference's own shape is
// checked where it is resolved, at startup, against the one rule every
// tenant secret reference follows.
func (v *Validator) validateSDLCFirstResponder(cfg *SDLCFirstResponder) {
	if !cfg.Enabled {
		return
	}
	if cfg.Interval < 0 || (cfg.Interval > 0 && cfg.Interval < SDLCFirstResponderMinInterval) {
		v.addError("sdlc.first_responder.interval", "must be at least 5s; zero takes the default (1m)")
	}
	if len(cfg.Tenants) == 0 {
		v.addError("sdlc.first_responder.tenants", "an enabled first responder needs at least one tenant to notify")
		return
	}
	seen := make(map[string]struct{}, len(cfg.Tenants))
	usesSignal := false
	for i, tenant := range cfg.Tenants {
		key := "sdlc.first_responder.tenants[" + strconv.Itoa(i) + "]"
		id := strings.TrimSpace(tenant.TenantID)
		if id == "" {
			v.addError(key+".tenant_id", "is required")
			continue
		}
		if _, dup := seen[id]; dup {
			v.addError(key+".tenant_id", "names tenant "+id+" a second time")
		}
		seen[id] = struct{}{}
		if strings.TrimSpace(tenant.SlackWebhookSecret) == "" && len(tenant.SignalRecipients) == 0 {
			v.addError(key, "needs a channel: slack_webhook_secret, signal_recipients, or both")
		}
		for j, recipient := range tenant.SignalRecipients {
			rkey := key + ".signal_recipients[" + strconv.Itoa(j) + "]"
			if aci := strings.TrimSpace(recipient.ACI); aci == "" {
				v.addError(rkey+".aci", "is required")
			} else if !isHyphenatedUUID(aci) {
				v.addError(rkey+".aci", "must be a Signal account ID (a UUID with hyphens)")
			}
			if strings.TrimSpace(recipient.Subject) == "" {
				v.addError(rkey+".subject", "must name the QuicBaaS user the ACI belongs to")
			}
		}
		if len(tenant.SignalRecipients) > 0 {
			usesSignal = true
		}
	}
	if usesSignal {
		v.validateSDLCFirstResponderSignal(&cfg.Signal)
	}
}

// isHyphenatedUUID reports whether s is a UUID in its 36-character form with
// hyphens, the one form of a Signal ACI. uuid.Parse alone also takes a URN, a
// UUID in braces and one without hyphens. The Signal library's own parser is
// not used: the Go SDK links this package and must not link that library.
func isHyphenatedUUID(s string) bool {
	const hyphenatedLen = 36
	if len(s) != hyphenatedLen {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

// validateSDLCFirstResponderSignal checks the Signal account a tenant's
// signal_recipients are sent from.
func (v *Validator) validateSDLCFirstResponderSignal(cfg *SDLCFirstResponderSignal) {
	raw := strings.TrimSpace(cfg.GoSignalURL)
	if raw == "" {
		v.addError("sdlc.first_responder.signal.go_signal_url", "is required when a tenant lists signal_recipients")
	} else if u, err := url.Parse(raw); err != nil || u.Scheme != "https" || u.Host == "" {
		v.addError("sdlc.first_responder.signal.go_signal_url", "must be an https URL")
	}
	if strings.TrimSpace(cfg.StatePath) == "" {
		v.addError("sdlc.first_responder.signal.state_path", "must name the directory of the account registered with `quicbaas signalbridge register`")
	}
}

// validateSDLCWorkerImageCredential validates the push credential: a registry
// account and the tenant secret holding its token, named together or not at
// all. The secret reference's own shape is checked where it is resolved
// (workerimage.NewSecretCredential, at startup), against the one rule every
// tenant secret reference follows.
func (v *Validator) validateSDLCWorkerImageCredential(cfg *SDLCWorkerImage) {
	named := 0
	for _, field := range []string{cfg.RegistryUsername, cfg.RegistryTokenSecret, cfg.RegistryTokenTenant} {
		if strings.TrimSpace(field) != "" {
			named++
		}
	}
	switch {
	case named == 0:
		return
	case named < 3:
		v.addError("sdlc.worker_image.registry_token_secret",
			"registry_username, registry_token_secret and registry_token_tenant go together: "+
				"name all three, or none to use the engine's own login")
	case cfg.Registry == "":
		v.addError("sdlc.worker_image.registry", "a registry credential is configured but no registry to push to")
	}
}

// validateSDLCWorkerImage validates the worker image refresh when it is
// enabled. The shapes that would only fail at the first pass — hours after
// boot, with nobody watching — are refused at load instead.
func (v *Validator) validateSDLCWorkerImage(cfg *SDLCWorkerImage) {
	if !cfg.Enabled {
		return
	}
	if strings.TrimSpace(cfg.Repository) == "" || strings.ContainsAny(cfg.Repository, "@ ") {
		v.addError("sdlc.worker_image.repository", "must name a repository, with no tag or digest")
	}
	if cfg.Registry != "" && (!strings.Contains(cfg.Registry, "/") || strings.ContainsAny(cfg.Registry, "@ ")) {
		v.addError("sdlc.worker_image.registry", "must be host[:port]/owner/name, with no tag or digest")
	}
	v.validateSDLCWorkerImageCredential(cfg)
	// Hostname, not Host: "https://:443" has a Host of ":443" and no host.
	if u, err := url.Parse(strings.TrimSpace(cfg.NPMRegistryURL)); err != nil || u.Scheme != "https" || u.Hostname() == "" {
		v.addError("sdlc.worker_image.npm_registry_url",
			"must be an absolute https URL: the versions read become image tags and build arguments")
	}
	if strings.TrimSpace(cfg.SmokeBackend) == "" {
		v.addError("sdlc.worker_image.smoke_backend", "must name the agent backend every refresh's default smoke runs on")
	}
	if strings.TrimSpace(cfg.SmokeModel) == "" {
		v.addError("sdlc.worker_image.smoke_model", "must name the model every refresh proves the new image runs")
	}
	// Zero takes the module's default; negative would make a ticker the
	// runtime panics on.
	for key, d := range map[string]time.Duration{
		"sdlc.worker_image.refresh_interval": cfg.RefreshInterval,
		"sdlc.worker_image.pass_timeout":     cfg.PassTimeout,
	} {
		if d < 0 {
			v.addError(key, "must not be negative; zero takes the default")
		}
	}
}

// validateSDLCForge refuses a negative forge bound. NEGATIVE IS REFUSED, ZERO
// IS NOT: zero takes the module's default, while a negative deadline cancels
// every call before it is made and a negative budget attempts nothing.
func (v *Validator) validateSDLCForge(cfg *SDLCForge) {
	fields := []struct {
		key      string
		negative bool
	}{
		{"sdlc.forge.read_timeout", cfg.ReadTimeout < 0},
		{"sdlc.forge.write_timeout", cfg.WriteTimeout < 0},
		{"sdlc.forge.heavy_write_timeout", cfg.HeavyWriteTimeout < 0},
		{"sdlc.forge.read_attempts", cfg.ReadAttempts < 0},
		{"sdlc.forge.retry_backoff", cfg.RetryBackoff < 0},
	}
	for _, field := range fields {
		if field.negative {
			v.addError(field.key, "must not be negative; zero takes the default")
		}
	}
	for forgeType, command := range cfg.TokenCommands {
		v.validateSDLCForgeTokenCommand("sdlc.forge.token_commands."+forgeType, forgeType, command)
	}
}

// sdlcTokenCommandForgeTypes are the forge types a token command may serve.
var sdlcTokenCommandForgeTypes = map[string]bool{"github": true, "gitea": true}

func (v *Validator) validateSDLCForgeTokenCommand(key, forgeType string, cmd SDLCForgeTokenCommand) {
	if !sdlcTokenCommandForgeTypes[forgeType] {
		v.addError(key, "is not a forge type with a token command; use github or gitea")
		return
	}
	switch {
	case len(cmd.Argv) == 0 || cmd.Argv[0] == "":
		v.addError(key+".argv", "must name a command")
	case !filepath.IsAbs(cmd.Argv[0]):
		v.addError(key+".argv", "must start with an absolute path; no shell runs it")
	}
	if cmd.RefreshBefore < 0 {
		v.addError(key+".refresh_before", "must not be negative; zero takes 5m")
	}
	if cmd.Timeout < 0 {
		v.addError(key+".timeout", "must not be negative; zero takes 30s")
	}
	if len(cmd.AllowedBaseURLs) == 0 {
		v.addError(key+".allowed_base_urls", "must name the forge API origins the command may be run for")
	}
	for _, raw := range cmd.AllowedBaseURLs {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			v.addError(key+".allowed_base_urls", "must hold absolute http(s) URLs with no credentials, query or fragment")
			return
		}
	}
	v.validateSDLCForgeTokenGrants(key+".grants", cmd.Grants, cmd.AllowedBaseURLs)
}

// normalizeSDLCForgeBaseURL is the form forge API origins are compared in,
// the same as sdlc.normalizeForgeBaseURL: scheme and host lower-cased, no
// trailing slash. ok is false for anything that is not an absolute http(s)
// URL without credentials, query or fragment.
func normalizeSDLCForgeBaseURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/"), true
}

// validateSDLCForgeTokenGrants requires at least one grant, each naming a
// tenant, a base_url among the command's allowed_base_urls and at least
// one "owner/repo" or "owner/*" repository. The repository rule matches
// sdlc.ValidForgeTokenGrantRepo, which the service applies; the origin is
// compared normalized, as sdlc.ForgeTokenGrants.AllowsAt compares it.
func (v *Validator) validateSDLCForgeTokenGrants(key string, grants []SDLCForgeTokenGrant, allowedBaseURLs []string) {
	allowed := make(map[string]bool, len(allowedBaseURLs))
	for _, raw := range allowedBaseURLs {
		if norm, ok := normalizeSDLCForgeBaseURL(raw); ok {
			allowed[norm] = true
		}
	}
	if len(grants) == 0 {
		v.addError(key, "must name the tenants and repositories the node's forge token may serve")
		return
	}
	for i, grant := range grants {
		gkey := fmt.Sprintf("%s[%d]", key, i)
		if strings.TrimSpace(grant.Tenant) == "" {
			v.addError(gkey+".tenant", "must name a tenant")
		}
		if strings.TrimSpace(grant.BaseURL) == "" {
			v.addError(gkey+".base_url", "must name the forge API origin the grant holds on")
		} else if norm, ok := normalizeSDLCForgeBaseURL(grant.BaseURL); !ok || !allowed[norm] {
			v.addError(gkey+".base_url", "must be one of the command's allowed_base_urls")
		}
		if len(grant.Repositories) == 0 {
			v.addError(gkey+".repositories", "must name at least one owner/repo or owner/*")
		}
		for _, repo := range grant.Repositories {
			owner, name, ok := strings.Cut(repo, "/")
			if !ok || owner == "" || owner == "*" || name == "" || strings.Contains(name, "/") ||
				strings.TrimSpace(repo) != repo {
				v.addError(gkey+".repositories", "must hold owner/repo or owner/* names")
				break
			}
		}
	}
}
