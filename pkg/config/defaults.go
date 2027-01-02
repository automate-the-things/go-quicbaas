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
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// DefaultUnixSocket is the default Unix domain socket path.
// Uses the user's home directory so both server and client find
// the same socket regardless of working directory.
var DefaultUnixSocket = homeUnixSocket()

func homeUnixSocket() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "quicbaas.sock")
	}
	return "./quicbaas.sock"
}

// DefaultSDLCInference is the shipped sdlc.inference: the providers and model
// families the software factory runs on, which it names none of itself. Each
// call returns fresh slices, so a caller may change what it is handed.
func DefaultSDLCInference() SDLCInference {
	return SDLCInference{
		Providers: []SDLCInferenceProvider{
			{ID: "ollama", Local: true, ReviewerBackend: "opencode", DisplayName: "Ollama"},
		},
		Families: []SDLCModelFamily{
			{Name: "anthropic", Backends: []string{"claude", "claude-code"}, Prefixes: []string{"anthropic/", "claude-"}, RefusesReview: true},
			{Name: "openai", Backends: []string{"codex"}, Prefixes: []string{"openai/", "gpt-"}},
			{Name: "qwen", Backends: []string{"qwen"}, Prefixes: []string{"qwen/", "qwen", "review-"}},
		},
	}
}

// DefaultConfig returns the default configuration with all features enabled.
// Raft address defaults. These are the defaults layer of the Raft address
// keys; every other layer (file, env, flag) overrides them.
const (
	// DefaultRaftPort is the port a node advertises and listens on for Raft.
	DefaultRaftPort = 63000

	// DefaultRaftAddress is the default raft.raft_address: the address this
	// node advertises to its peers.
	DefaultRaftAddress = "127.0.0.1:63000"
)

