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

// Package main is the entry point for the QuicBaaS daemon.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/internal/bootstrapdecode"
	"github.com/jeremyhahn/go-quicbaas/internal/seedguard"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/version"
)

var (
	// Global flags.
	cfgFile  string
	logLevel string
	logFile  string
	fipsMode bool
	dataDir  string

	// Server flags.
	httpPort    int
	httpAddress string
	grpcPort    int
	raftPort    int
	raftAddress string

	raftListenHost    string
	raftListenAddress string
	nodeID            uint64
	unixSocket        string

	// Embedded fleet node flags.
	embeddedFleetNodeEnabled       bool
	embeddedFleetNodeBackends      []string
	embeddedFleetNodeOllamaURL     string
	embeddedFleetNodeHostAffinity  string
	embeddedFleetNodeGPU           bool
	embeddedFleetNodeDataDir       string
	embeddedFleetNodeSandboxImage  string
	embeddedFleetNodeSandboxPolicy string
	embeddedFleetNodeSandboxNet    string
	embeddedFleetNodeAutoPull      bool

	// Discovery flags for node command.
	discoveryType string
	joinAddresses string

	// Global configuration.
	cfg *config.Config
	log *logger.Logger

	// Root command.
	rootCmd = &cobra.Command{
		Use:          "quicbaasd",
		Short:        "QuicBaaS daemon - multi-model distributed database and Backend-as-a-Service",
		SilenceUsage: true,
		Long: `QuicBaaS daemon is a modern multi-model distributed database and Backend-as-a-Service
built for the agentic cloud era.

Multi-Model Database:
  - Key-value, vector, time-series, and object storage engines
  - Embedded PebbleDB with multi-Raft consensus via QuicRaft
  - Multiple Raft groups for horizontal scaling and multi-DC failover

AI-Native Platform:
  - RAG pipelines and multi-provider embeddings
  - AI agent discovery, spawning, prompt routing, and tool execution
  - 297+ MCP tools for AI agent integration

Backend-as-a-Service:
  - IAM with ABAC/PEP, OAuth2/OIDC, WebAuthn, and MFA
  - KMS, certificate management, and secrets management
  - Job scheduler, service discovery, and pub/sub messaging

Security and Compliance:
  - FIPS 140-3 compliance mode with per-tenant encryption
  - Field-level encryption with AES-128/256-GCM
  - TLS 1.3 with mutual authentication

Multi-Protocol Access:
  - gRPC, REST, QUIC, MCP, Unix socket, and WebSocket

Commands:
  start    Start with local PebbleDB (no Raft, fastest single-node)
  node     Start as multi-node Raft cluster member (production)
  cluster  Start single-node Raft cluster (development/testing)

For more information, visit: https://github.com/jeremyhahn/go-quicbaas`,
		Version: version.Full(),
	}

	// start command - local PebbleDB mode (no Raft).
	startCmd = &cobra.Command{
		Use:   "start",
		Short: "Start with local PebbleDB backend (no Raft consensus)",
		Long: `Start QuicBaaS with direct PebbleDB backend, bypassing Raft consensus.

This is the fastest mode for single-node deployments where distributed
consensus is not needed. Data is stored locally without replication.

Examples:
  # Start with defaults
  quicbaasd start

  # Start with custom data directory
  quicbaasd start --data-dir /var/lib/quicbaas

  # Start with TCP and REST enabled
  quicbaasd start --grpc-port 9090 --http-port 8080`,
		RunE: runStart,
	}

	// node command - multi-node Raft cluster (production).
	nodeCmd = &cobra.Command{
		Use:   "node",
		Short: "Start as multi-node Raft cluster member",
		Long: `Start QuicBaaS as a member of a multi-node Raft cluster.

This is the production mode with full distributed consensus.

The members of the cluster come from QUICBAAS_RAFT_JOIN_ADDRESSES (or
raft.join_addresses in the config file): one id=host:port entry for each
member, this node included, and the same list on every node. Without such an
entry the node starts as a cluster of one, whatever the discovery method is.
The nodes of one cluster also share raft.deployment_id, and each names the
others in QUICBAAS_RAFT_MEMBER_IDENTITIES.

Discovery methods (none of them adds a member):
  - multicast  LAN discovery via UDP multicast (default)
  - static     Fixed peer list; --join-addresses names only these peers
  - dns        DNS SRV record lookup
  - kubernetes Same as static, without --join-addresses

Examples:
  # Start with multicast discovery (default)
  quicbaasd node --node-id 1

  # Start member 1 of a static cluster of three
  QUICBAAS_RAFT_JOIN_ADDRESSES="1=192.0.2.1:63000,2=192.0.2.2:63000,3=192.0.2.3:63000" \
    quicbaasd node --node-id 1 --raft-address 192.0.2.1:63000 --discovery static

  # Start with DNS discovery
  quicbaasd node --node-id 1 --discovery dns

  # Start member 1 of a cluster of three on Kubernetes
  QUICBAAS_RAFT_JOIN_ADDRESSES="1=192.0.2.1:63000,2=192.0.2.2:63000,3=192.0.2.3:63000" \
    quicbaasd node --node-id 1 --raft-address 192.0.2.1:63000 --discovery kubernetes`,
		RunE: runNode,
	}

	// cluster command - single-node Raft cluster (development).
	clusterCmd = &cobra.Command{
		Use:   "cluster",
		Short: "Start single-node Raft cluster for development",
		Long: `Start QuicBaaS as a single-node Raft cluster for development and testing.

This mode provides the full Raft consensus stack but runs as a single node.
Useful for testing Raft behavior without multi-node complexity.

Examples:
  # Start single-node Raft cluster
  quicbaasd cluster

  # Start with custom node ID
  quicbaasd cluster --node-id 1

  # Start with TCP enabled
  quicbaasd cluster --grpc-port 9090`,
		RunE: runCluster,
	}
)

