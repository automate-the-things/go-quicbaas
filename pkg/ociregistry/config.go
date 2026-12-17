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

package ociregistry

import (
	"crypto/tls"
	"time"
)

// RegistryConfig holds configuration for the trusted container registry.
type RegistryConfig struct {
	// ListenAddr is the address for the registry to listen on (e.g., ":5000")
	ListenAddr string `yaml:"listen_addr" json:"listen_addr"`

	// TLS holds TLS configuration for secure connections
	TLS TLSConfig `yaml:"tls" json:"tls"`

	// Attestation holds attestation requirements for clients
	Attestation RegistryAttestationConfig `yaml:"attestation" json:"attestation"`

	// Storage holds QuicBaaS storage configuration
	Storage StorageConfig `yaml:"storage" json:"storage"`

	// ReadTimeout is the maximum duration for reading requests
	ReadTimeout time.Duration `yaml:"read_timeout" json:"read_timeout"`

	// WriteTimeout is the maximum duration for writing responses
	WriteTimeout time.Duration `yaml:"write_timeout" json:"write_timeout"`

	// IdleTimeout is the maximum idle connection duration
	IdleTimeout time.Duration `yaml:"idle_timeout" json:"idle_timeout"`

	// MaxConcurrentPulls limits concurrent pull operations
	MaxConcurrentPulls int `yaml:"max_concurrent_pulls" json:"max_concurrent_pulls"`

	// MaxConcurrentPushes limits concurrent push operations
	MaxConcurrentPushes int `yaml:"max_concurrent_pushes" json:"max_concurrent_pushes"`

	// RequireEncryptedLayers refuses a manifest that lists a layer whose
	// media type is not an ocicrypt encrypted-layer media type (one ending
	// in +encrypted). Only the layer media types of the pushed manifest are
	// read. Default: false.
	RequireEncryptedLayers bool `yaml:"require_encrypted_layers" json:"require_encrypted_layers"`
}

// TLSConfig holds TLS configuration for the registry.
type TLSConfig struct {
	// Enabled indicates whether TLS is enabled
	Enabled bool `yaml:"enabled" json:"enabled"`

	// CertFile is the path to the TLS certificate file
	CertFile string `yaml:"cert_file" json:"cert_file"`

	// KeyFile is the path to the TLS private key file
	KeyFile string `yaml:"key_file" json:"key_file"`

	// CAFile is the path to the CA certificate for client verification
	CAFile string `yaml:"ca_file" json:"ca_file"`

	// ClientAuth specifies the TLS client authentication policy
	ClientAuth tls.ClientAuthType `yaml:"client_auth" json:"client_auth"`

	// MinVersion is the minimum TLS version (e.g., tls.VersionTLS12)
	MinVersion uint16 `yaml:"min_version" json:"min_version"`

	// CipherSuites is the list of allowed cipher suites
	CipherSuites []uint16 `yaml:"cipher_suites" json:"cipher_suites"`
}

// RegistryAttestationConfig holds attestation requirements for registry clients.
type RegistryAttestationConfig struct {
	// RequireAttestation indicates whether clients must provide attestation evidence
	RequireAttestation bool `yaml:"require_attestation" json:"require_attestation"`

	// RequiredPCRs maps PCR indices to their required values
	// Clients must have matching PCR values to access the registry
	RequiredPCRs map[int][]byte `yaml:"required_pcrs" json:"required_pcrs"`

	// AllowedAIKs is a list of allowed Attestation Identity Key fingerprints
	// If empty, any valid AIK is accepted
	AllowedAIKs []string `yaml:"allowed_aiks" json:"allowed_aiks"`

	// AttestationPolicy is the OPA policy path for attestation evaluation
	AttestationPolicy string `yaml:"attestation_policy" json:"attestation_policy"`

	// NonceValidityDuration is how long attestation nonces remain valid
	NonceValidityDuration time.Duration `yaml:"nonce_validity_duration" json:"nonce_validity_duration"`

	// QuoteMaxAge is the maximum age of a TPM quote before it is rejected.
	// A quote is made over a challenge nonce, so it is enforced by issuing
	// each nonce with a lifetime of at most QuoteMaxAge (the shorter of it
	// and NonceValidityDuration).
	QuoteMaxAge time.Duration `yaml:"quote_max_age" json:"quote_max_age"`

	// CacheSessionDuration is how long authenticated sessions are cached
	CacheSessionDuration time.Duration `yaml:"cache_session_duration" json:"cache_session_duration"`
}

// StorageConfig holds QuicBaaS storage configuration
// QuicBaaS is the only supported storage backend for the trusted registry.
type StorageConfig struct {
	// Addr is the QuicBaaS server address (e.g., "localhost:9000")
	Addr string `yaml:"addr" json:"addr"`

	// Namespace is the QuicBaaS namespace for registry blobs
	Namespace string `yaml:"namespace" json:"namespace"`

	// ConnectionTimeout is the timeout for connecting to QuicBaaS
	ConnectionTimeout time.Duration `yaml:"connection_timeout" json:"connection_timeout"`

	// RequestTimeout is the timeout for individual QuicBaaS requests
	RequestTimeout time.Duration `yaml:"request_timeout" json:"request_timeout"`

	// MaxRetries is the maximum number of retries for failed operations
	MaxRetries int `yaml:"max_retries" json:"max_retries"`

	// RetryBackoff is the initial backoff duration between retries
	RetryBackoff time.Duration `yaml:"retry_backoff" json:"retry_backoff"`
}