func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host:              "127.0.0.1",
			SealedBindHost:    DefaultSealedBindHost,
			ExposeShardHeader: true,
			Embedded:          false,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			ShutdownTimeout:   30 * time.Second,
			MaxConnections:    1000,
			GRPC: ServerGRPCConfig{
				Enabled: true,
				Port:    9443,
			},
			REST: ServerRESTConfig{
				Enabled: true,
				Port:    DefaultRESTPort,
			},
			MCP: ServerMCPConfig{
				Enabled: true,
				Port:    11443,
				Authorization: MCPAuthorizationConfig{
					Enabled:               true,
					RequireHTTPSRedirects: true,
				},
				DynamicRegistration: MCPDynamicRegistrationConfig{
					Enabled: true,
				},
			},
			Unix: ServerUnixConfig{
				Enabled: true,
				Socket:  DefaultUnixSocket,
			},
			EmbeddedFleetNode: EmbeddedFleetNodeConfig{OllamaURL: DefaultOllamaBaseURL},
		},
		Storage: StorageConfig{
			Backend:               StorageBackendPebble,
			DataDir:               "/var/lib/quicbaas",
			WALDir:                "/var/lib/quicbaas/wal",
			CacheSize:             256 * 1024 * 1024, // 256MB
			MaxOpenFiles:          1000,
			MaxConcurrentReads:    256,
			MaxConcurrentWrites:   256,
			BytesPerSync:          1 * 1024 * 1024,  // 1MB
			MemTableSize:          64 * 1024 * 1024, // 64MB
			MemTableStopWrites:    2,
			L0CompactionThreshold: 4,
			L0StopWritesThreshold: 12,
			BlockSize:             4096,             // 4KB
			TargetFileSize:        64 * 1024 * 1024, // 64MB
			CompressionType:       "snappy",
		},
		Security: SecurityConfig{
			TLSEnabled:  true,
			SealEnabled: false,
			// Secure default: the REST surface enforces the default-deny scope ->
			// RBAC gate. Non-public, non-cluster-mTLS requests must present a valid
			// platform token carrying the required "<svc>.<verb>" scope; token-less
			// requests are denied. Operators needing the legacy anonymous
			// data-plane posture set require_authz=false explicitly.
			RequireAuthz:     true,
			AuthzMode:        DefaultAuthzMode,
			LivenessCacheTTL: DefaultLivenessCacheTTL,
			Authorization: AuthorizationConfig{
				Provider: "rbac",
				RBAC:     RBACAuthzConfig{Enabled: true, AllowAnonymous: false},
				ABAC:     ABACAuthzConfig{Enabled: true},
				Audit:    AuthzAuditConfig{Enabled: true, LogDenied: true, LogAllowed: true},
			},
		},
		KMS: KMSConfig{
			Enabled: true,
			Backend: BackendTypeSoftware,
			Cache:   KMSCacheConfig{Enabled: true},
		},
		Secrets: SecretsConfig{
			Enabled:    true,
			Versioning: SecretsVersioningConfig{Enabled: true},
			SoftDelete: SecretsSoftDeleteConfig{Enabled: true},
		},
		TimeSeries: DefaultTimeSeriesConfig(),
		Vector: VectorConfig{
			Enabled:      true,
			CacheEnabled: true,
		},
		Ollama: OllamaConfig{
			Enabled: true,
			BaseURL: DefaultOllamaBaseURL,
		},
		Backup: BackupConfig{
			Enabled:            true,
			DefaultCompression: "zstd",
			DefaultEncryption:  "aes-256-gcm",
		},
		Discovery: DiscoveryConfig{
			Enabled: true,
			Type:    "multicast",
		},
		Raft: RaftConfig{
			NodeID:              1,
			RaftAddress:         DefaultRaftAddress,
			MutualTLS:           true,
			EnableMetrics:       true,
			NotifyCommit:        true,
			EnableBootstrap:     true,
			ElectionRTT:         10,
			HeartbeatRTT:        1,
			SnapshotEntries:     10000,
			CompactionOverhead:  5000,
			RequestTimeout:      5 * time.Second,
			RTTMillisecond:      200,
			MaxInMemLogSize:     64 * 1024 * 1024, // 64MB
			MaxSendQueueSize:    1024,
			MaxReceiveQueueSize: 1024,
		},
		Cache: DefaultEnhancedCacheConfig(),
		Metrics: MetricsConfig{
			Enabled:         true,
			AdvancedEnabled: false,
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "json",
			Output: "stdout",
		},
		Scheduler: DefaultSchedulerConfig(),
		Messaging: DefaultMessagingConfig(),
		Orchestration: OrchestrationConfig{
			Enabled:          true,
			HeartbeatTimeout: 90 * time.Second,
			ReapLeaseTTL:     DefaultOrchestrationReapLeaseTTL,
			SweepInterval:    DefaultOrchestrationSweepInterval,
			// VerificationCommands is left empty (owner decision F7): nothing
			// runs on the daemon host until the operator lists the commands a
			// workflow criterion may run, so the allowlist fails closed.
			// The per-moment bounds on a job's lifecycle hooks. Stated here
			// rather than left to the engine's own defaults layer so an
			// operator reading the shipped configuration can SEE what each
			// moment is held to — the values match
			// orchestration.DefaultStageTimeouts, and a config test pins
			// them to it so the two cannot drift.
			StageTimeouts: OrchestrationStageTimeouts{
				Prepare:    10 * time.Minute,
				Reviewable: 10 * time.Minute,
				Complete:   10 * time.Minute,
				Cleanup:    2 * time.Minute,
				Blocked:    1 * time.Minute,
			},
		},
		// Disabled by default: the module opens an unauthenticated ingress and
		// holds forge credentials, so it is opted into rather than acquired by
		// upgrading into a build that contains it. Every other value here is a
		// working configuration, so enabling it is one flag rather than five.
		SDLC: SDLCConfig{
			Enabled:        false,
			IssuePageLimit: 50,
			MergeAttempts:  6,
			// Where the worker's container finds its checkouts. The daemon
			// clones nothing; this is the path the runner's clone commands
			// name inside the container, and it matches
			// orchestration.WorkspaceCheckoutRoot.
			CheckoutRoot: "/workspace",
			// The retry behind a parked task's comment on its issue. Stated
			// here so an operator reading the shipped configuration can see
			// how hard a refusing forge is pressed; the values match
			// sdlc.DefaultSurfacePolicy and a drift test pins the two.
			Surfacing: SDLCSurfacing{
				RetryAttempts: 5,
				RetryInterval: 2 * time.Minute,
				PostTimeout:   30 * time.Second,
			},
			// The repair sweep that converges forge labels onto the
			// engine's record. Stated here so an operator reading the
			// shipped configuration can see how often the forge is
			// re-read; the values match sdlc's own defaults and a drift
			// test pins the pairs.
			LabelReconcile: SDLCLabelReconcile{
				Interval:      5 * time.Minute,
				ForgeInterval: 200 * time.Millisecond,
			},
			Webhook: SDLCWebhook{MaxBody: 1 << 20},
			// How long one forge call may take and how hard an unanswered
			// one is retried. Stated here so an operator can see what a slow
			// forge is allowed; the values match sdlc.DefaultForgeTransport
			// and a drift test pins the two.
			Forge: SDLCForge{
				ReadTimeout:       30 * time.Second,
				WriteTimeout:      time.Minute,
				HeavyWriteTimeout: 5 * time.Minute,
				ReadAttempts:      3,
				RetryBackoff:      time.Second,
			},
			// The worker image refresh. On by default within the module, so
			// a bound project's image keeps up with the agent CLIs its models
			// need; local mode (no registry) until an operator names one. The
			// intervals match pkg/sdlc/workerimage's defaults and a drift
			// test pins them.
			WorkerImage: SDLCWorkerImage{
				Enabled:         true,
				Repository:      "quicbaas-software-factory-worker",
				NPMRegistryURL:  "https://registry.npmjs.org",
				RefreshInterval: 24 * time.Hour,
				PassTimeout:     time.Hour,
				SmokeBackend:    "claude",
				SmokeModel:      "claude-opus-5-5",
			},
			// The inference providers and model families the factory runs
			// on: it names none of its own. A local ollama serves the
			// review models, reviewed through opencode; the families are
			// the lineages the independence rule tells apart, and
			// anthropic reviews nothing (owner ruling 2026-09-13). The
			// locally served review models are tagged review-bf16,
			// review-q8 and review-q4_K_M, named for their job: the
			// "review-" prefix is what makes them qwen.
			Inference: DefaultSDLCInference(),
			// Repo hosts default EMPTY: naming a forge host is the
			// operator's explicit act.
		},
		// Self-service registration stays off, but if an operator turns it
		// on, a new account is held pending admin approval unless the
		// operator explicitly opts out with require_admin_approval: false,
		// and the registrant is granted the documented "User" role unless
		// default_role names another. New tenants get keyspace isolation,
		// and barrier or volume tenants use the "default" pool, unless the
		// operator names others.
		IAM: IAMConfig{
			SelfServiceRegistration: IAMSelfServiceRegistrationConfig{
				RequireAdminApproval:    true,
				DefaultRole:             "User",
				DefaultIsolationMode:    TenantIsolationKeyspace,
				TenantBarrierVolumePool: "default",
			},
		},
		Seal:      DefaultSealConfig(),
		CA:        DefaultCAConfig(),
		Databases: DefaultDatabasesConfig(),
	}
}