func init() {
	cobra.OnInitialize(initConfig)

	// Global persistent flags.
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (optional, defaults to built-in defaults)")
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "log level (trace|debug|info|warn|error|fatal|panic)")
	rootCmd.PersistentFlags().StringVar(&logFile, "log-file", "", "log file path (default: stdout; appends to the file when set so you can tail -f it)")
	rootCmd.PersistentFlags().BoolVar(&fipsMode, "fips", false, "enable FIPS 140-3 mode")
	rootCmd.PersistentFlags().StringVar(&dataDir, "data-dir", "./data", "data directory path")

	// Common server flags for all commands.
	addServerFlags(startCmd)
	addServerFlags(nodeCmd)
	addServerFlags(clusterCmd)
	addAddressFlags(startCmd, nodeCmd, clusterCmd)
	addSDLCFlags(startCmd, nodeCmd, clusterCmd)

	// Raft-specific flags for node and cluster commands.
	addRaftFlags(nodeCmd)
	addRaftFlags(clusterCmd)

	// Discovery flags for node command only.
	nodeCmd.Flags().StringVar(&discoveryType, "discovery", "multicast", "discovery method (multicast|static|dns|kubernetes)")
	nodeCmd.Flags().StringVar(&joinAddresses, "join-addresses", "", "comma-separated peers of the static discovery; adds no cluster member, QUICBAAS_RAFT_JOIN_ADDRESSES does")

	// Bind flags to viper.
	_ = viper.BindPFlag("logging.level", rootCmd.PersistentFlags().Lookup("log-level"))
	_ = viper.BindPFlag("logging.file", rootCmd.PersistentFlags().Lookup("log-file"))
	_ = viper.BindPFlag("security.fips_mode", rootCmd.PersistentFlags().Lookup("fips"))
	_ = viper.BindPFlag("storage.data_dir", rootCmd.PersistentFlags().Lookup("data-dir"))

	// Add subcommands.
	rootCmd.AddCommand(startCmd)
	rootCmd.AddCommand(nodeCmd)
	rootCmd.AddCommand(clusterCmd)

	// Wire the locked canonical CLI surface per
	// docs/08-bootstrap-auth-architecture.md §6.
	configureCanonicalSurface()
}

// addServerFlags adds common server flags to a command.
func addServerFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&unixSocket, "unix-socket", config.DefaultUnixSocket, "Unix socket path for local gRPC communication")
	cmd.Flags().IntVar(&httpPort, "http-port", 0, "HTTP REST API port (0 = disabled)")
	cmd.Flags().StringVar(&httpAddress, "http-address", "", "Bind address for the HTTP REST API (default: config or 127.0.0.1). Use 0.0.0.0 to listen on all interfaces.")
	cmd.Flags().IntVar(&grpcPort, "grpc-port", 0, "gRPC TCP port (0 = Unix socket only)")

	// Embedded fleet node flags.
	cmd.Flags().BoolVar(&embeddedFleetNodeEnabled, "embedded-fleet-node", false, "Start an in-process fleet node alongside the orchestrator (default: false)")
	cmd.Flags().StringArrayVar(&embeddedFleetNodeBackends, "embedded-fleet-node-backend", []string{"ollama"}, "Backend(s) the embedded fleet node exposes (repeatable)")
	cmd.Flags().StringVar(&embeddedFleetNodeOllamaURL, "embedded-fleet-node-ollama-url", config.DefaultConfig().Server.EmbeddedFleetNode.OllamaURL, "Ollama API endpoint for the embedded fleet node")
	cmd.Flags().StringVar(&embeddedFleetNodeHostAffinity, "embedded-fleet-node-host-affinity", "", "Host-affinity tag for the embedded fleet node (default: hostname)")
	cmd.Flags().BoolVar(&embeddedFleetNodeGPU, "embedded-fleet-node-gpu", false, "Advertise GPU capability for the embedded fleet node")
	cmd.Flags().StringVar(&embeddedFleetNodeDataDir, "embedded-fleet-node-data-dir", "", "Working directory for embedded fleet node session state (default: <data-dir>/embedded-agent)")
	cmd.Flags().StringVar(&embeddedFleetNodeSandboxImage, "embedded-fleet-node-sandbox-image", "", "OCI image the embedded fleet node spawns for sandboxed sessions (must have the backend agent on PATH)")
	cmd.Flags().StringVar(&embeddedFleetNodeSandboxPolicy, "embedded-fleet-node-sandbox-policy", "", "Embedded fleet node sandbox policy: opt-in (default), preferred, or required")
	cmd.Flags().StringVar(&embeddedFleetNodeSandboxNet, "embedded-fleet-node-sandbox-network", "", "Container network for the embedded fleet node's sandboxed sessions: bridge (default), none, host, or a network name. \"host\" removes network isolation from the agent container.")
	cmd.Flags().BoolVar(&embeddedFleetNodeAutoPull, "embedded-fleet-node-auto-pull", false, "Pre-pull the embedded fleet node sandbox image(s) at startup (leave off for locally-built images)")
}

// addRaftFlags adds Raft-specific flags to a command.
func addRaftFlags(cmd *cobra.Command) {
	cmd.Flags().IntVar(&raftPort, "raft-port", config.DefaultRaftPort, "Raft port: replaces the port of the advertised address (and of raft.listen_address when set), keeping their hosts; ignored with --raft-address")
	cmd.Flags().StringVar(&raftAddress, "raft-address", "", "Raft address advertised to peers, host:port (raft.raft_address; with only --raft-port, <hostname>:<raft-port>)")
	cmd.Flags().StringVar(&raftListenHost, "raft-listen-host", "", "Interface the Raft transport binds on the advertised port when raft.listen_address is unset; 0.0.0.0 opts in to every interface (raft.listen_host, default: the advertised host)")
	cmd.Flags().StringVar(&raftListenAddress, "raft-listen-address", "", "Raft bind address, host:port, e.g. behind NAT (raft.listen_address; default: raft.listen_host, else the advertised host, on the advertised port)")
	cmd.Flags().Uint64Var(&nodeID, "node-id", 1, "Raft node ID")
}