// DefaultRegistryConfig returns a RegistryConfig with sensible defaults.
func DefaultRegistryConfig() RegistryConfig {
	return RegistryConfig{
		ListenAddr:          ":5000",
		TLS:                 DefaultTLSConfig(),
		Attestation:         DefaultAttestationConfig(),
		Storage:             DefaultStorageConfig(),
		ReadTimeout:         30 * time.Second,
		WriteTimeout:        60 * time.Second,
		IdleTimeout:         120 * time.Second,
		MaxConcurrentPulls:  100,
		MaxConcurrentPushes: 50,
	}
}

// DefaultTLSConfig returns a TLSConfig with sensible defaults.
func DefaultTLSConfig() TLSConfig {
	return TLSConfig{
		Enabled:    true,
		ClientAuth: tls.RequireAndVerifyClientCert,
		MinVersion: tls.VersionTLS12,
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		},
	}
}

// DefaultAttestationConfig returns a RegistryAttestationConfig with sensible defaults.
func DefaultAttestationConfig() RegistryAttestationConfig {
	return RegistryAttestationConfig{
		RequireAttestation:    true,
		RequiredPCRs:          make(map[int][]byte),
		AllowedAIKs:           nil,
		AttestationPolicy:     "",
		NonceValidityDuration: 5 * time.Minute,
		QuoteMaxAge:           10 * time.Minute,
		CacheSessionDuration:  1 * time.Hour,
	}
}

// DefaultStorageConfig returns a StorageConfig with sensible defaults.
func DefaultStorageConfig() StorageConfig {
	return StorageConfig{
		Addr:              "localhost:9000",
		Namespace:         "registry",
		ConnectionTimeout: 10 * time.Second,
		RequestTimeout:    30 * time.Second,
		MaxRetries:        3,
		RetryBackoff:      100 * time.Millisecond,
	}
}

// Validate checks if the configuration is valid.
func (c *RegistryConfig) Validate() error {
	if c.ListenAddr == "" {
		return InvalidConfigError{Field: "listen_addr", Reason: "cannot be empty"}
	}

	if err := c.TLS.Validate(); err != nil {
		return err
	}

	if err := c.Attestation.Validate(); err != nil {
		return err
	}

	if err := c.Storage.Validate(); err != nil {
		return err
	}

	if c.ReadTimeout <= 0 {
		return InvalidConfigError{Field: "read_timeout", Reason: "must be positive"}
	}

	if c.WriteTimeout <= 0 {
		return InvalidConfigError{Field: "write_timeout", Reason: "must be positive"}
	}

	if c.MaxConcurrentPulls <= 0 {
		return InvalidConfigError{Field: "max_concurrent_pulls", Reason: "must be positive"}
	}

	if c.MaxConcurrentPushes <= 0 {
		return InvalidConfigError{Field: "max_concurrent_pushes", Reason: "must be positive"}
	}

	return nil
}

// Validate checks if the TLS configuration is valid.
func (c *TLSConfig) Validate() error {
	if !c.Enabled {
		return nil
	}

	if c.CertFile == "" {
		return InvalidConfigError{Field: "tls.cert_file", Reason: "cannot be empty when TLS is enabled"}
	}

	if c.KeyFile == "" {
		return InvalidConfigError{Field: "tls.key_file", Reason: "cannot be empty when TLS is enabled"}
	}

	if c.MinVersion < tls.VersionTLS12 {
		return InvalidConfigError{Field: "tls.min_version", Reason: "minimum TLS version must be TLS 1.2 or higher"}
	}

	return nil
}

// Validate checks if the attestation configuration is valid.
func (c *RegistryAttestationConfig) Validate() error {
	if !c.RequireAttestation {
		return nil
	}

	if c.NonceValidityDuration <= 0 {
		return InvalidConfigError{Field: "attestation.nonce_validity_duration", Reason: "must be positive"}
	}

	if c.QuoteMaxAge <= 0 {
		return InvalidConfigError{Field: "attestation.quote_max_age", Reason: "must be positive"}
	}

	if c.CacheSessionDuration <= 0 {
		return InvalidConfigError{Field: "attestation.cache_session_duration", Reason: "must be positive"}
	}

	return nil
}

// Validate checks if the storage configuration is valid.
func (c *StorageConfig) Validate() error {
	if c.Addr == "" {
		return InvalidConfigError{Field: "storage.addr", Reason: "QuicBaaS address cannot be empty"}
	}

	if c.Namespace == "" {
		return InvalidConfigError{Field: "storage.namespace", Reason: "namespace cannot be empty"}
	}

	if c.ConnectionTimeout <= 0 {
		return InvalidConfigError{Field: "storage.connection_timeout", Reason: "must be positive"}
	}

	if c.RequestTimeout <= 0 {
		return InvalidConfigError{Field: "storage.request_timeout", Reason: "must be positive"}
	}

	if c.MaxRetries < 0 {
		return InvalidConfigError{Field: "storage.max_retries", Reason: "cannot be negative"}
	}

	return nil
}