// DefaultSchedulerConfig returns the default scheduler configuration.
// Scheduler is enabled by default: it uses only in-memory state backed by the
// existing KVStore and carries no external dependencies.
func DefaultSchedulerConfig() SchedulerConfig {
	return SchedulerConfig{
		Enabled:           true,
		TickInterval:      1 * time.Second,
		MaxConcurrentJobs: 10,
	}
}

// DefaultMessagingConfig returns the default messaging configuration.
// Messaging is enabled by default: the hub is purely in-memory and requires no
// external broker or configuration.
func DefaultMessagingConfig() MessagingConfig {
	return MessagingConfig{
		Enabled:      true,
		BufferSize:   4096,
		DedupEnabled: true,
		DedupWindow:  1 * time.Minute,
	}
}

// DefaultSealConfig returns the default seal/unseal configuration.
func DefaultSealConfig() SealConfig {
	return SealConfig{
		Enabled:           false,
		Strategy:          "passphrase",
		Mode:              "manual",
		Threshold:         2,
		TotalShares:       3,
		PreferenceOrder:   []string{"passphrase"},
		RecoveryEnabled:   true,
		RecoveryThreshold: 3,
		RecoveryTotal:     5,
		TPM2: TPM2SealConfig{
			Device:  "/dev/tpmrm0",
			PCRBank: "SHA256",
		},
		Vault: VaultSealConfig{
			TransitPath: "transit",
		},
	}
}