func initConfig() {
	// Start with default configuration - config file is optional.
	cfg = config.Default()

	// Set viper defaults for vector config (important for proper unmarshal behavior).
	viper.SetDefault("vector.enabled", false)
	viper.SetDefault("vector.shard_id", 200)
	viper.SetDefault("vector.storage_path", "./data/vector")

	// Set viper defaults for timeseries config.
	viper.SetDefault("timeseries.enabled", false)
	viper.SetDefault("timeseries.shard_id", config.DefaultTimeSeriesConfig().ShardID)
	viper.SetDefault("timeseries.storage_path", "")

	// Set viper defaults for backup config (important for proper unmarshal behavior).
	viper.SetDefault("backup.enabled", false)
	viper.SetDefault("backup.storage_backend", "local")
	viper.SetDefault("backup.default_compression", "zstd")
	viper.SetDefault("backup.default_encryption", "aes-256-gcm")

	// The decode keeps a bare bootstrap.seed or seed_trust key present, in
	// viper's own single read of the file, so the bootstrap guard refuses it.
	viper.SetOptions(bootstrapdecode.Option())

	if cfgFile != "" {
		// If config file is explicitly specified, use it.
		viper.SetConfigFile(cfgFile)
		if err := viper.ReadInConfig(); err != nil {
			fmt.Fprintf(os.Stderr, "Error reading config file: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "Using config file:", viper.ConfigFileUsed())
	} else {
		// Search for config in standard locations (optional).
		// Try both "quicbaas" and "config" as config file names.
		configNames := []string{"quicbaas", "config"}
		configPaths := []string{"/etc/quicbaas", "$HOME/.quicbaas", "."}
		viper.SetConfigType("yaml")
		for _, p := range configPaths {
			viper.AddConfigPath(p)
		}

		// Config file is optional; defaults are used if none is found. One
		// that is found but cannot be parsed refuses the boot.
		found, err := discoverConfigFile(viper.GetViper(), configNames)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading config file: %v\n", err)
			os.Exit(1)
		}
		if found {
			fmt.Fprintln(os.Stderr, "Using config file:", viper.ConfigFileUsed())
		}
	}

	// Environment variables.
	viper.SetEnvPrefix("QUICBAAS")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	// Bind environment variables to config keys.
	bindEnvVars()
	if err := bindAddressKeys(viper.GetViper()); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid configuration: %v\n", err)
		os.Exit(1)
	}
	if err := bindSDLCKeys(viper.GetViper()); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid configuration: %v\n", err)
		os.Exit(1)
	}

	// REMOVED sdlc: KEYS REFUSE THE BOOT HERE TOO.
	//
	// pkg/config's Loader refuses them and the documentation says a
	// configuration carrying one fails to load — but this daemon does not use
	// that loader, it unmarshals the global viper directly, so the promise was
	// being kept by the library path and broken by the production one. An
	// operator who renamed nothing would boot a node that silently ignored the
	// setting while believing it was enforced, which is worse than a refusal:
	// the whole point of the removed-key list is that it is pre-v1 and the key
	// is renamed BY HAND.
	if err := config.RefuseRemovedKeys(viper.GetViper()); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid configuration: %v\n", err)
		os.Exit(1)
	}

	// Unmarshal config into struct, through the decode the Loader shares, so
	// a bare bootstrap.seed or seed_trust key stays present and is refused.
	// A list the file sets replaces the shipped one whole, as in the Loader.
	config.ReplaceSetLists(viper.GetViper(), cfg)
	if err := bootstrapdecode.Decode(viper.GetViper(), cfg, &cfg.Bootstrap.Seed, &cfg.Bootstrap.SeedTrust); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to unmarshal configuration: %v\n", err)
		os.Exit(1)
	}

	// storage.data_dir is resolved from the --data-dir flag (bound in init),
	// the environment or the config file by now, so this is the one place the
	// WAL directory follows it.
	config.DeriveWALDir(viper.GetViper(), cfg)

	// Parse special environment variables that viper doesn't handle automatically.
	if err := parseSpecialEnvVars(); err != nil {
		fmt.Fprintf(os.Stderr, "Invalid configuration: %v\n", err)
		os.Exit(1)
	}

	// Initialize logger.
	logConfig := logger.LogConfig{
		Level:  cfg.Logging.Level,
		Format: cfg.Logging.Format,
		Output: cfg.Logging.Output,
	}
	if logConfig.Level == "" {
		logConfig.Level = "info"
	}
	if logConfig.Format == "" {
		logConfig.Format = "json"
	}
	if logConfig.Output == "" {
		logConfig.Output = "stdout"
	}
	// --log-file flag overrides Output — redirect to file so the user can
	// tail -f it in realtime. Matches go-qrdb / go-xkms convention.
	if logFile != "" {
		logConfig.Output = "file"
		logConfig.File = logFile
	}

	var err error
	log, err = logger.New(logConfig)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
}

// discoverConfigFile reads the first config file found under names in v's
// config paths. Only a missing file moves the search on: a file that was
// found but cannot be read or parsed returns its error, so a broken file
// (a mis-indented seed_trust, say) cannot be skipped and its settings,
// the bootstrap block included, silently replaced by defaults.
func discoverConfigFile(v *viper.Viper, names []string) (bool, error) {
	for _, name := range names {
		v.SetConfigName(name)
		err := v.ReadInConfig()
		if err == nil {
			return true, nil
		}
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return false, err
		}
	}
	return false, nil
}