// DefaultCAConfig returns the default Certificate Authority configuration.
func DefaultCAConfig() CAConfig {
	return CAConfig{
		RootCommonName:           "QuicBaaS Root CA",
		RootOrganization:         "QuicBaaS",
		RootValidYears:           10,
		RootKeyAlgorithm:         "ECDSA",
		RootKeyCurve:             "P-256",
		IntermediateEnabled:      true,
		IntermediateCommonName:   "QuicBaaS Intermediate CA",
		IntermediateValidYears:   5,
		IntermediateKeyAlgorithm: "ECDSA",
		IntermediateKeyCurve:     "P-256",
		DefaultValidityDays:      365,
		IncludeLocalhostSANS:     true,
	}
}

// DefaultServerConfig returns the default server configuration.
func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Host:              "127.0.0.1",
		SealedBindHost:    DefaultSealedBindHost,
		ExposeShardHeader: true,
		Embedded:          false,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ShutdownTimeout:   30 * time.Second,
		MaxConnections:    1000,
		GRPC: ServerGRPCConfig{
			Enabled: true,
			Port:    9443,
		},
		REST: ServerRESTConfig{
			Enabled: true,
			Port:    DefaultRESTPort,
		},
		MCP: ServerMCPConfig{
			Enabled: true,
			Port:    11443,
			Authorization: MCPAuthorizationConfig{
				Enabled:               true,
				RequireHTTPSRedirects: true,
			},
			DynamicRegistration: MCPDynamicRegistrationConfig{
				Enabled: true,
			},
		},
		Unix: ServerUnixConfig{
			Enabled: true,
			Socket:  DefaultUnixSocket,
		},
		EmbeddedFleetNode: EmbeddedFleetNodeConfig{OllamaURL: DefaultOllamaBaseURL},
	}
}

// DefaultRaftConfig returns the default Raft configuration.
func DefaultRaftConfig() RaftConfig {
	return RaftConfig{
		NodeID:              1,
		ElectionRTT:         10,
		HeartbeatRTT:        1,
		SnapshotEntries:     10000,
		CompactionOverhead:  5000,
		RequestTimeout:      5 * time.Second,
		RTTMillisecond:      200,
		RaftAddress:         DefaultRaftAddress,
		MutualTLS:           true,
		MaxInMemLogSize:     64 * 1024 * 1024, // 64MB
		MaxSendQueueSize:    1024,
		MaxReceiveQueueSize: 1024,
		MaxSnapshotSendBPS:  0, // unlimited
		MaxSnapshotRecvBPS:  0, // unlimited
		NotifyCommit:        true,
		EnableMetrics:       true,
		EnableBootstrap:     true,
	}
}

// DefaultStorageConfig returns the default storage configuration.
func DefaultStorageConfig() StorageConfig {
	return StorageConfig{
		Backend:               StorageBackendPebble,
		DataDir:               "/var/lib/quicbaas",
		WALDir:                "/var/lib/quicbaas/wal",
		CacheSize:             256 * 1024 * 1024, // 256MB
		MaxOpenFiles:          1000,
		MaxConcurrentReads:    100,
		MaxConcurrentWrites:   100,
		DisableWAL:            false,
		SyncWrites:            true,
		BytesPerSync:          1024 * 1024,      // 1MB
		MemTableSize:          64 * 1024 * 1024, // 64MB
		MemTableStopWrites:    2,
		L0CompactionThreshold: 4,
		L0StopWritesThreshold: 12,
		BlockSize:             4096,
		TargetFileSize:        64 * 1024 * 1024, // 64MB
		CompressionType:       "snappy",
	}
}

// DefaultSecurityConfig returns the default security configuration.
func DefaultSecurityConfig() SecurityConfig {
	return SecurityConfig{
		TLSEnabled:          true,
		TLSCertFile:         "",
		TLSKeyFile:          "",
		TLSCAFile:           "",
		TLSClientAuth:       false,
		FIPSMode:            false,
		EncryptionAlgorithm: "aes-256-gcm",
		SealEnabled:         false,
		// Secure default: enforce the default-deny scope -> RBAC gate. See the
		// RequireAuthz field doc in config.go.
		RequireAuthz:            true,
		EmbeddedSystemPrincipal: EmbeddedSystemPrincipalDefault,
		AuthzMode:               DefaultAuthzMode,
		LivenessCacheTTL:        DefaultLivenessCacheTTL,
		Authorization:           DefaultAuthorizationConfig(),
		TenantIsolation: TenantIsolationConfig{
			Mode: TenantIsolationKeyspace,
		},
	}
}

// DefaultAuthorizationConfig returns the default authorization configuration.
func DefaultAuthorizationConfig() AuthorizationConfig {
	return AuthorizationConfig{
		Provider: "rbac",
		RBAC: RBACAuthzConfig{
			Enabled:        true,
			DefaultRole:    "",
			AllowAnonymous: false,
		},
		ABAC: ABACAuthzConfig{
			Enabled:   true,
			CacheTTL:  5 * time.Minute,
			PolicyDir: "",
		},
		Audit: AuthzAuditConfig{
			Enabled:    true,
			LogDenied:  true,
			LogAllowed: true,
		},
	}
}

// DefaultLoggingConfig returns the default logging configuration.
func DefaultLoggingConfig() LoggingConfig {
	return LoggingConfig{
		Level:     "info",
		Format:    "json",
		Output:    "stdout",
		File:      "./quicbaas.log",
		Component: "",
	}
}

// DefaultBackupConfig returns the default backup configuration.
func DefaultBackupConfig() BackupConfig {
	return BackupConfig{
		Enabled:            true,
		DefaultCompression: "zstd",
		DefaultEncryption:  "aes-256-gcm",
	}
}

// DefaultDiscoveryConfig returns the default discovery configuration.
func DefaultDiscoveryConfig() DiscoveryConfig {
	return DiscoveryConfig{
		Enabled: true,
		Type:    "multicast",
	}
}

// DefaultMetricsConfig returns the default metrics configuration.
func DefaultMetricsConfig() MetricsConfig {
	return MetricsConfig{
		Enabled:         true,
		AdvancedEnabled: false,
	}
}

// Default returns a default configuration using all default sub-configs.
func Default() *Config {
	return DefaultConfig()
}