// bindEnvVars binds environment variables to config keys.
func bindEnvVars() {
	// The retry behind a parked task's delivery to its forge issue. Bound
	// from pkg/config's own list rather than spelled out here: two viper
	// instances load this daemon, and a key bound in one and not the other
	// is a setting the operator sets and never gets.
	config.BindSDLCEnv(viper.GetViper())
	config.BindSDLCSurfacingEnv(viper.GetViper())
	config.BindSDLCLabelReconcileEnv(viper.GetViper())
	config.BindSDLCWorkerImageEnv(viper.GetViper())
	config.BindSDLCFirstResponderEnv(viper.GetViper())
	config.BindIAMSelfServiceRegistrationEnv(viper.GetViper())
	config.BindIAMScalarEnv(viper.GetViper())

	// Server configuration - nested protocol configs. server.host and the
	// other address keys are bound by bindAddressKeys.
	_ = viper.BindEnv("server.mode")
	// The sealed listeners default to loopback; a container opts in to a
	// published address by environment, with no key in its config file.
	_ = viper.BindEnv("server.sealed_bind_host")
	_ = viper.BindEnv("server.grpc.enabled")
	_ = viper.BindEnv("server.grpc.port")
	_ = viper.BindEnv("server.rest.enabled")
	_ = viper.BindEnv("server.rest.port")
	_ = viper.BindEnv("server.quic.enabled")
	_ = viper.BindEnv("server.quic.port")
	_ = viper.BindEnv("server.mcp.enabled")
	_ = viper.BindEnv("server.mcp.port")
	_ = viper.BindEnv("server.unix.enabled")
	_ = viper.BindEnv("server.unix.socket")
	// Listen host of a sealed node, so one in a container can be unsealed from
	// outside it. AutomaticEnv alone reaches the decode only for a key the
	// file sets.
	_ = viper.BindEnv("server.sealed_bind_host")
	// NOTE: server.shards and server.entity_shard_pins are NOT bound to viper
	// because viper cannot parse comma-separated strings to []uint64 or key:value
	// format to map[string]uint64. These are handled by parseSpecialEnvVars().

	// Server HTTP timeout configuration.
	_ = viper.BindEnv("server.read_timeout")
	_ = viper.BindEnv("server.write_timeout")
	_ = viper.BindEnv("server.idle_timeout")

	// Locked-memory budget, installed by runDaemon before anything allocates.
	_ = viper.BindEnv("server.secure_memory_budget_mib")

	// Raft configuration.
	_ = viper.BindEnv("raft.node_id")
	_ = viper.BindEnv("raft.deployment_id")
	config.BindRaftAddressEnv(viper.GetViper())
	_ = viper.BindEnv("raft.join_addresses")
	// Per-node Raft mTLS material: a replica's certificate differs from its
	// peers', so it arrives by environment even when the file omits the keys.
	_ = viper.BindEnv("raft.tls_cert_file")
	_ = viper.BindEnv("raft.tls_key_file")
	_ = viper.BindEnv("raft.tls_ca_file")

	// Storage configuration.
	_ = viper.BindEnv("storage.backend")
	_ = viper.BindEnv("storage.data_dir")
	_ = viper.BindEnv("storage.wal_dir")

	// Logging configuration.
	_ = viper.BindEnv("logging.level")
	_ = viper.BindEnv("logging.format")
	_ = viper.BindEnv("logging.output")

	// Security configuration.
	_ = viper.BindEnv("security.fips_mode")
	_ = viper.BindEnv("security.tls_enabled")
	_ = viper.BindEnv("security.tls_cert_file")
	_ = viper.BindEnv("security.tls_key_file")
	_ = viper.BindEnv("security.tls_ca_file")
	_ = viper.BindEnv("security.tls_client_auth")

	// Discovery configuration.
	_ = viper.BindEnv("discovery.type")
	_ = viper.BindEnv("discovery.enabled")
	_ = viper.BindEnv("discovery.static_peers")

	// KMS configuration.
	_ = viper.BindEnv("kms.enabled")
	_ = viper.BindEnv("kms.backend")
	_ = viper.BindEnv("kms.enabled_backends")

	// Seal/barrier configuration. Binding seal.strategy lets an operator
	// override the barrier strategy persisted by `quicbaasd init` via the
	// QUICBAAS_SEAL_STRATEGY env var (or a seal.strategy config-file key). When
	// set, runStart marks cfg.Seal.StrategyExplicit so the override wins over
	// the data dir's init marker. See pkg/server/init_marker.go.
	// No seal credential is read from the environment: a node starts under
	// seal.strategy auto and is unsealed by its TPM or over the API.
	_ = viper.BindEnv("seal.enabled")
	_ = viper.BindEnv("seal.strategy")
	_ = viper.BindEnv("seal.threshold")
	_ = viper.BindEnv("seal.total_shares")

	// Raft join mode: QUICBAAS_RAFT_JOIN=true signals that this node is
	// joining an existing cluster rather than bootstrapping a new one.
	// Used for dynamic membership (node4+ joining a running 3-node cluster).
	_ = viper.BindEnv("raft.join")

	// Secrets configuration.
	_ = viper.BindEnv("secrets.enabled")

	// Backup configuration.
	_ = viper.BindEnv("backup.enabled")
	_ = viper.BindEnv("backup.storage_backend")
	_ = viper.BindEnv("backup.default_compression")
	_ = viper.BindEnv("backup.default_encryption")
	_ = viper.BindEnv("backup.encryption_key")
	_ = viper.BindEnv("backup.work_dir")

	// Vector configuration.
	_ = viper.BindEnv("vector.enabled")
	_ = viper.BindEnv("vector.shard_id")

	// TimeSeries configuration.
	_ = viper.BindEnv("timeseries.enabled")
	_ = viper.BindEnv("timeseries.shard_id")
	_ = viper.BindEnv("timeseries.storage_path")

	// Messaging configuration.
	_ = viper.BindEnv("messaging.enabled")
	_ = viper.BindEnv("messaging.buffer_size")
	_ = viper.BindEnv("messaging.dedup_enabled")
	_ = viper.BindEnv("messaging.dedup_window")
	_ = viper.BindEnv("messaging.watch_bridge.enabled")

	// Plugin host configuration.
	_ = viper.BindEnv("plugin_host.enabled")

	// Orchestration configuration.
	_ = viper.BindEnv("orchestration.enabled")

	// Ollama service configuration.
	_ = viper.BindEnv("ollama.enabled")
	_ = viper.BindEnv("ollama.base_url")
	_ = viper.BindEnv("ollama.default_chat_model")
	_ = viper.BindEnv("ollama.default_embedding_model")

	// Embedded agent configuration.
	_ = viper.BindEnv("server.embedded_fleet_node.enabled")
	_ = viper.BindEnv("server.embedded_fleet_node.backends")
	_ = viper.BindEnv("server.embedded_fleet_node.ollama_url")
	_ = viper.BindEnv("server.embedded_fleet_node.host_affinity")
	_ = viper.BindEnv("server.embedded_fleet_node.gpu_available")
	_ = viper.BindEnv("server.embedded_fleet_node.data_dir")
	_ = viper.BindEnv("server.embedded_fleet_node.sandbox_image")
	_ = viper.BindEnv("server.embedded_fleet_node.sandbox_policy")
	_ = viper.BindEnv("server.embedded_fleet_node.image_registry")
	_ = viper.BindEnv("server.embedded_fleet_node.auto_pull")

	// RAG index tools' ingest root (empty: the tools refuse every path).
	_ = viper.BindEnv("rag.ingest_root")
}