// ProductionConfig returns a production-ready configuration.
// Uses cluster mode for distributed Raft consensus with PebbleDB storage.
func ProductionConfig() *Config {
	cfg := DefaultConfig()

	// Production-specific overrides
	cfg.Server.Mode = ServerModeCluster // Explicitly set cluster mode for Raft
	cfg.Server.Host = "0.0.0.0"
	cfg.Server.MaxConnections = 10000
	cfg.Server.Unix.Socket = DefaultUnixSocket

	// The advertised host is the one peers dial, and only the operator knows
	// it: keep the port and leave the host for raft.raft_address to supply.
	// Until it does, validation refuses the config instead of advertising a
	// wildcard. The listen address stays unset and derives from that host.
	cfg.Raft.RaftAddress = net.JoinHostPort("", strconv.Itoa(DefaultRaftPort))
	cfg.Raft.SnapshotEntries = 50000
	cfg.Raft.CompactionOverhead = 10000
	cfg.Raft.RequestTimeout = 10 * time.Second
	cfg.Raft.MaxInMemLogSize = 128 * 1024 * 1024 // 128MB
	cfg.Raft.MaxSendQueueSize = 2048
	cfg.Raft.MaxReceiveQueueSize = 2048

	// Use PebbleDB with cluster mode for distributed storage
	cfg.Storage.Backend = StorageBackendPebble
	cfg.Storage.DataDir = "/var/lib/quicbaas/data"
	cfg.Storage.WALDir = "/var/lib/quicbaas/wal"
	cfg.Storage.CacheSize = 512 * 1024 * 1024 // 512MB
	cfg.Storage.MaxOpenFiles = 5000
	cfg.Storage.MaxConcurrentReads = 500
	cfg.Storage.MaxConcurrentWrites = 500
	cfg.Storage.BytesPerSync = 4 * 1024 * 1024   // 4MB
	cfg.Storage.MemTableSize = 128 * 1024 * 1024 // 128MB
	cfg.Storage.MemTableStopWrites = 3
	cfg.Storage.L0CompactionThreshold = 8
	cfg.Storage.L0StopWritesThreshold = 20
	cfg.Storage.BlockSize = 8192
	cfg.Storage.TargetFileSize = 128 * 1024 * 1024 // 128MB
	cfg.Storage.CompressionType = "zstd"

	cfg.Security.TLSCertFile = "/etc/quicbaas/tls/server.crt"
	cfg.Security.TLSKeyFile = "/etc/quicbaas/tls/server.key"
	cfg.Security.TLSCAFile = "/etc/quicbaas/tls/ca.crt"
	cfg.Security.TLSClientAuth = true
	cfg.Security.Authorization.ABAC.PolicyDir = "/etc/quicbaas/policies"

	cfg.Logging.Output = "file"
	cfg.Logging.File = "/var/log/quicbaas/quicbaas.log"

	return cfg
}

// DevelopmentConfig returns a development-friendly configuration.
func DevelopmentConfig() *Config {
	cfg := DefaultConfig()

	// Development-specific overrides
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.MaxConnections = 100
	cfg.Server.ShutdownTimeout = 10 * time.Second
	cfg.Server.Unix.Socket = "/tmp/quicbaas.sock"

	// Disable MCP in development by default
	cfg.Server.MCP.Enabled = false

	cfg.Raft.ElectionRTT = 5 // Faster for development
	cfg.Raft.SnapshotEntries = 1000
	cfg.Raft.CompactionOverhead = 500
	cfg.Raft.RequestTimeout = 3 * time.Second
	cfg.Raft.RTTMillisecond = 100
	cfg.Raft.MutualTLS = false
	cfg.Raft.MaxInMemLogSize = 32 * 1024 * 1024 // 32MB
	cfg.Raft.MaxSendQueueSize = 512
	cfg.Raft.MaxReceiveQueueSize = 512

	cfg.Storage.DataDir = "./dev-data"
	cfg.Storage.WALDir = "./dev-data/wal"
	cfg.Storage.CacheSize = 64 * 1024 * 1024 // 64MB
	cfg.Storage.MaxOpenFiles = 500
	cfg.Storage.MaxConcurrentReads = 50
	cfg.Storage.MaxConcurrentWrites = 50
	cfg.Storage.SyncWrites = false // Faster for development
	cfg.Storage.MemTableSize = 32 * 1024 * 1024
	cfg.Storage.L0StopWritesThreshold = 8
	cfg.Storage.TargetFileSize = 32 * 1024 * 1024

	// TLS stays ON even for local development: disabling it produces a
	// certless bootstrap (no CA -> no admin mTLS credential) and plaintext
	// listeners, both forbidden.
	cfg.Security.TLSEnabled = true
	cfg.Security.Authorization.RBAC.AllowAnonymous = true
	cfg.Security.Authorization.ABAC.Enabled = false
	// Development runs anonymous (AllowAnonymous=true); the default-deny gate is
	// off so local data-plane calls do not require a platform token.
	cfg.Security.RequireAuthz = false
	// Development enables network transports with authorization disabled, so it
	// must explicitly acknowledge the insecure fail-open posture; otherwise the
	// authz-posture validation rule would refuse to start. This is a local-dev
	// profile only and must NEVER be used in production.
	cfg.Security.InsecureDevMode = true

	cfg.Logging.Level = "debug"
	cfg.Logging.Format = "console"
	cfg.Logging.File = "./dev-quicbaas.log"

	return cfg
}