// splitEnvList returns the trimmed, non-empty entries of the comma-separated
// environment variable name; it is nil when the variable is unset or blank.
func splitEnvList(name string) []string {
	var entries []string
	for _, e := range strings.Split(os.Getenv(name), ",") {
		if e = strings.TrimSpace(e); e != "" {
			entries = append(entries, e)
		}
	}
	return entries
}

// parseSpecialEnvVars parses environment variables that viper doesn't handle automatically.
// Viper doesn't convert comma-separated strings to []uint64 or key:value format to maps.
func parseSpecialEnvVars() error {
	// Parse QUICBAAS_RAFT_JOIN_ADDRESSES (comma-separated list of peer addresses).
	// Viper does not automatically split a comma-separated string into a []string
	// slice during Unmarshal, so we do it here. Entries may be plain "host:port"
	// or "id=host:port" format; buildClusterMembers filters for the "id=" prefix.
	if addrs := splitEnvList("QUICBAAS_RAFT_JOIN_ADDRESSES"); len(addrs) > 0 {
		cfg.Raft.JoinAddresses = addrs
	}

	// Parse QUICBAAS_RAFT_MEMBER_IDENTITIES ("id=spki:<hex>" entries, comma
	// separated) for the same reason: go-qrdb admits a Raft member by identity.
	if ids := splitEnvList("QUICBAAS_RAFT_MEMBER_IDENTITIES"); len(ids) > 0 {
		cfg.Raft.MemberIdentities = ids
	}

	// Viper does not parse duration strings from env vars without an explicit
	// decode hook, and the shard lists are not in a form it can decode, so
	// these are parsed here. A malformed value fails startup with a typed
	// error naming the variable rather than being silently dropped.
	return errors.Join(
		config.EnvDuration("QUICBAAS_SERVER_WRITE_TIMEOUT", &cfg.Server.WriteTimeout),
		config.EnvDuration("QUICBAAS_SERVER_READ_TIMEOUT", &cfg.Server.ReadTimeout),
		config.EnvDuration("QUICBAAS_SERVER_IDLE_TIMEOUT", &cfg.Server.IdleTimeout),
		envShards("QUICBAAS_SERVER_SHARDS", &cfg.Server.Shards),
		envEntityShardPins("QUICBAAS_SERVER_ENTITY_SHARD_PINS", &cfg.Server.EntityShardPins),
		config.EnvBool("QUICBAAS_ENABLE_SCHEDULER", &cfg.Scheduler.Enabled),
		config.EnvBool("QUICBAAS_TIMESERIES_ENABLED", &cfg.TimeSeries.Enabled),
		config.EnvBool("QUICBAAS_VECTOR_ENABLED", &cfg.Vector.Enabled),
		config.EnvBool("QUICBAAS_BACKUP_ENABLED", &cfg.Backup.Enabled),
		config.EnvBool("QUICBAAS_OBJECTSTORAGE_ENABLED", &cfg.ObjectStorage.Enabled),
	)
}

// envShards sets *dst from the named variable, a comma-separated list of
// shard IDs. Blank entries are skipped.
func envShards(name string, dst *[]uint64) error {
	val := os.Getenv(name)
	if val == "" {
		return nil
	}
	shards := make([]uint64, 0, strings.Count(val, ",")+1)
	for _, p := range strings.Split(val, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		id, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return &config.InvalidEnvValueError{Name: name, Value: val, Kind: "shard ID list"}
		}
		shards = append(shards, id)
	}
	*dst = shards
	return nil
}

// envEntityShardPins sets *dst from the named variable, a comma-separated
// list of entityType:shardID pairs. Blank entries are skipped.
func envEntityShardPins(name string, dst *map[string]uint64) error {
	val := os.Getenv(name)
	if val == "" {
		return nil
	}
	pins := make(map[string]uint64)
	for _, pair := range strings.Split(val, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		entityType, shardIDStr, ok := strings.Cut(pair, ":")
		if !ok {
			return &config.InvalidEnvValueError{Name: name, Value: val, Kind: "entity shard pin list (entityType:shardID)"}
		}
		shardID, err := strconv.ParseUint(strings.TrimSpace(shardIDStr), 10, 64)
		if err != nil {
			return &config.InvalidEnvValueError{Name: name, Value: val, Kind: "entity shard pin list (entityType:shardID)"}
		}
		pins[strings.TrimSpace(entityType)] = shardID
	}
	*dst = pins
	return nil
}

// runStart handles the 'start' command - local PebbleDB mode.
func runStart(cmd *cobra.Command, args []string) error {
	// Use standalone mode with PebbleDB backend (no Raft consensus).
	cfg.Server.Mode = config.ServerModeStandalone
	cfg.Storage.Backend = config.StorageBackendPebble
	applyServerFlags(cmd)
	applySealOverride()
	return runDaemon("local")
}

// applySealOverride records whether the operator explicitly supplied a seal
// strategy via config file or environment. When viper reports seal.strategy as
// set, cfg.Seal.StrategyExplicit is flipped on so the configured strategy wins
// over any barrier strategy persisted by `quicbaasd init` in the data dir
// (resolveBarrierStrategy precedence). When unset, the persisted init strategy
// remains authoritative for an already-initialised data dir.
func applySealOverride() {
	if viper.IsSet("seal.strategy") {
		cfg.Seal.StrategyExplicit = true
	}
}

// runNode handles the 'node' command - multi-node Raft cluster.
func runNode(cmd *cobra.Command, args []string) error {
	// Use cluster mode for distributed Raft consensus with PebbleDB storage.
	// Mode determines Raft usage, backend determines storage engine.
	cfg.Server.Mode = config.ServerModeCluster
	cfg.Storage.Backend = config.StorageBackendPebble
	applyServerFlags(cmd)
	if err := applyRaftFlags(cmd, os.Hostname); err != nil {
		return err
	}

	// Configure discovery.
	cfg.Discovery.Enabled = true
	if cmd.Flags().Changed("discovery") {
		cfg.Discovery.Type = discoveryType
	} else if cfg.Discovery.Type == "" {
		cfg.Discovery.Type = "multicast" // Neither the flag nor the configuration names one.
	}

	// Handle static discovery join addresses.
	if cfg.Discovery.Type == "static" && cmd.Flags().Changed("join-addresses") {
		cfg.Discovery.StaticPeers = strings.Split(joinAddresses, ",")
	}

	applySealOverride()
	return runDaemon("node")
}

// runCluster handles the 'cluster' command - single-node Raft cluster.
func runCluster(cmd *cobra.Command, args []string) error {
	// Use cluster mode for single-node Raft cluster with PebbleDB storage.
	// Mode determines Raft usage, backend determines storage engine.
	cfg.Server.Mode = config.ServerModeCluster
	cfg.Storage.Backend = config.StorageBackendPebble
	applyServerFlags(cmd)
	if err := applyRaftFlags(cmd, os.Hostname); err != nil {
		return err
	}

	// Single-node Raft cluster doesn't need discovery.
	cfg.Discovery.Enabled = false

	applySealOverride()
	return runDaemon("cluster")
}

// applyServerFlags applies common server flags to config.
func applyServerFlags(cmd *cobra.Command) {
	if cmd.Flags().Changed("unix-socket") {
		cfg.Server.Unix.Socket = unixSocket
		cfg.Server.Unix.Enabled = unixSocket != ""
	}
	if cmd.Flags().Changed("http-port") {
		cfg.Server.REST.Port = httpPort
		cfg.Server.REST.Enabled = httpPort > 0
	}
	if cmd.Flags().Changed("http-address") {
		cfg.Server.Host = httpAddress
	}
	if cmd.Flags().Changed("grpc-port") {
		cfg.Server.GRPC.Port = grpcPort
		cfg.Server.GRPC.Enabled = grpcPort > 0
	}
	if cmd.Flags().Changed("data-dir") {
		// storage.wal_dir was already derived from this value in initConfig,
		// where the flag reaches the config through its viper binding.
		cfg.Storage.DataDir = dataDir
	}

	// Apply embedded agent flags.
	if cmd.Flags().Changed("embedded-fleet-node") {
		cfg.Server.EmbeddedFleetNode.Enabled = embeddedFleetNodeEnabled
	}
	if cmd.Flags().Changed("embedded-fleet-node-backend") {
		cfg.Server.EmbeddedFleetNode.Backends = embeddedFleetNodeBackends
	}
	if cmd.Flags().Changed("embedded-fleet-node-ollama-url") {
		cfg.Server.EmbeddedFleetNode.OllamaURL = embeddedFleetNodeOllamaURL
	}
	if cmd.Flags().Changed("embedded-fleet-node-host-affinity") {
		cfg.Server.EmbeddedFleetNode.HostAffinity = embeddedFleetNodeHostAffinity
	}
	if cmd.Flags().Changed("embedded-fleet-node-gpu") {
		cfg.Server.EmbeddedFleetNode.GPUAvailable = embeddedFleetNodeGPU
	}
	if cmd.Flags().Changed("embedded-fleet-node-sandbox-image") {
		cfg.Server.EmbeddedFleetNode.SandboxImage = embeddedFleetNodeSandboxImage
	}
	if cmd.Flags().Changed("embedded-fleet-node-sandbox-policy") {
		cfg.Server.EmbeddedFleetNode.SandboxPolicy = embeddedFleetNodeSandboxPolicy
	}
	if cmd.Flags().Changed("embedded-fleet-node-sandbox-network") {
		cfg.Server.EmbeddedFleetNode.SandboxNetwork = embeddedFleetNodeSandboxNet
	}
	if cmd.Flags().Changed("embedded-fleet-node-auto-pull") {
		cfg.Server.EmbeddedFleetNode.AutoPull = embeddedFleetNodeAutoPull
	}
	if cmd.Flags().Changed("embedded-fleet-node-data-dir") {
		cfg.Server.EmbeddedFleetNode.DataDir = embeddedFleetNodeDataDir
	} else if cfg.Server.EmbeddedFleetNode.DataDir == "" {
		// Default data dir for embedded agent: <storage.data_dir>/embedded-agent
		cfg.Server.EmbeddedFleetNode.DataDir = cfg.Storage.DataDir + "/embedded-agent"
	}
}