// TestConfig returns a configuration suitable for testing. Network serving
// (REST/gRPC/MCP) is disabled and TLS is off: this profile targets fast,
// non-network unit tests of unrelated config sections (storage, security,
// raft, logging). Since network serving requires TLS
// (validateNetworkServingTLS — qrdb's unified server transports are
// TLS-only), a test that specifically exercises network-serving posture must
// opt in to both together rather than relying on this baseline.
func TestConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host:              "127.0.0.1",
			SealedBindHost:    DefaultSealedBindHost,
			ExposeShardHeader: true,
			ReadTimeout:       5 * time.Second,
			WriteTimeout:      5 * time.Second,
			IdleTimeout:       10 * time.Second,
			ShutdownTimeout:   5 * time.Second,
			MaxConnections:    10,
			GRPC: ServerGRPCConfig{
				Enabled: false,
				Port:    0, // Random port
			},
			REST: ServerRESTConfig{
				Enabled: false,
				Port:    0, // Random port
			},
			MCP: ServerMCPConfig{
				Enabled: false,
				Port:    0,
			},
			Unix: ServerUnixConfig{
				Enabled: false,
				Socket:  "",
			},
		},
		Raft: RaftConfig{
			NodeID:              1,
			ElectionRTT:         3, // Fast for tests
			HeartbeatRTT:        1,
			SnapshotEntries:     100,
			CompactionOverhead:  50,
			RequestTimeout:      2 * time.Second,
			RTTMillisecond:      50,
			RaftAddress:         "127.0.0.1:0",
			ListenAddress:       "127.0.0.1:0",
			MutualTLS:           false,
			MaxInMemLogSize:     8 * 1024 * 1024,
			MaxSendQueueSize:    128,
			MaxReceiveQueueSize: 128,
			MaxSnapshotSendBPS:  0,
			MaxSnapshotRecvBPS:  0,
			NotifyCommit:        false,
			EnableMetrics:       false,
			EnableBootstrap:     false,
		},
		Storage: StorageConfig{
			Backend:               StorageBackendMemory,
			DataDir:               "",
			WALDir:                "",
			CacheSize:             8 * 1024 * 1024,
			MaxOpenFiles:          100,
			MaxConcurrentReads:    10,
			MaxConcurrentWrites:   10,
			DisableWAL:            false,
			SyncWrites:            false,
			BytesPerSync:          0,
			MemTableSize:          4 * 1024 * 1024,
			MemTableStopWrites:    2,
			L0CompactionThreshold: 2,
			L0StopWritesThreshold: 4,
			BlockSize:             4096,
			TargetFileSize:        4 * 1024 * 1024,
			CompressionType:       "none",
		},
		Security: SecurityConfig{
			TLSEnabled:    false,
			TLSCertFile:   "",
			TLSKeyFile:    "",
			TLSCAFile:     "",
			TLSClientAuth: false,
			// TestConfig leaves RequireAuthz at its zero value (false) while
			// enabling the gRPC and REST transports above. Acknowledge the
			// insecure posture so the authz-posture validation rule does not
			// refuse configs built from this test profile.
			InsecureDevMode:     true,
			FIPSMode:            false,
			EncryptionAlgorithm: "aes-256-gcm",
			SealEnabled:         false,
			Authorization: AuthorizationConfig{
				Provider: "rbac",
				RBAC: RBACAuthzConfig{
					Enabled:        true,
					DefaultRole:    "",
					AllowAnonymous: true,
				},
				ABAC: ABACAuthzConfig{
					Enabled:   false,
					CacheTTL:  1 * time.Minute,
					PolicyDir: "",
				},
				Audit: AuthzAuditConfig{
					Enabled:    false,
					LogDenied:  false,
					LogAllowed: false,
				},
			},
		},
		KMS: KMSConfig{
			Enabled: false,
		},
		Secrets: SecretsConfig{
			Enabled: false,
		},
		TimeSeries: TimeSeriesConfig{
			Enabled: false,
		},
		Vector: VectorConfig{
			Enabled: false,
		},
		Ollama: OllamaConfig{
			Enabled: false,
		},
		Backup: BackupConfig{
			Enabled: false,
		},
		Discovery: DiscoveryConfig{
			Enabled: false,
		},
		Cache: EnhancedCacheConfig{
			Enabled:         true,
			DefaultTTL:      5 * time.Minute,
			MaxSize:         1000,
			CleanupInterval: 1 * time.Minute,
			Entities:        make(map[string]EntityCacheConfig),
		},
		Metrics: MetricsConfig{
			Enabled:         false,
			AdvancedEnabled: false,
		},
		Logging: LoggingConfig{
			Level:     "debug",
			Format:    "json",
			Output:    "stdout",
			File:      "",
			Component: "",
		},
		Scheduler: SchedulerConfig{
			Enabled:           false,
			TickInterval:      1 * time.Second,
			MaxConcurrentJobs: 10,
		},
		Seal: SealConfig{
			Enabled: false,
		},
		CA: CAConfig{},
		Databases: DatabasesConfig{
			DataDir:                     "data",
			MaxPerTenant:                10,
			DefaultBackend:              "memory",
			DefaultEngine:               "kv",
			AllowedEngines:              []string{"kv"},
			AllowedBackends:             []string{"memory"},
			EnablePerDatabaseEncryption: false,
		},
	}
}