// applyRaftFlags applies the Raft flags over the file and environment layers
// already in cfg (flags > env > file > defaults). hostname resolves the
// advertised host when --raft-port is given and no layer set
// raft.raft_address; the daemon passes os.Hostname.
func applyRaftFlags(cmd *cobra.Command, hostname func() (string, error)) error {
	flags := cmd.Flags()
	if flags.Changed("node-id") {
		cfg.Raft.NodeID = nodeID
	}
	// Each flag overrides only its own key, so a flag never wipes a key the
	// file or environment set and the flag does not name.
	if flags.Changed("raft-listen-host") {
		cfg.Raft.ListenHost = raftListenHost
	}
	if flags.Changed("raft-listen-address") {
		cfg.Raft.ListenAddress = raftListenAddress
	}
	if raftAddress != "" {
		cfg.Raft.RaftAddress = raftAddress
		return nil
	}
	if !flags.Changed("raft-port") {
		return nil
	}

	// --raft-port alone moves the port and keeps every configured host.
	port := strconv.Itoa(raftPort)
	advertisedHost, err := advertisedRaftHost(hostname)
	if err != nil {
		return err
	}
	cfg.Raft.RaftAddress = net.JoinHostPort(advertisedHost, port)
	// An unset listen address is derived from the advertised port, so only an
	// explicit one needs its port moved.
	if cfg.Raft.ListenAddress != "" && !flags.Changed("raft-listen-address") {
		listenHost, err := raftAddressHost("raft.listen_address", cfg.Raft.ListenAddress)
		if err != nil {
			return err
		}
		cfg.Raft.ListenAddress = net.JoinHostPort(listenHost, port)
	}
	return nil
}

// advertisedRaftHost returns the host --raft-port advertises: the host of
// raft.raft_address when the file or environment set it, otherwise this
// machine's hostname. A hostname that cannot be resolved is a configuration
// error, never a fallback to an address peers cannot reach.
func advertisedRaftHost(hostname func() (string, error)) (string, error) {
	if viper.IsSet("raft.raft_address") {
		return raftAddressHost("raft.raft_address", cfg.Raft.RaftAddress)
	}
	host, err := hostname()
	if err != nil {
		return "", &RaftHostnameError{Cause: err}
	}
	if host == "" {
		return "", &RaftHostnameError{}
	}
	return host, nil
}

// raftAddressHost returns the host of a configured host:port Raft address.
func raftAddressHost(key, addr string) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", &RaftAddressFlagError{Key: key, Address: addr, Cause: err}
	}
	return host, nil
}

// prepareDaemon performs pre-server startup tasks: logging configuration details,
// validating routing config, and creating required directories. This is separated
// from runDaemon to allow unit testing of the startup logic without starting a
// real server that blocks indefinitely.
func prepareDaemon(modeName string) error {
	// Log startup information.
	log.Info("Starting QuicBaaS daemon")
	log.Infof("Version: %s", version.Full())
	log.Infof("Mode: %s", modeName)
	log.Infof("Server mode: %s", cfg.Server.Mode)
	log.Infof("Storage backend: %s", cfg.Storage.Backend)
	log.Infof("Data directory: %s", cfg.Storage.DataDir)

	if cfg.Server.Unix.Enabled {
		log.Infof("Unix socket: %s", cfg.Server.Unix.Socket)
	}

	// Log Raft info if in cluster mode
	if cfg.Server.Mode == config.ServerModeCluster || cfg.Server.Mode == config.ServerModeDevCluster {
		log.Infof("Node ID: %d", cfg.Raft.NodeID)
		log.Infof("Raft address: %s", cfg.Raft.RaftAddress)
	}

	if cfg.Server.GRPC.Enabled {
		log.Infof("gRPC TCP port: %d", cfg.Server.GRPC.Port)
	}
	if cfg.Server.REST.Enabled {
		log.Infof("HTTP REST port: %d", cfg.Server.REST.Port)
	}

	if cfg.Discovery.Enabled {
		log.Infof("Discovery: %s", cfg.Discovery.Type)
	}

	if fipsMode {
		log.Info("FIPS 140-3 mode: enabled")
	}

	// Validate routing configuration early - before creating server.
	// This ensures invalid entity shard pins are rejected at startup.
	if err := validateRoutingConfig(cfg.Server.Shards, cfg.Server.EntityShardPins); err != nil {
		return &dberrors.WrappedMessageError{Message: "invalid routing config", Cause: err}
	}

	// Create data directory if it doesn't exist.
	if err := os.MkdirAll(cfg.Storage.DataDir, 0o755); err != nil { // #nosec G301 -- 0755 is the daemon long-standing data-directory mode; tightening it to 0750 is deployment-visible and is an owner decision, not a lint fix.
		return &dberrors.WrappedMessageError{Message: "failed to create data directory", Cause: err}
	}

	// Create Unix socket directory if needed.
	if cfg.Server.Unix.Enabled {
		socketDir := getSocketDir(cfg.Server.Unix.Socket)
		if socketDir != "" {
			if err := os.MkdirAll(socketDir, 0o755); err != nil { // #nosec G301 -- clients running under another uid need traverse on this directory to reach the socket; the socket own mode is the access control.
				return &dberrors.WrappedMessageError{Message: "failed to create socket directory", Cause: err}
			}
		}
	}

	return nil
}

// newDaemonServer builds the server runDaemon runs. It is a package variable
// so a test can see the options runDaemon passes without starting a node.
var newDaemonServer = server.NewServer

// runDaemon runs the daemon with the configured storage backend.
func runDaemon(modeName string) error {
	// The bootstrap block is checked before anything else, before
	// prepareDaemon creates the data and socket directories and before
	// config.Validate probes storage: a node refusing its configured seed
	// writes nothing (docs/SPEC.md, bootstrap.seed).
	if err := seedguard.CheckStartup(cfg.Bootstrap.Seed, cfg.Bootstrap.SeedTrust); err != nil {
		log.WithError(err).Error("Invalid configuration")
		return &OpError{Op: "start: check bootstrap", Cause: err}
	}

	// Install the process-wide locked-memory budget first, before anything
	// below can allocate protected memory and lazily install a default.
	budget, err := installSecureMemoryBudget(cfg.Server.SecureMemoryBudgetMiB)
	if err != nil {
		log.WithError(err).Error("Failed to install the secure memory budget")
		return err
	}
	log.Infof("Secure memory budget: %d bytes (%s)", budget.bytes, budget.source)

	// Perform pre-server startup tasks.
	if err := prepareDaemon(modeName); err != nil {
		return err
	}

	// Refuse to start on an invalid configuration. This is the boot-time
	// compliance gate: a fail-open posture (require_authz=false with network
	// transports enabled and no insecure_dev_mode acknowledgment) or any other
	// invalid configuration must prevent the daemon from starting.
	if err := config.Validate(cfg); err != nil {
		log.WithError(err).Error("Invalid configuration")
		return err
	}

	// Create the server. The daemon reads no seal credential: a go-quicbaas
	// node has no credential file and no environment variable for the seal
	// (docs/SPEC.md, node-package). Under seal.strategy auto a node with a
	// TPM or a virtual TPM unseals with no person; a node with neither
	// starts sealed and is unsealed over the API (the sealed window).
	srv, err := newDaemonServer(cfg)
	if err != nil {
		log.WithError(err).Error("Failed to create server")
		return err
	}

	// Set up signal handling for graceful shutdown.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Start server in background.
	errChan := make(chan error, 1)
	go func() {
		if err := srv.Start(); err != nil {
			errChan <- err
		}
	}()

	// Wait for shutdown signal or error.
	select {
	case sig := <-sigChan:
		log.Infof("Received signal %v, initiating shutdown...", sig)
	case err := <-errChan:
		log.WithError(err).Error("Server error")
		// A start that failed after the embedded node was built still holds
		// the node and its process slot: shut the server down so the
		// process can run a node again, and report the start error.
		startShutdownCtx, startCancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		defer startCancel()
		if shutdownErr := srv.Shutdown(startShutdownCtx); shutdownErr != nil {
			log.WithError(shutdownErr).Error("Shutdown after failed start")
			return errors.Join(err, shutdownErr)
		}
		return err
	}

	// Graceful shutdown.
	log.Info("Performing graceful shutdown...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.WithError(err).Error("Shutdown error")
		// Flush coverage even on a failed shutdown so the integration-coverage
		// pipeline still captures the daemon-boot profile (no-op in production).
		flushCoverage()
		return err
	}

	// Clean up Unix socket file.
	if cfg.Server.Unix.Enabled && cfg.Server.Unix.Socket != "" {
		_ = os.Remove(cfg.Server.Unix.Socket)
	}

	// Flush the Go coverage profile to GOCOVERDIR (no-op in production builds).
	// Done after Shutdown so the shutdown code paths are included in the profile.
	flushCoverage()

	log.Info("QuicBaaS daemon shutdown complete")
	return nil
}

// validateRoutingConfig validates that all entity shard pins reference valid shards.
// This is called early in startup to fail fast on invalid configuration.
func validateRoutingConfig(shards []uint64, pins map[string]uint64) error {
	if len(pins) == 0 {
		return nil
	}
	shardSet := make(map[uint64]struct{}, len(shards))
	for _, s := range shards {
		shardSet[s] = struct{}{}
	}
	for entityType, shardID := range pins {
		if _, ok := shardSet[shardID]; !ok {
			return &dberrors.MessageError{
				Message: "entity " + entityType + " pinned to shard " + strconv.FormatUint(shardID, 10) + " which is not in configured shards",
			}
		}
	}
	return nil
}

// getSocketDir returns the directory portion of a socket path.
func getSocketDir(socketPath string) string {
	for i := len(socketPath) - 1; i >= 0; i-- {
		if socketPath[i] == '/' {
			return socketPath[:i]
		}
	}
	return ""
}

func main() {
	os.Exit(run())
}

// run executes the root command and returns the process exit code. main must
// not call os.Exit itself: os.Exit skips deferred calls, and the deferred
// secure.WipeAll below is what wipes locked memory on every orderly exit.
func run() int {
	// quicbaasd owns its own signal handling: runDaemon registers
	// SIGINT/SIGTERM and drives Server.Shutdown, which closes the embedded
	// qrdb node and therefore its PebbleDB. The secure subsystem installs no
	// signal handler (its memguard-era CatchInterrupt hard os.Exit(1)ed from
	// inside the handler, beat the graceful shutdown and dropped every
	// unflushed PebbleDB write); it only needs WipeAll deferred here, which
	// destroys every live enclave and the process sealer on the way out.
	//
	// In coverage builds, flush the Go coverage profile on SIGINT/SIGTERM.
	// No-op in production builds.
	setupCoverageSignalHook()
	defer func() {
		if remaining, err := secure.WipeAll(); err != nil || remaining != 0 {
			fmt.Fprintf(os.Stderr, "quicbaasd: secure.WipeAll: %d enclaves still held: %v\n", remaining, err)
		}
	}()

	if err := rootCmd.Execute(); err != nil {
		return 1
	}
	return 0
}