// EmbeddedSystemPrincipalDefault is the system identity used for in-process
// calls when the server runs in embedded mode. It matches the reserved
// system-tenant convention and is used to label the composition context so
// daemon-internal operations carry an explicit identity.
const EmbeddedSystemPrincipalDefault = "system"

// EmbeddedConfig returns a configuration optimized for embedded mode usage.
//
// Security posture: all network transports are disabled, so RequireAuthz
// governs no network-facing gate. Embedded callers are trusted in-process
// code; anonymous access is NOT permitted. Callers that need to bypass
// service-layer per-key authorization must use auth.NewSystemContext on the
// request context. InsecureDevMode and explicit AllowAnonymous overrides are
// reserved for development-only builds; production configs must never set
// them.
func EmbeddedConfig() *Config {
	cfg := DefaultConfig()

	// Embedded mode - no network listeners
	cfg.Server.Embedded = true
	cfg.Server.MaxConnections = 0
	cfg.Server.GRPC.Enabled = false
	cfg.Server.GRPC.Port = 0
	cfg.Server.REST.Enabled = false
	cfg.Server.REST.Port = 0
	cfg.Server.MCP.Enabled = false
	cfg.Server.MCP.Port = 0
	cfg.Server.Unix.Enabled = false
	cfg.Server.Unix.Socket = ""

	// Use local storage
	cfg.Storage.DataDir = "./data"
	cfg.Storage.WALDir = "./data/wal"
	cfg.Storage.CacheSize = 128 * 1024 * 1024

	// Secure embedded defaults: all network transports are disabled so
	// RequireAuthz has no effect on the network surface, but we keep it true
	// to document the intent and prevent accidental re-enabling of a transport
	// with the wrong posture.  Anonymous access is explicitly prohibited;
	// embedded callers must carry auth.NewSystemContext or an injected Subject.
	// TLS stays ON even though embedded servers bind no network listener:
	// the CA bootstrap it gates is what issues the platform admin's mTLS
	// credential during first-boot, and a certless admin is forbidden.
	cfg.Security.TLSEnabled = true
	cfg.Security.RequireAuthz = true
	cfg.Security.Authorization.RBAC.AllowAnonymous = false
	// Bind the in-process system identity so service-layer guards that inspect
	// auth.IsSystemContext() can distinguish daemon-internal calls from
	// unauthenticated ones.
	cfg.Security.EmbeddedSystemPrincipal = EmbeddedSystemPrincipalDefault

	// Disable most services
	cfg.KMS.Enabled = false
	cfg.Secrets.Enabled = false
	cfg.Vector.Enabled = false
	cfg.TimeSeries.Enabled = false
	cfg.Ollama.Enabled = false
	cfg.Backup.Enabled = false
	cfg.Discovery.Enabled = false

	return cfg
}
