# Configuration reference

> **Status: NORMATIVE** · Last verified: 2026-12-23

Every key of the `Config` struct in `pkg/config`, the struct `quicbaasd` loads at start. Types are Go types; a duration takes a Go duration string such as `30s` or `5m`.

## How the configuration is loaded

1. The loader starts from `DefaultConfig()`. The **Default** column is the value it sets; an empty cell is the Go zero value (`false`, `0`, `""`, empty list). Some components substitute their own value for a zero at run time.
2. It reads one YAML file: the path given to `--config`, or else the first `quicbaas.yaml` or `config.yaml` found in `/etc/quicbaas`, `$HOME/.quicbaas` and `.`. No file found means defaults; a file that exists but cannot be read or parsed stops the start.
3. Environment variables override the file. A variable is `QUICBAAS_` followed by the key in upper case with `.` replaced by `_`.
   - A name without a mark is read even when the file does not set the key.
   - A name marked ¹ is read only when the file sets the key.
   - The marks describe `quicbaasd`. A program that embeds the node and loads its file with `config.Load` reads a different set of variables without the file key: the keys `config.Loader` binds and the variables its `applyEnvironmentOverrides` reads.
   - A key marked — has no variable of its own. A map or a list of objects comes from the file: a variable named after a whole map makes the loader drop the entries the file sets, and one named after a list of objects that the file sets stops the start. A single value inside a map entry that the file sets (`<name>`) can still be overridden, with the entry name in upper case in the variable name; a value inside a list (`[]`) cannot.
4. `TLS` cannot be turned off: the loader sets `security.tls_enabled` to `true` after decoding, and the key is not read from the file.
5. When the file or environment sets `storage.data_dir` and not `storage.wal_dir`, `storage.wal_dir` becomes `<data_dir>/wal`.
6. A removed key is refused by name, and the start stops.
7. `quicbaasd` then validates the configuration (`config.Validate`) and refuses to start on an error.

Key ² marks a field that carries no `mapstructure` tag and whose `yaml` name differs from its Go name. The loader reads it under the lower-cased Go field name shown (for example `kms.software.keydir`); the `yaml` tag on the field (`key_dir`) is not read.

### Variables that do not follow the key name

| Variable | Sets | Read by |
|---|---|---|
| `QUICBAAS_ENABLE_SCHEDULER` | `scheduler.enabled` | `quicbaasd` and `config.Load` |
| `QUICBAAS_OBJECTSTORAGE_ENABLED` | `object_storage.enabled` | `quicbaasd` and `config.Load` |
| `QUICBAAS_DEVCLUSTER_HOST` | `devcluster.host` | `config.Load` |

The structs `InferenceConfig`, `ObjectStoreFullConfig`, `NodeObjectStorageConfig` and `ShardConfig` in `pkg/config` are not part of `Config`; the daemon file does not set them.

The `trust` block is the `Config` of `sdk/go/xkms/trust/resolver`; its keys are defined there.

### Keys the daemon accepts and does not use

The loader reads these keys and `quicbaasd` does not pass them on, so setting them changes nothing in the running node:

- `raft.election_rtt`, `raft.heartbeat_rtt`, `raft.rtt_millisecond`, `raft.snapshot_entries`, `raft.compaction_overhead`, `raft.request_timeout`, `raft.mutual_tls`, `raft.max_in_mem_log_size`, `raft.max_send_queue_size`, `raft.max_receive_queue_size`, `raft.max_snapshot_send_bps`, `raft.max_snapshot_recv_bps`, `raft.notify_commit`, `raft.enable_metrics`, `raft.write_mode`, `raft.batch_max_size`, `raft.batch_flush_interval`, `raft.enable_bootstrap`, `raft.bootstrap_timeout`, `raft.leader_wait_timeout`, `raft.join_timeout` and `raft.min_nodes`;
- every `storage` key except `storage.backend` and `storage.data_dir`;
- every `security.authorization` key;
- `cache.write_through` and every `cache.l2_*` key.

`server.max_connections`, `server.read_timeout`, `server.write_timeout` and `server.idle_timeout` apply only to the REST listener that answers while the node is sealed.

## Keys

### server

| Key | Type | Default | Environment |
|---|---|---|---|
| `server.mode` | `string` |  | `QUICBAAS_SERVER_MODE` |
| `server.host` | `string` | `"127.0.0.1"` | `QUICBAAS_SERVER_HOST` |
| `server.expose_shard_header` | `bool` | `true` | `QUICBAAS_SERVER_EXPOSE_SHARD_HEADER` ¹ |
| `server.trusted_proxies` | `[]string` |  | `QUICBAAS_SERVER_TRUSTED_PROXIES` ¹ |
| `server.sealed_bind_host` | `string` | `"127.0.0.1"` | `QUICBAAS_SERVER_SEALED_BIND_HOST` ¹ |
| `server.additional_san_dns` | `[]string` |  | `QUICBAAS_SERVER_ADDITIONAL_SAN_DNS` ¹ |
| `server.additional_san_ips` | `[]string` |  | `QUICBAAS_SERVER_ADDITIONAL_SAN_IPS` ¹ |
| `server.embedded` | `bool` | `false` | `QUICBAAS_SERVER_EMBEDDED` ¹ |
| `server.embedded_fleet_node.enabled` | `bool` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_ENABLED` |
| `server.embedded_fleet_node.backends` | `[]string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_BACKENDS` |
| `server.embedded_fleet_node.ollama_url` | `string` | `"http://localhost:11434"` | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_OLLAMA_URL` |
| `server.embedded_fleet_node.host_affinity` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_HOST_AFFINITY` |
| `server.embedded_fleet_node.gpu_available` | `bool` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_GPU_AVAILABLE` |
| `server.embedded_fleet_node.data_dir` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_DATA_DIR` |
| `server.embedded_fleet_node.sandbox_policy` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_POLICY` |
| `server.embedded_fleet_node.sandbox_network` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_NETWORK` ¹ |
| `server.embedded_fleet_node.sandbox_cap_add` | `[]string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_CAP_ADD` ¹ |
| `server.embedded_fleet_node.sandbox_pids_limit` | `int64` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_PIDS_LIMIT` ¹ |
| `server.embedded_fleet_node.sandbox_ulimits` | `[]string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_ULIMITS` ¹ |
| `server.embedded_fleet_node.sandbox_image` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_SANDBOX_IMAGE` |
| `server.embedded_fleet_node.image_map` | `map[string]string` |  | — |
| `server.embedded_fleet_node.image_registry` | `string` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_IMAGE_REGISTRY` |
| `server.embedded_fleet_node.auto_pull` | `bool` |  | `QUICBAAS_SERVER_EMBEDDED_FLEET_NODE_AUTO_PULL` |
| `server.grpc.enabled` | `bool` | `true` | `QUICBAAS_SERVER_GRPC_ENABLED` |
| `server.grpc.port` | `int` | `9443` | `QUICBAAS_SERVER_GRPC_PORT` |
| `server.grpc.bind_address` | `string` |  | `QUICBAAS_SERVER_GRPC_BIND_ADDRESS` ¹ |
| `server.rest.enabled` | `bool` | `true` | `QUICBAAS_SERVER_REST_ENABLED` |
| `server.rest.port` | `int` | `8443` | `QUICBAAS_SERVER_REST_PORT` |
| `server.rest.bind_address` | `string` |  | `QUICBAAS_SERVER_REST_BIND_ADDRESS` ¹ |
| `server.rest.rate_limit` | `int` |  | `QUICBAAS_SERVER_REST_RATE_LIMIT` ¹ |
| `server.mcp.enabled` | `bool` | `true` | `QUICBAAS_SERVER_MCP_ENABLED` |
| `server.mcp.port` | `int` | `11443` | `QUICBAAS_SERVER_MCP_PORT` |
| `server.mcp.authorization.enabled` | `bool` | `true` | `QUICBAAS_SERVER_MCP_AUTHORIZATION_ENABLED` ¹ |
| `server.mcp.authorization.resource_uri` | `string` |  | `QUICBAAS_SERVER_MCP_AUTHORIZATION_RESOURCE_URI` ¹ |
| `server.mcp.authorization.authorization_servers` | `[]string` |  | `QUICBAAS_SERVER_MCP_AUTHORIZATION_AUTHORIZATION_SERVERS` ¹ |
| `server.mcp.authorization.resource_documentation` | `string` |  | `QUICBAAS_SERVER_MCP_AUTHORIZATION_RESOURCE_DOCUMENTATION` ¹ |
| `server.mcp.authorization.require_https_redirects` | `bool` | `true` | `QUICBAAS_SERVER_MCP_AUTHORIZATION_REQUIRE_HTTPS_REDIRECTS` ¹ |
| `server.mcp.dynamic_registration.enabled` | `bool` | `true` | `QUICBAAS_SERVER_MCP_DYNAMIC_REGISTRATION_ENABLED` ¹ |
| `server.mcp.dynamic_registration.require_initial_access_token` | `bool` |  | `QUICBAAS_SERVER_MCP_DYNAMIC_REGISTRATION_REQUIRE_INITIAL_ACCESS_TOKEN` ¹ |
| `server.mcp.bind_address` | `string` |  | `QUICBAAS_SERVER_MCP_BIND_ADDRESS` ¹ |
| `server.unix.enabled` | `bool` | `true` | `QUICBAAS_SERVER_UNIX_ENABLED` |
| `server.unix.socket` | `string` | `$HOME/quicbaas.sock` (`./quicbaas.sock` without a home directory) | `QUICBAAS_SERVER_UNIX_SOCKET` |
| `server.unix.bind_address` | `string` |  | `QUICBAAS_SERVER_UNIX_BIND_ADDRESS` ¹ |
| `server.acme.allow_private_challenge_targets` | `bool` |  | `QUICBAAS_SERVER_ACME_ALLOW_PRIVATE_CHALLENGE_TARGETS` ¹ |
| `server.secure_memory_budget_mib` | `int64` |  | `QUICBAAS_SERVER_SECURE_MEMORY_BUDGET_MIB` |
| `server.read_timeout` | `time.Duration` | 30s | `QUICBAAS_SERVER_READ_TIMEOUT` |
| `server.write_timeout` | `time.Duration` | 30s | `QUICBAAS_SERVER_WRITE_TIMEOUT` |
| `server.idle_timeout` | `time.Duration` | 60s | `QUICBAAS_SERVER_IDLE_TIMEOUT` |
| `server.shutdown_timeout` | `time.Duration` | 30s | `QUICBAAS_SERVER_SHUTDOWN_TIMEOUT` ¹ |
| `server.max_connections` | `int` | `1000` | `QUICBAAS_SERVER_MAX_CONNECTIONS` ¹ |
| `server.shards` | `[]uint64` |  | `QUICBAAS_SERVER_SHARDS` |
| `server.entity_shard_pins` | `map[string]uint64` |  | `QUICBAAS_SERVER_ENTITY_SHARD_PINS` |

### devcluster

| Key | Type | Default | Environment |
|---|---|---|---|
| `devcluster.host` | `string` |  | `QUICBAAS_DEVCLUSTER_HOST` ¹ |
| `devcluster.node_count` | `int` |  | `QUICBAAS_DEVCLUSTER_NODE_COUNT` ¹ |
| `devcluster.data_dir` | `string` |  | `QUICBAAS_DEVCLUSTER_DATA_DIR` ¹ |
| `devcluster.base_ports.grpc` | `int` |  | `QUICBAAS_DEVCLUSTER_BASE_PORTS_GRPC` ¹ |
| `devcluster.base_ports.rest` | `int` |  | `QUICBAAS_DEVCLUSTER_BASE_PORTS_REST` ¹ |
| `devcluster.base_ports.mcp` | `int` |  | `QUICBAAS_DEVCLUSTER_BASE_PORTS_MCP` ¹ |
| `devcluster.base_ports.raft` | `int` |  | `QUICBAAS_DEVCLUSTER_BASE_PORTS_RAFT` ¹ |
| `devcluster.unix_socket_pattern` | `string` |  | `QUICBAAS_DEVCLUSTER_UNIX_SOCKET_PATTERN` ¹ |

### raft

| Key | Type | Default | Environment |
|---|---|---|---|
| `raft.node_id` | `uint64` | `1` | `QUICBAAS_RAFT_NODE_ID` |
| `raft.deployment_id` | `uint64` |  | `QUICBAAS_RAFT_DEPLOYMENT_ID` |
| `raft.election_rtt` | `uint64` | `10` | `QUICBAAS_RAFT_ELECTION_RTT` ¹ |
| `raft.heartbeat_rtt` | `uint64` | `1` | `QUICBAAS_RAFT_HEARTBEAT_RTT` ¹ |
| `raft.snapshot_entries` | `uint64` | `10000` | `QUICBAAS_RAFT_SNAPSHOT_ENTRIES` ¹ |
| `raft.compaction_overhead` | `uint64` | `5000` | `QUICBAAS_RAFT_COMPACTION_OVERHEAD` ¹ |
| `raft.request_timeout` | `time.Duration` | 5s | `QUICBAAS_RAFT_REQUEST_TIMEOUT` ¹ |
| `raft.rtt_millisecond` | `uint64` | `200` | `QUICBAAS_RAFT_RTT_MILLISECOND` ¹ |
| `raft.raft_address` | `string` | `"127.0.0.1:63000"` | `QUICBAAS_RAFT_RAFT_ADDRESS` |
| `raft.join_addresses` | `[]string` |  | `QUICBAAS_RAFT_JOIN_ADDRESSES` |
| `raft.member_identities` | `[]string` |  | `QUICBAAS_RAFT_MEMBER_IDENTITIES` |
| `raft.listen_address` | `string` |  | `QUICBAAS_RAFT_LISTEN_ADDRESS` |
| `raft.listen_host` | `string` |  | `QUICBAAS_RAFT_LISTEN_HOST` |
| `raft.mutual_tls` | `bool` | `true` | `QUICBAAS_RAFT_MUTUAL_TLS` ¹ |
| `raft.max_in_mem_log_size` | `uint64` | 64 MiB (67108864) | `QUICBAAS_RAFT_MAX_IN_MEM_LOG_SIZE` ¹ |
| `raft.max_send_queue_size` | `uint64` | `1024` | `QUICBAAS_RAFT_MAX_SEND_QUEUE_SIZE` ¹ |
| `raft.max_receive_queue_size` | `uint64` | `1024` | `QUICBAAS_RAFT_MAX_RECEIVE_QUEUE_SIZE` ¹ |
| `raft.max_snapshot_send_bps` | `uint64` |  | `QUICBAAS_RAFT_MAX_SNAPSHOT_SEND_BPS` ¹ |
| `raft.max_snapshot_recv_bps` | `uint64` |  | `QUICBAAS_RAFT_MAX_SNAPSHOT_RECV_BPS` ¹ |
| `raft.notify_commit` | `bool` | `true` | `QUICBAAS_RAFT_NOTIFY_COMMIT` ¹ |
| `raft.enable_metrics` | `bool` | `true` | `QUICBAAS_RAFT_ENABLE_METRICS` ¹ |
| `raft.write_mode` | `string` |  | `QUICBAAS_RAFT_WRITE_MODE` ¹ |
| `raft.batch_max_size` | `int` |  | `QUICBAAS_RAFT_BATCH_MAX_SIZE` ¹ |
| `raft.batch_flush_interval` | `time.Duration` |  | `QUICBAAS_RAFT_BATCH_FLUSH_INTERVAL` ¹ |
| `raft.enable_bootstrap` | `bool` | `true` | `QUICBAAS_RAFT_ENABLE_BOOTSTRAP` ¹ |
| `raft.bootstrap_timeout` | `time.Duration` |  | `QUICBAAS_RAFT_BOOTSTRAP_TIMEOUT` ¹ |
| `raft.leader_wait_timeout` | `time.Duration` |  | `QUICBAAS_RAFT_LEADER_WAIT_TIMEOUT` ¹ |
| `raft.join_timeout` | `time.Duration` |  | `QUICBAAS_RAFT_JOIN_TIMEOUT` ¹ |
| `raft.min_nodes` | `int` |  | `QUICBAAS_RAFT_MIN_NODES` ¹ |
| `raft.join` | `bool` |  | `QUICBAAS_RAFT_JOIN` |
| `raft.tls_cert_file` | `string` |  | `QUICBAAS_RAFT_TLS_CERT_FILE` |
| `raft.tls_key_file` | `string` |  | `QUICBAAS_RAFT_TLS_KEY_FILE` |
| `raft.tls_ca_file` | `string` |  | `QUICBAAS_RAFT_TLS_CA_FILE` |
| `raft.raft_enrollment.trust_domain` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_TRUST_DOMAIN` ¹ |
| `raft.raft_enrollment.key_backend` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_KEY_BACKEND` ¹ |
| `raft.raft_enrollment.advertise_noise_port` | `int` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ADVERTISE_NOISE_PORT` |
| `raft.raft_enrollment.bootstrap.noise_key` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_NOISE_KEY` ¹ |
| `raft.raft_enrollment.bootstrap.noise_addr` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_NOISE_ADDR` ¹ |
| `raft.raft_enrollment.bootstrap.spki_pin` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_SPKI_PIN` ¹ |
| `raft.raft_enrollment.bootstrap.server_addr` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_SERVER_ADDR` ¹ |
| `raft.raft_enrollment.bootstrap.dane_dns` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_DANE_DNS` ¹ |
| `raft.raft_enrollment.bootstrap.dane_dot` | `bool` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_DANE_DOT` ¹ |
| `raft.raft_enrollment.bootstrap.direct_url` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_BOOTSTRAP_DIRECT_URL` ¹ |
| `raft.raft_enrollment.acme.enabled` | `bool` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ACME_ENABLED` ¹ |
| `raft.raft_enrollment.acme.directory_url` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ACME_DIRECTORY_URL` ¹ |
| `raft.raft_enrollment.acme.challenge_port` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_ACME_CHALLENGE_PORT` |
| `raft.raft_enrollment.cluster_ca_cn` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_CLUSTER_CA_CN` ¹ |
| `raft.raft_enrollment.ca_key_protection` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_CA_KEY_PROTECTION` ¹ |
| `raft.raft_enrollment.ca_key_passphrase` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_CA_KEY_PASSPHRASE` ¹ |
| `raft.raft_enrollment.ca_key_strategy` | `string` |  | `QUICBAAS_RAFT_RAFT_ENROLLMENT_CA_KEY_STRATEGY` ¹ |

### storage

| Key | Type | Default | Environment |
|---|---|---|---|
| `storage.backend` | `string` | `"pebble"` | `QUICBAAS_STORAGE_BACKEND` |
| `storage.partitions.<name>.data_dir` | `string` |  | — |
| `storage.partitions.<name>.wal_dir` | `string` |  | — |
| `storage.partitions.<name>.cache_size` | `int64` |  | — |
| `storage.data_dir` | `string` | `"/var/lib/quicbaas"` | `QUICBAAS_STORAGE_DATA_DIR` |
| `storage.wal_dir` | `string` | `"/var/lib/quicbaas/wal"` | `QUICBAAS_STORAGE_WAL_DIR` |
| `storage.cache_size` | `int64` | 256 MiB (268435456) | `QUICBAAS_STORAGE_CACHE_SIZE` ¹ |
| `storage.max_open_files` | `int` | `1000` | `QUICBAAS_STORAGE_MAX_OPEN_FILES` ¹ |
| `storage.max_concurrent_reads` | `int` | `256` | `QUICBAAS_STORAGE_MAX_CONCURRENT_READS` ¹ |
| `storage.max_concurrent_writes` | `int` | `256` | `QUICBAAS_STORAGE_MAX_CONCURRENT_WRITES` ¹ |
| `storage.disable_wal` | `bool` |  | `QUICBAAS_STORAGE_DISABLE_WAL` ¹ |
| `storage.sync_writes` | `bool` |  | `QUICBAAS_STORAGE_SYNC_WRITES` ¹ |
| `storage.bytes_per_sync` | `int` | 1 MiB (1048576) | `QUICBAAS_STORAGE_BYTES_PER_SYNC` ¹ |
| `storage.mem_table_size` | `int64` | 64 MiB (67108864) | `QUICBAAS_STORAGE_MEM_TABLE_SIZE` ¹ |
| `storage.mem_table_stop_writes` | `int` | `2` | `QUICBAAS_STORAGE_MEM_TABLE_STOP_WRITES` ¹ |
| `storage.l0_compaction_threshold` | `int` | `4` | `QUICBAAS_STORAGE_L0_COMPACTION_THRESHOLD` ¹ |
| `storage.l0_stop_writes_threshold` | `int` | `12` | `QUICBAAS_STORAGE_L0_STOP_WRITES_THRESHOLD` ¹ |
| `storage.block_size` | `int` | `4096` | `QUICBAAS_STORAGE_BLOCK_SIZE` ¹ |
| `storage.target_file_size` | `int64` | 64 MiB (67108864) | `QUICBAAS_STORAGE_TARGET_FILE_SIZE` ¹ |
| `storage.compression_type` | `string` | `"snappy"` | `QUICBAAS_STORAGE_COMPRESSION_TYPE` ¹ |

### security

| Key | Type | Default | Environment |
|---|---|---|---|
| `security.tls_cert_file` | `string` |  | `QUICBAAS_SECURITY_TLS_CERT_FILE` |
| `security.tls_key_file` | `string` |  | `QUICBAAS_SECURITY_TLS_KEY_FILE` |
| `security.tls_ca_file` | `string` |  | `QUICBAAS_SECURITY_TLS_CA_FILE` |
| `security.tls_client_auth` | `bool` |  | `QUICBAAS_SECURITY_TLS_CLIENT_AUTH` |
| `security.require_mtls` | `bool` |  | `QUICBAAS_SECURITY_REQUIRE_MTLS` ¹ |
| `security.fips_mode` | `bool` |  | `QUICBAAS_SECURITY_FIPS_MODE` |
| `security.encryption_algorithm` | `string` |  | `QUICBAAS_SECURITY_ENCRYPTION_ALGORITHM` ¹ |
| `security.seal_enabled` | `bool` | `false` | `QUICBAAS_SECURITY_SEAL_ENABLED` ¹ |
| `security.require_authz` | `bool` | `true` | `QUICBAAS_SECURITY_REQUIRE_AUTHZ` ¹ |
| `security.insecure_dev_mode` | `bool` |  | `QUICBAAS_SECURITY_INSECURE_DEV_MODE` ¹ |
| `security.embedded_system_principal` | `string` |  | `QUICBAAS_SECURITY_EMBEDDED_SYSTEM_PRINCIPAL` ¹ |
| `security.authz_mode` | `string` | `"hybrid"` | `QUICBAAS_SECURITY_AUTHZ_MODE` ¹ |
| `security.liveness_cache_ttl` | `time.Duration` | 15s | `QUICBAAS_SECURITY_LIVENESS_CACHE_TTL` ¹ |
| `security.authorization.provider` | `string` | `"rbac"` | `QUICBAAS_SECURITY_AUTHORIZATION_PROVIDER` ¹ |
| `security.authorization.rbac.enabled` | `bool` | `true` | `QUICBAAS_SECURITY_AUTHORIZATION_RBAC_ENABLED` ¹ |
| `security.authorization.rbac.default_role` | `string` |  | `QUICBAAS_SECURITY_AUTHORIZATION_RBAC_DEFAULT_ROLE` ¹ |
| `security.authorization.rbac.allow_anonymous` | `bool` | `false` | `QUICBAAS_SECURITY_AUTHORIZATION_RBAC_ALLOW_ANONYMOUS` ¹ |
| `security.authorization.abac.enabled` | `bool` | `true` | `QUICBAAS_SECURITY_AUTHORIZATION_ABAC_ENABLED` ¹ |
| `security.authorization.abac.cache_ttl` | `time.Duration` |  | `QUICBAAS_SECURITY_AUTHORIZATION_ABAC_CACHE_TTL` ¹ |
| `security.authorization.abac.policy_dir` | `string` |  | `QUICBAAS_SECURITY_AUTHORIZATION_ABAC_POLICY_DIR` ¹ |
| `security.authorization.audit.enabled` | `bool` | `true` | `QUICBAAS_SECURITY_AUTHORIZATION_AUDIT_ENABLED` ¹ |
| `security.authorization.audit.log_denied` | `bool` | `true` | `QUICBAAS_SECURITY_AUTHORIZATION_AUDIT_LOG_DENIED` ¹ |
| `security.authorization.audit.log_allowed` | `bool` | `true` | `QUICBAAS_SECURITY_AUTHORIZATION_AUDIT_LOG_ALLOWED` ¹ |
| `security.tenant_isolation.mode` | `string` |  | `QUICBAAS_SECURITY_TENANT_ISOLATION_MODE` ¹ |

### auth

| Key | Type | Default | Environment |
|---|---|---|---|
| `auth.enabled` | `bool` |  | `QUICBAAS_AUTH_ENABLED` ¹ |
| `auth.token_ttl` | `time.Duration` |  | `QUICBAAS_AUTH_TOKEN_TTL` ¹ |
| `auth.refresh_token_ttl` | `time.Duration` |  | `QUICBAAS_AUTH_REFRESH_TOKEN_TTL` ¹ |
| `auth.access_token_ttl` | `time.Duration` |  | `QUICBAAS_AUTH_ACCESS_TOKEN_TTL` ¹ |
| `auth.id_token_ttl` | `time.Duration` |  | `QUICBAAS_AUTH_ID_TOKEN_TTL` ¹ |
| `auth.auth_code_ttl` | `time.Duration` |  | `QUICBAAS_AUTH_AUTH_CODE_TTL` ¹ |
| `auth.allow_password_auth` | `bool` |  | `QUICBAAS_AUTH_ALLOW_PASSWORD_AUTH` ¹ |
| `auth.bootstrap_admin` | `bool` |  | `QUICBAAS_AUTH_BOOTSTRAP_ADMIN` ¹ |
| `auth.bootstrap_admin_username` | `string` |  | `QUICBAAS_AUTH_BOOTSTRAP_ADMIN_USERNAME` ¹ |
| `auth.bootstrap_admin_password` | `string` |  | `QUICBAAS_AUTH_BOOTSTRAP_ADMIN_PASSWORD` ¹ |
| `auth.bootstrap_admin_piv_cert_path` | `string` |  | `QUICBAAS_AUTH_BOOTSTRAP_ADMIN_PIV_CERT_PATH` ¹ |
| `auth.bootstrap_admin_csr_path` | `string` |  | `QUICBAAS_AUTH_BOOTSTRAP_ADMIN_CSR_PATH` ¹ |
| `auth.admin_factors` | `[]string` |  | `QUICBAAS_AUTH_ADMIN_FACTORS` ¹ |
| `auth.passkey_device` | `string` |  | `QUICBAAS_AUTH_PASSKEY_DEVICE` ¹ |
| `auth.insecure_dev_mode` | `bool` |  | `QUICBAAS_AUTH_INSECURE_DEV_MODE` ¹ |
| `auth.max_login_attempts` | `int` |  | `QUICBAAS_AUTH_MAX_LOGIN_ATTEMPTS` ¹ |
| `auth.login_lockout_duration` | `time.Duration` |  | `QUICBAAS_AUTH_LOGIN_LOCKOUT_DURATION` ¹ |

### iam

| Key | Type | Default | Environment |
|---|---|---|---|
| `iam.mtls.tpm_ek_roots_file` | `string` |  | `QUICBAAS_IAM_MTLS_TPM_EK_ROOTS_FILE` ¹ |
| `iam.mtls.xkey_roots_file` | `string` |  | `QUICBAAS_IAM_MTLS_XKEY_ROOTS_FILE` ¹ |
| `iam.piv_login.enabled` | `bool` |  | `QUICBAAS_IAM_PIV_LOGIN_ENABLED` ¹ |
| `iam.piv_login.trusted_issuers` | `[]string` |  | `QUICBAAS_IAM_PIV_LOGIN_TRUSTED_ISSUERS` ¹ |
| `iam.piv_login.attestation_ca_file` | `string` |  | `QUICBAAS_IAM_PIV_LOGIN_ATTESTATION_CA_FILE` ¹ |
| `iam.piv_login.attestation_intermediates_file` | `string` |  | `QUICBAAS_IAM_PIV_LOGIN_ATTESTATION_INTERMEDIATES_FILE` ¹ |
| `iam.piv_login.allow_unattested` | `bool` |  | `QUICBAAS_IAM_PIV_LOGIN_ALLOW_UNATTESTED` ¹ |
| `iam.aaguid.mode` | `string` |  | `QUICBAAS_IAM_AAGUID_MODE` ¹ |
| `iam.aaguid.allowlist_file` | `string` |  | `QUICBAAS_IAM_AAGUID_ALLOWLIST_FILE` ¹ |
| `iam.webauthn.rp_id` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_RP_ID` ¹ |
| `iam.webauthn.rp_display_name` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_RP_DISPLAY_NAME` ¹ |
| `iam.webauthn.rp_origins` | `[]string` |  | `QUICBAAS_IAM_WEBAUTHN_RP_ORIGINS` ¹ |
| `iam.webauthn.timeout` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_TIMEOUT` ¹ |
| `iam.webauthn.user_verification` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_USER_VERIFICATION` ¹ |
| `iam.webauthn.attestation_preference` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_ATTESTATION_PREFERENCE` ¹ |
| `iam.webauthn.attestation_roots_file` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_ATTESTATION_ROOTS_FILE` ¹ |
| `iam.webauthn.assurance` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_ASSURANCE` ¹ |
| `iam.webauthn.resident_key_requirement` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_RESIDENT_KEY_REQUIREMENT` ¹ |
| `iam.webauthn.authenticator_attachment` | `string` |  | `QUICBAAS_IAM_WEBAUTHN_AUTHENTICATOR_ATTACHMENT` ¹ |
| `iam.webauthn.debug` | `bool` |  | `QUICBAAS_IAM_WEBAUTHN_DEBUG` ¹ |
| `iam.self_service_registration.enabled` | `bool` |  | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_ENABLED` |
| `iam.self_service_registration.require_admin_approval` | `bool` | `true` | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_REQUIRE_ADMIN_APPROVAL` |
| `iam.self_service_registration.require_email_verification` | `bool` |  | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_REQUIRE_EMAIL_VERIFICATION` |
| `iam.self_service_registration.default_role` | `string` | `"User"` | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_DEFAULT_ROLE` |
| `iam.self_service_registration.allowed_isolation_modes` | `[]string` |  | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_ALLOWED_ISOLATION_MODES` ¹ |
| `iam.self_service_registration.default_isolation_mode` | `string` | `"keyspace"` | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_DEFAULT_ISOLATION_MODE` |
| `iam.self_service_registration.tenant_barrier_volume_pool` | `string` | `"default"` | `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_TENANT_BARRIER_VOLUME_POOL` |
| `iam.dynamic_client_registration.enabled` | `bool` |  | `QUICBAAS_IAM_DYNAMIC_CLIENT_REGISTRATION_ENABLED` ¹ |
| `iam.dynamic_client_registration.anonymous_tenant_id` | `string` |  | `QUICBAAS_IAM_DYNAMIC_CLIENT_REGISTRATION_ANONYMOUS_TENANT_ID` ¹ |
| `iam.spiffe_trust_domain` | `string` |  | `QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN` |
| `iam.login_rate_per_min` | `int` |  | `QUICBAAS_IAM_LOGIN_RATE_PER_MIN` |
| `iam.gdpr.deletion_grace_period_days` | `int` |  | `QUICBAAS_IAM_GDPR_DELETION_GRACE_PERIOD_DAYS` ¹ |

### backup

| Key | Type | Default | Environment |
|---|---|---|---|
| `backup.enabled` | `bool` | `true`; `quicbaasd` sets `false` | `QUICBAAS_BACKUP_ENABLED` |
| `backup.storage_backend` | `string` | `quicbaasd` sets `"local"` | `QUICBAAS_BACKUP_STORAGE_BACKEND` |
| `backup.default_compression` | `string` | `"zstd"` | `QUICBAAS_BACKUP_DEFAULT_COMPRESSION` |
| `backup.default_encryption` | `string` | `"aes-256-gcm"` | `QUICBAAS_BACKUP_DEFAULT_ENCRYPTION` |
| `backup.encryption_key` | `string` |  | `QUICBAAS_BACKUP_ENCRYPTION_KEY` |
| `backup.work_dir` | `string` |  | `QUICBAAS_BACKUP_WORK_DIR` |
| `backup.timeout` | `time.Duration` |  | `QUICBAAS_BACKUP_TIMEOUT` ¹ |

### object_storage

| Key | Type | Default | Environment |
|---|---|---|---|
| `object_storage.enabled` | `bool` |  | `QUICBAAS_OBJECT_STORAGE_ENABLED` ¹ |
| `object_storage.backends.<name>.type` | `string` |  | — |
| `object_storage.backends.<name>.config` | `map[string]string` |  | — |
| `object_storage.backends.<name>.description` | `string` |  | — |
| `object_storage.primary_backend` | `string` |  | `QUICBAAS_OBJECT_STORAGE_PRIMARY_BACKEND` ¹ |

### oci_registry

| Key | Type | Default | Environment |
|---|---|---|---|
| `oci_registry.allow_unattested` | `bool` |  | `QUICBAAS_OCI_REGISTRY_ALLOW_UNATTESTED` ¹ |
| `oci_registry.require_encrypted_layers` | `bool` |  | `QUICBAAS_OCI_REGISTRY_REQUIRE_ENCRYPTED_LAYERS` ¹ |

### logging

| Key | Type | Default | Environment |
|---|---|---|---|
| `logging.level` | `string` | `"info"` | `QUICBAAS_LOGGING_LEVEL` |
| `logging.format` | `string` | `"json"` | `QUICBAAS_LOGGING_FORMAT` |
| `logging.output` | `string` | `"stdout"` | `QUICBAAS_LOGGING_OUTPUT` |
| `logging.file` | `string` |  | `QUICBAAS_LOGGING_FILE` |
| `logging.component` | `string` |  | `QUICBAAS_LOGGING_COMPONENT` ¹ |

### discovery

| Key | Type | Default | Environment |
|---|---|---|---|
| `discovery.enabled` | `bool` | `true` | `QUICBAAS_DISCOVERY_ENABLED` |
| `discovery.type` | `string` | `"multicast"` | `QUICBAAS_DISCOVERY_TYPE` |
| `discovery.namespace` | `string` |  | `QUICBAAS_DISCOVERY_NAMESPACE` ¹ |
| `discovery.label_selector` | `string` |  | `QUICBAAS_DISCOVERY_LABEL_SELECTOR` ¹ |
| `discovery.update_interval` | `time.Duration` |  | `QUICBAAS_DISCOVERY_UPDATE_INTERVAL` ¹ |
| `discovery.kube_config` | `string` |  | `QUICBAAS_DISCOVERY_KUBE_CONFIG` ¹ |
| `discovery.consul_address` | `string` |  | `QUICBAAS_DISCOVERY_CONSUL_ADDRESS` ¹ |
| `discovery.consul_token` | `string` |  | `QUICBAAS_DISCOVERY_CONSUL_TOKEN` ¹ |
| `discovery.multicast.group` | `string` |  | `QUICBAAS_DISCOVERY_MULTICAST_GROUP` |
| `discovery.multicast.port` | `int` |  | `QUICBAAS_DISCOVERY_MULTICAST_PORT` ¹ |
| `discovery.multicast.interface` | `string` |  | `QUICBAAS_DISCOVERY_MULTICAST_INTERFACE` ¹ |
| `discovery.multicast.broadcast_interval` | `time.Duration` |  | `QUICBAAS_DISCOVERY_MULTICAST_BROADCAST_INTERVAL` ¹ |
| `discovery.multicast.peer_ttl` | `time.Duration` |  | `QUICBAAS_DISCOVERY_MULTICAST_PEER_TTL` ¹ |
| `discovery.multicast.cluster_secret` | `string` |  | `QUICBAAS_DISCOVERY_MULTICAST_CLUSTER_SECRET` ¹ |
| `discovery.static_peers` | `[]string` |  | `QUICBAAS_DISCOVERY_STATIC_PEERS` |
| `discovery.dns_name` | `string` |  | `QUICBAAS_DISCOVERY_DNS_NAME` ¹ |
| `discovery.dns_interval` | `time.Duration` |  | `QUICBAAS_DISCOVERY_DNS_INTERVAL` ¹ |

### cache

| Key | Type | Default | Environment |
|---|---|---|---|
| `cache.enabled` | `bool` | `true` | `QUICBAAS_CACHE_ENABLED` ¹ |
| `cache.default_ttl` | `time.Duration` | 5m | `QUICBAAS_CACHE_DEFAULT_TTL` ¹ |
| `cache.max_size` | `int` | `10000` | `QUICBAAS_CACHE_MAX_SIZE` ¹ |
| `cache.cleanup_interval` | `time.Duration` | 1m | `QUICBAAS_CACHE_CLEANUP_INTERVAL` ¹ |
| `cache.write_through` | `bool` | `true` | `QUICBAAS_CACHE_WRITE_THROUGH` ¹ |
| `cache.l2_enabled` | `bool` | `false` | `QUICBAAS_CACHE_L2_ENABLED` ¹ |
| `cache.l2_ttl` | `time.Duration` | 30m | `QUICBAAS_CACHE_L2_TTL` ¹ |
| `cache.l2_redis_addr` | `string` |  | `QUICBAAS_CACHE_L2_REDIS_ADDR` |
| `cache.l2_redis_password` | `string` |  | `QUICBAAS_CACHE_L2_REDIS_PASSWORD` ¹ |
| `cache.l2_redis_db` | `int` | `0` | `QUICBAAS_CACHE_L2_REDIS_DB` ¹ |
| `cache.l2_redis_use_secrets` | `bool` | `false` | `QUICBAAS_CACHE_L2_REDIS_USE_SECRETS` ¹ |
| `cache.l2_redis_secret_path` | `string` | `"cache/redis/password"` | `QUICBAAS_CACHE_L2_REDIS_SECRET_PATH` ¹ |
| `cache.entities.<name>.enabled` | `bool` |  | — |
| `cache.entities.<name>.ttl` | `time.Duration` |  | — |
| `cache.entities.<name>.max_size` | `int` |  | — |
| `cache.entities.<name>.write_through` | `*bool` |  | — |

### metrics

| Key | Type | Default | Environment |
|---|---|---|---|
| `metrics.enabled` | `bool` | `true` | `QUICBAAS_METRICS_ENABLED` ¹ |
| `metrics.advanced_enabled` | `bool` | `false` | `QUICBAAS_METRICS_ADVANCED_ENABLED` ¹ |

### kms

| Key | Type | Default | Environment |
|---|---|---|---|
| `kms.enabled` | `bool` | `true` | `QUICBAAS_KMS_ENABLED` |
| `kms.backend` | `BackendType` | `BackendTypeSoftware` (software backend) | `QUICBAAS_KMS_BACKEND` |
| `kms.enabled_backends` | `[]BackendType` |  | `QUICBAAS_KMS_ENABLED_BACKENDS` |
| `kms.raft.shard_id` | `uint64` |  | `QUICBAAS_KMS_RAFT_SHARD_ID` ¹ |
| `kms.raft.replica_count` | `int` |  | `QUICBAAS_KMS_RAFT_REPLICA_COUNT` ¹ |
| `kms.raft.quorum` | `int` |  | `QUICBAAS_KMS_RAFT_QUORUM` ¹ |
| `kms.raft.election_timeout` | `time.Duration` |  | `QUICBAAS_KMS_RAFT_ELECTION_TIMEOUT` ¹ |
| `kms.raft.heartbeat_interval` | `time.Duration` |  | `QUICBAAS_KMS_RAFT_HEARTBEAT_INTERVAL` ¹ |
| `kms.defaults.algorithm` | `string` |  | `QUICBAAS_KMS_DEFAULTS_ALGORITHM` ¹ |
| `kms.defaults.rotationperiod` ² | `time.Duration` |  | `QUICBAAS_KMS_DEFAULTS_ROTATIONPERIOD` ¹ |
| `kms.safety.usagewarning` ² | `int` |  | `QUICBAAS_KMS_SAFETY_USAGEWARNING` ¹ |
| `kms.safety.autorotate` ² | `int` |  | `QUICBAAS_KMS_SAFETY_AUTOROTATE` ¹ |
| `kms.safety.checkinterval` ² | `time.Duration` |  | `QUICBAAS_KMS_SAFETY_CHECKINTERVAL` ¹ |
| `kms.cache.enabled` | `bool` | `true` | `QUICBAAS_KMS_CACHE_ENABLED` ¹ |
| `kms.cache.ttl` | `time.Duration` |  | `QUICBAAS_KMS_CACHE_TTL` ¹ |
| `kms.cache.maxkeys` ² | `int` |  | `QUICBAAS_KMS_CACHE_MAXKEYS` ¹ |
| `kms.software.keydir` ² | `string` |  | `QUICBAAS_KMS_SOFTWARE_KEYDIR` ¹ |
| `kms.software.keyperms` ² | `int` |  | `QUICBAAS_KMS_SOFTWARE_KEYPERMS` ¹ |
| `kms.software.encryption` | `string` |  | `QUICBAAS_KMS_SOFTWARE_ENCRYPTION` ¹ |
| `kms.tpm2.device` | `string` |  | `QUICBAAS_KMS_TPM2_DEVICE` ¹ |
| `kms.tpm2.pcrbanks` ² | `[]int` |  | `QUICBAAS_KMS_TPM2_PCRBANKS` ¹ |
| `kms.tpm2.ownerauth` ² | `string` |  | `QUICBAAS_KMS_TPM2_OWNERAUTH` ¹ |
| `kms.tpm2.srkhandle` ² | `uint32` |  | `QUICBAAS_KMS_TPM2_SRKHANDLE` ¹ |
| `kms.pkcs11.library` | `string` |  | `QUICBAAS_KMS_PKCS11_LIBRARY` ¹ |
| `kms.pkcs11.tokenlabel` ² | `string` |  | `QUICBAAS_KMS_PKCS11_TOKENLABEL` ¹ |
| `kms.pkcs11.slotid` ² | `int` |  | `QUICBAAS_KMS_PKCS11_SLOTID` ¹ |
| `kms.pkcs11.pin` | `string` |  | `QUICBAAS_KMS_PKCS11_PIN` ¹ |
| `kms.pkcs11.keylabelprefix` ² | `string` |  | `QUICBAAS_KMS_PKCS11_KEYLABELPREFIX` ¹ |
| `kms.aws_kms.region` | `string` |  | `QUICBAAS_KMS_AWS_KMS_REGION` ¹ |
| `kms.aws_kms.keyid` ² | `string` |  | `QUICBAAS_KMS_AWS_KMS_KEYID` ¹ |
| `kms.aws_kms.rolearn` ² | `string` |  | `QUICBAAS_KMS_AWS_KMS_ROLEARN` ¹ |
| `kms.aws_kms.endpoint` | `string` |  | `QUICBAAS_KMS_AWS_KMS_ENDPOINT` ¹ |
| `kms.azure_kv.vaulturl` ² | `string` |  | `QUICBAAS_KMS_AZURE_KV_VAULTURL` ¹ |
| `kms.azure_kv.keyname` ² | `string` |  | `QUICBAAS_KMS_AZURE_KV_KEYNAME` ¹ |
| `kms.azure_kv.keyversion` ² | `string` |  | `QUICBAAS_KMS_AZURE_KV_KEYVERSION` ¹ |
| `kms.azure_kv.clientid` ² | `string` |  | `QUICBAAS_KMS_AZURE_KV_CLIENTID` ¹ |
| `kms.gcp_kms.projectid` ² | `string` |  | `QUICBAAS_KMS_GCP_KMS_PROJECTID` ¹ |
| `kms.gcp_kms.location` | `string` |  | `QUICBAAS_KMS_GCP_KMS_LOCATION` ¹ |
| `kms.gcp_kms.keyring` ² | `string` |  | `QUICBAAS_KMS_GCP_KMS_KEYRING` ¹ |
| `kms.gcp_kms.cryptokey` ² | `string` |  | `QUICBAAS_KMS_GCP_KMS_CRYPTOKEY` ¹ |
| `kms.gcp_kms.keyversion` ² | `int` |  | `QUICBAAS_KMS_GCP_KMS_KEYVERSION` ¹ |
| `kms.avr.device` | `string` |  | `QUICBAAS_KMS_AVR_DEVICE` ¹ |
| `kms.avr.baud` | `int` |  | `QUICBAAS_KMS_AVR_BAUD` ¹ |
| `kms.avr.key_cn` | `string` |  | `QUICBAAS_KMS_AVR_KEY_CN` ¹ |
| `kms.avr.request_timeout` | `time.Duration` |  | `QUICBAAS_KMS_AVR_REQUEST_TIMEOUT` ¹ |

### secrets

| Key | Type | Default | Environment |
|---|---|---|---|
| `secrets.enabled` | `bool` | `true` | `QUICBAAS_SECRETS_ENABLED` |
| `secrets.raft.shard_id` | `uint64` |  | `QUICBAAS_SECRETS_RAFT_SHARD_ID` ¹ |
| `secrets.raft.replica_count` | `int` |  | `QUICBAAS_SECRETS_RAFT_REPLICA_COUNT` ¹ |
| `secrets.encryption.default_key_id` | `string` |  | `QUICBAAS_SECRETS_ENCRYPTION_DEFAULT_KEY_ID` ¹ |
| `secrets.versioning.enabled` | `bool` | `true` | `QUICBAAS_SECRETS_VERSIONING_ENABLED` ¹ |
| `secrets.versioning.max_versions` | `int` |  | `QUICBAAS_SECRETS_VERSIONING_MAX_VERSIONS` ¹ |
| `secrets.soft_delete.enabled` | `bool` | `true` | `QUICBAAS_SECRETS_SOFT_DELETE_ENABLED` ¹ |
| `secrets.soft_delete.retention_days` | `int` |  | `QUICBAAS_SECRETS_SOFT_DELETE_RETENTION_DAYS` ¹ |

### vector

| Key | Type | Default | Environment |
|---|---|---|---|
| `vector.enabled` | `bool` | `true`; `quicbaasd` sets `false` | `QUICBAAS_VECTOR_ENABLED` |
| `vector.shard_id` | `uint64` | `quicbaasd` sets `200` | `QUICBAAS_VECTOR_SHARD_ID` |
| `vector.storage_path` | `string` | `quicbaasd` sets `"./data/vector"` | `QUICBAAS_VECTOR_STORAGE_PATH` |
| `vector.default_index_type` | `string` |  | `QUICBAAS_VECTOR_DEFAULT_INDEX_TYPE` ¹ |
| `vector.hnsw.m` | `int` |  | `QUICBAAS_VECTOR_HNSW_M` ¹ |
| `vector.hnsw.ef_construction` | `int` |  | `QUICBAAS_VECTOR_HNSW_EF_CONSTRUCTION` ¹ |
| `vector.hnsw.max_elements` | `int` |  | `QUICBAAS_VECTOR_HNSW_MAX_ELEMENTS` ¹ |
| `vector.hnsw.ml` | `float64` |  | `QUICBAAS_VECTOR_HNSW_ML` ¹ |
| `vector.flat.max_elements` | `int` |  | `QUICBAAS_VECTOR_FLAT_MAX_ELEMENTS` ¹ |
| `vector.ivf.nlist` | `int` |  | `QUICBAAS_VECTOR_IVF_NLIST` ¹ |
| `vector.ivf.nprobe` | `int` |  | `QUICBAAS_VECTOR_IVF_NPROBE` ¹ |
| `vector.ivf.max_elements` | `int` |  | `QUICBAAS_VECTOR_IVF_MAX_ELEMENTS` ¹ |
| `vector.gpu.device_id` | `int` |  | `QUICBAAS_VECTOR_GPU_DEVICE_ID` ¹ |
| `vector.gpu.memory_limit_bytes` | `int64` |  | `QUICBAAS_VECTOR_GPU_MEMORY_LIMIT_BYTES` ¹ |
| `vector.gpu.build_batch_size` | `int` |  | `QUICBAAS_VECTOR_GPU_BUILD_BATCH_SIZE` ¹ |
| `vector.gpu.enabled` | `bool` |  | `QUICBAAS_VECTOR_GPU_ENABLED` ¹ |
| `vector.quantization.type` | `string` |  | `QUICBAAS_VECTOR_QUANTIZATION_TYPE` ¹ |
| `vector.quantization.calibration_size` | `int` |  | `QUICBAAS_VECTOR_QUANTIZATION_CALIBRATION_SIZE` ¹ |
| `vector.quantization.m` | `int` |  | `QUICBAAS_VECTOR_QUANTIZATION_M` ¹ |
| `vector.quantization.nbits` | `int` |  | `QUICBAAS_VECTOR_QUANTIZATION_NBITS` ¹ |
| `vector.quantization.training_size` | `int` |  | `QUICBAAS_VECTOR_QUANTIZATION_TRAINING_SIZE` ¹ |
| `vector.cache_enabled` | `bool` | `true` | `QUICBAAS_VECTOR_CACHE_ENABLED` ¹ |
| `vector.cache_ttl` | `time.Duration` |  | `QUICBAAS_VECTOR_CACHE_TTL` ¹ |
| `vector.cache_max_size` | `int64` |  | `QUICBAAS_VECTOR_CACHE_MAX_SIZE` ¹ |
| `vector.filter_cache_size` | `int` |  | `QUICBAAS_VECTOR_FILTER_CACHE_SIZE` ¹ |
| `vector.scalar_indexes` | `[]ScalarIndexConfig` |  | — |
| `vector.scalar_indexes[].field` | `string` |  | — |
| `vector.scalar_indexes[].index_type` | `string` |  | — |

### timeseries

| Key | Type | Default | Environment |
|---|---|---|---|
| `timeseries.enabled` | `bool` | `false` | `QUICBAAS_TIMESERIES_ENABLED` |
| `timeseries.shard_id` | `uint64` | `1` | `QUICBAAS_TIMESERIES_SHARD_ID` |
| `timeseries.storage_path` | `string` | `""` | `QUICBAAS_TIMESERIES_STORAGE_PATH` |
| `timeseries.retention.default_days` | `int` | `30` | `QUICBAAS_TIMESERIES_RETENTION_DEFAULT_DAYS` ¹ |
| `timeseries.retention.check_interval` | `time.Duration` | 1h | `QUICBAAS_TIMESERIES_RETENTION_CHECK_INTERVAL` ¹ |
| `timeseries.query.max_points` | `int` | `100000` | `QUICBAAS_TIMESERIES_QUERY_MAX_POINTS` ¹ |
| `timeseries.query.default_limit` | `int` | `10000` | `QUICBAAS_TIMESERIES_QUERY_DEFAULT_LIMIT` ¹ |
| `timeseries.aggregation.buffer_size` | `int` | `1000` | `QUICBAAS_TIMESERIES_AGGREGATION_BUFFER_SIZE` ¹ |

### ollama

| Key | Type | Default | Environment |
|---|---|---|---|
| `ollama.enabled` | `bool` | `true` | `QUICBAAS_OLLAMA_ENABLED` |
| `ollama.base_url` | `string` | `"http://localhost:11434"` | `QUICBAAS_OLLAMA_BASE_URL` |
| `ollama.default_embedding_model` | `string` |  | `QUICBAAS_OLLAMA_DEFAULT_EMBEDDING_MODEL` |
| `ollama.timeout` | `time.Duration` |  | `QUICBAAS_OLLAMA_TIMEOUT` ¹ |
| `ollama.max_retries` | `int` |  | `QUICBAAS_OLLAMA_MAX_RETRIES` ¹ |
| `ollama.retry_backoff` | `time.Duration` |  | `QUICBAAS_OLLAMA_RETRY_BACKOFF` ¹ |
| `ollama.health_check_interval` | `time.Duration` |  | `QUICBAAS_OLLAMA_HEALTH_CHECK_INTERVAL` ¹ |

### rag

| Key | Type | Default | Environment |
|---|---|---|---|
| `rag.enabled` | `bool` |  | `QUICBAAS_RAG_ENABLED` ¹ |
| `rag.index_path` | `string` |  | `QUICBAAS_RAG_INDEX_PATH` ¹ |
| `rag.ingest_root` | `string` |  | `QUICBAAS_RAG_INGEST_ROOT` |
| `rag.embedding.provider` | `string` |  | `QUICBAAS_RAG_EMBEDDING_PROVIDER` ¹ |
| `rag.embedding.model` | `string` |  | `QUICBAAS_RAG_EMBEDDING_MODEL` ¹ |
| `rag.embedding.api_url` | `string` |  | `QUICBAAS_RAG_EMBEDDING_API_URL` |
| `rag.embedding.api_key` | `string` |  | `QUICBAAS_RAG_EMBEDDING_API_KEY` ¹ |
| `rag.embedding.dimensions` | `int` |  | `QUICBAAS_RAG_EMBEDDING_DIMENSIONS` ¹ |
| `rag.embedding.timeout` | `int` |  | `QUICBAAS_RAG_EMBEDDING_TIMEOUT` ¹ |
| `rag.embedding.additional[].provider` | `string` |  | — |
| `rag.embedding.additional[].model` | `string` |  | — |
| `rag.embedding.additional[].api_url` | `string` |  | — |
| `rag.embedding.additional[].api_key` | `string` |  | — |
| `rag.embedding.additional[].dimensions` | `int` |  | — |
| `rag.embedding.additional[].timeout` | `int` |  | — |
| `rag.embedding.additional[].additional[]` | the same keys again |  | — |
| `rag.vector.num_centroids` | `int` |  | `QUICBAAS_RAG_VECTOR_NUM_CENTROIDS` ¹ |
| `rag.vector.dimensions` | `int` |  | `QUICBAAS_RAG_VECTOR_DIMENSIONS` ¹ |
| `rag.vector.nprobe` | `int` |  | `QUICBAAS_RAG_VECTOR_NPROBE` ¹ |
| `rag.vector.metric` | `string` |  | `QUICBAAS_RAG_VECTOR_METRIC` ¹ |
| `rag.query.cache_size` | `int` |  | `QUICBAAS_RAG_QUERY_CACHE_SIZE` ¹ |
| `rag.query.cache_ttl` | `time.Duration` |  | `QUICBAAS_RAG_QUERY_CACHE_TTL` ¹ |
| `rag.query.cleanup_interval` | `time.Duration` |  | `QUICBAAS_RAG_QUERY_CLEANUP_INTERVAL` ¹ |
| `rag.query.default_top_k` | `int` |  | `QUICBAAS_RAG_QUERY_DEFAULT_TOP_K` ¹ |
| `rag.query.default_min_score` | `float32` |  | `QUICBAAS_RAG_QUERY_DEFAULT_MIN_SCORE` ¹ |
| `rag.query.default_nprobe` | `int` |  | `QUICBAAS_RAG_QUERY_DEFAULT_NPROBE` ¹ |
| `rag.ranking.strategy` | `string` |  | `QUICBAAS_RAG_RANKING_STRATEGY` ¹ |
| `rag.ranking.bm25_k1` | `float32` |  | `QUICBAAS_RAG_RANKING_BM25_K1` ¹ |
| `rag.ranking.bm25_b` | `float32` |  | `QUICBAAS_RAG_RANKING_BM25_B` ¹ |
| `rag.ranking.rrf_k` | `int` |  | `QUICBAAS_RAG_RANKING_RRF_K` ¹ |
| `rag.ranking.enable_rerank` | `bool` |  | `QUICBAAS_RAG_RANKING_ENABLE_RERANK` ¹ |
| `rag.ranking.rerank_top_k` | `int` |  | `QUICBAAS_RAG_RANKING_RERANK_TOP_K` ¹ |
| `rag.ranking.vector_weight` | `float32` |  | `QUICBAAS_RAG_RANKING_VECTOR_WEIGHT` ¹ |
| `rag.ranking.keyword_weight` | `float32` |  | `QUICBAAS_RAG_RANKING_KEYWORD_WEIGHT` ¹ |
| `rag.context.max_tokens` | `int` |  | `QUICBAAS_RAG_CONTEXT_MAX_TOKENS` ¹ |
| `rag.context.default_template` | `string` |  | `QUICBAAS_RAG_CONTEXT_DEFAULT_TEMPLATE` ¹ |
| `rag.context.include_citations` | `bool` |  | `QUICBAAS_RAG_CONTEXT_INCLUDE_CITATIONS` ¹ |
| `rag.context.truncation_strategy` | `string` |  | `QUICBAAS_RAG_CONTEXT_TRUNCATION_STRATEGY` ¹ |
| `rag.context.max_results_per_chunk` | `int` |  | `QUICBAAS_RAG_CONTEXT_MAX_RESULTS_PER_CHUNK` ¹ |
| `rag.context.token_multiplier` | `float32` |  | `QUICBAAS_RAG_CONTEXT_TOKEN_MULTIPLIER` ¹ |
| `rag.pipeline.timeout` | `time.Duration` |  | `QUICBAAS_RAG_PIPELINE_TIMEOUT` ¹ |
| `rag.pipeline.max_concurrent_queries` | `int` |  | `QUICBAAS_RAG_PIPELINE_MAX_CONCURRENT_QUERIES` ¹ |
| `rag.pipeline.enable_circuit_breaker` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_CIRCUIT_BREAKER` ¹ |
| `rag.pipeline.circuit_breaker_threshold` | `int` |  | `QUICBAAS_RAG_PIPELINE_CIRCUIT_BREAKER_THRESHOLD` ¹ |
| `rag.pipeline.circuit_breaker_timeout` | `time.Duration` |  | `QUICBAAS_RAG_PIPELINE_CIRCUIT_BREAKER_TIMEOUT` ¹ |
| `rag.pipeline.enable_metrics` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_METRICS` ¹ |
| `rag.pipeline.enable_tracing` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_TRACING` ¹ |
| `rag.pipeline.metrics_namespace` | `string` |  | `QUICBAAS_RAG_PIPELINE_METRICS_NAMESPACE` ¹ |
| `rag.pipeline.default_top_k` | `int` |  | `QUICBAAS_RAG_PIPELINE_DEFAULT_TOP_K` ¹ |
| `rag.pipeline.default_max_tokens` | `int` |  | `QUICBAAS_RAG_PIPELINE_DEFAULT_MAX_TOKENS` ¹ |
| `rag.pipeline.default_min_score` | `float32` |  | `QUICBAAS_RAG_PIPELINE_DEFAULT_MIN_SCORE` ¹ |
| `rag.pipeline.default_namespace` | `string` |  | `QUICBAAS_RAG_PIPELINE_DEFAULT_NAMESPACE` ¹ |
| `rag.pipeline.enable_cache` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_CACHE` ¹ |
| `rag.pipeline.enable_hybrid` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_HYBRID` ¹ |
| `rag.pipeline.enable_rerank` | `bool` |  | `QUICBAAS_RAG_PIPELINE_ENABLE_RERANK` ¹ |

### scheduler

| Key | Type | Default | Environment |
|---|---|---|---|
| `scheduler.enabled` | `bool` | `true` | `QUICBAAS_SCHEDULER_ENABLED` ¹ |
| `scheduler.tick_interval` | `time.Duration` | 1s | `QUICBAAS_SCHEDULER_TICK_INTERVAL` ¹ |
| `scheduler.max_concurrent_jobs` | `int` | `10` | `QUICBAAS_SCHEDULER_MAX_CONCURRENT_JOBS` ¹ |

### messaging

| Key | Type | Default | Environment |
|---|---|---|---|
| `messaging.enabled` | `bool` | `true` | `QUICBAAS_MESSAGING_ENABLED` |
| `messaging.buffer_size` | `int` | `4096` | `QUICBAAS_MESSAGING_BUFFER_SIZE` |
| `messaging.dedup_enabled` | `bool` | `true` | `QUICBAAS_MESSAGING_DEDUP_ENABLED` |
| `messaging.dedup_window` | `time.Duration` | 1m | `QUICBAAS_MESSAGING_DEDUP_WINDOW` |
| `messaging.watch_bridge.enabled` | `bool` |  | `QUICBAAS_MESSAGING_WATCH_BRIDGE_ENABLED` |
| `messaging.watch_bridge.leader_only` | `bool` |  | `QUICBAAS_MESSAGING_WATCH_BRIDGE_LEADER_ONLY` ¹ |
| `messaging.watch_bridge.buffer_size` | `int` |  | `QUICBAAS_MESSAGING_WATCH_BRIDGE_BUFFER_SIZE` ¹ |
| `messaging.watch_bridge.default_channel_prefix` | `string` |  | `QUICBAAS_MESSAGING_WATCH_BRIDGE_DEFAULT_CHANNEL_PREFIX` ¹ |
| `messaging.watch_bridge.auto_create_channels` | `bool` |  | `QUICBAAS_MESSAGING_WATCH_BRIDGE_AUTO_CREATE_CHANNELS` ¹ |
| `messaging.watch_bridge.mappings` | `[]WatchBridgeMappingConfig` |  | — |
| `messaging.watch_bridge.mappings[].key_prefix` | `string` |  | — |
| `messaging.watch_bridge.mappings[].channel_prefix` | `string` |  | — |
| `messaging.watch_bridge.mappings[].tenant_id` | `string` |  | — |
| `messaging.watch_bridge.mappings[].filter_put` | `bool` |  | — |
| `messaging.watch_bridge.mappings[].filter_delete` | `bool` |  | — |

### orchestration

| Key | Type | Default | Environment |
|---|---|---|---|
| `orchestration.enabled` | `bool` | `true` | `QUICBAAS_ORCHESTRATION_ENABLED` |
| `orchestration.lead_agent.agent_id` | `string` |  | `QUICBAAS_ORCHESTRATION_LEAD_AGENT_AGENT_ID` ¹ |
| `orchestration.lead_agent.pool_id` | `string` |  | `QUICBAAS_ORCHESTRATION_LEAD_AGENT_POOL_ID` ¹ |
| `orchestration.heartbeat_timeout` | `time.Duration` | 90s | `QUICBAAS_ORCHESTRATION_HEARTBEAT_TIMEOUT` ¹ |
| `orchestration.claude_team_mode` | `bool` |  | `QUICBAAS_ORCHESTRATION_CLAUDE_TEAM_MODE` ¹ |
| `orchestration.ollama_chat_model` | `string` |  | `QUICBAAS_ORCHESTRATION_OLLAMA_CHAT_MODEL` ¹ |
| `orchestration.claude_native_session_resume` | `bool` |  | `QUICBAAS_ORCHESTRATION_CLAUDE_NATIVE_SESSION_RESUME` ¹ |
| `orchestration.transcript_replay_budget` | `int` |  | `QUICBAAS_ORCHESTRATION_TRANSCRIPT_REPLAY_BUDGET` ¹ |
| `orchestration.account_delivery_ttl` | `time.Duration` |  | `QUICBAAS_ORCHESTRATION_ACCOUNT_DELIVERY_TTL` ¹ |
| `orchestration.session_history.max_turns_per_session` | `int` |  | `QUICBAAS_ORCHESTRATION_SESSION_HISTORY_MAX_TURNS_PER_SESSION` ¹ |
| `orchestration.session_history.per_tenant_max_turns` | `map[string]int` |  | — |
| `orchestration.host_affinity.mode` | `string` |  | `QUICBAAS_ORCHESTRATION_HOST_AFFINITY_MODE` ¹ |
| `orchestration.projects_root` | `string` |  | `QUICBAAS_ORCHESTRATION_PROJECTS_ROOT` ¹ |
| `orchestration.sockets_root` | `string` |  | `QUICBAAS_ORCHESTRATION_SOCKETS_ROOT` ¹ |
| `orchestration.sandbox.allowed_mount_roots` | `[]string` |  | `QUICBAAS_ORCHESTRATION_SANDBOX_ALLOWED_MOUNT_ROOTS` ¹ |
| `orchestration.sandbox.go_cache_dir` | `string` |  | `QUICBAAS_ORCHESTRATION_SANDBOX_GO_CACHE_DIR` ¹ |
| `orchestration.trust_policy` | `string` |  | `QUICBAAS_ORCHESTRATION_TRUST_POLICY` ¹ |
| `orchestration.account_providers` | `[]AccountProviderConfig` |  | — |
| `orchestration.account_providers[].name` | `string` |  | — |
| `orchestration.account_providers[].display_name` | `string` |  | — |
| `orchestration.account_providers[].override` | `bool` |  | — |
| `orchestration.account_providers[].token_endpoint` | `string` |  | — |
| `orchestration.account_providers[].client_id` | `string` |  | — |
| `orchestration.account_providers[].scopes` | `[]string` |  | — |
| `orchestration.account_providers[].access_token_env_key` | `string` |  | — |
| `orchestration.reap_lease_ttl` | `time.Duration` | 90s | `QUICBAAS_ORCHESTRATION_REAP_LEASE_TTL` ¹ |
| `orchestration.idle_thresholds` | `map[string]time.Duration` |  | — |
| `orchestration.backend_concurrency` | `map[string]int` |  | — |
| `orchestration.sweep_interval` | `time.Duration` | 30s | `QUICBAAS_ORCHESTRATION_SWEEP_INTERVAL` ¹ |
| `orchestration.verification_commands` | `[]string` |  | `QUICBAAS_ORCHESTRATION_VERIFICATION_COMMANDS` ¹ |
| `orchestration.agent_shell_allow` | `[]string` |  | `QUICBAAS_ORCHESTRATION_AGENT_SHELL_ALLOW` ¹ |
| `orchestration.agent_config_dir` | `string` |  | `QUICBAAS_ORCHESTRATION_AGENT_CONFIG_DIR` ¹ |
| `orchestration.stage_timeouts.prepare` | `time.Duration` | 10m | `QUICBAAS_ORCHESTRATION_STAGE_TIMEOUTS_PREPARE` ¹ |
| `orchestration.stage_timeouts.reviewable` | `time.Duration` | 10m | `QUICBAAS_ORCHESTRATION_STAGE_TIMEOUTS_REVIEWABLE` ¹ |
| `orchestration.stage_timeouts.complete` | `time.Duration` | 10m | `QUICBAAS_ORCHESTRATION_STAGE_TIMEOUTS_COMPLETE` ¹ |
| `orchestration.stage_timeouts.cleanup` | `time.Duration` | 2m | `QUICBAAS_ORCHESTRATION_STAGE_TIMEOUTS_CLEANUP` ¹ |
| `orchestration.stage_timeouts.blocked` | `time.Duration` | 1m | `QUICBAAS_ORCHESTRATION_STAGE_TIMEOUTS_BLOCKED` ¹ |
| `orchestration.fleet.max_concurrent_jobs` | `int` |  | `QUICBAAS_ORCHESTRATION_FLEET_MAX_CONCURRENT_JOBS` ¹ |
| `orchestration.pricing.version` | `string` |  | `QUICBAAS_ORCHESTRATION_PRICING_VERSION` ¹ |
| `orchestration.pricing.models` | `[]ModelPriceConfig` |  | — |
| `orchestration.pricing.models[].model` | `string` |  | — |
| `orchestration.pricing.models[].aliases` | `[]string` |  | — |
| `orchestration.pricing.models[].engine` | `string` |  | — |
| `orchestration.pricing.models[].provider` | `string` |  | — |
| `orchestration.pricing.models[].input_per_mtok` | `float64` |  | — |
| `orchestration.pricing.models[].output_per_mtok` | `float64` |  | — |
| `orchestration.pricing.models[].cache_read_per_mtok` | `float64` |  | — |
| `orchestration.pricing.models[].cache_write_per_mtok` | `float64` |  | — |
| `orchestration.pricing.models[].power_watts` | `float64` |  | — |
| `orchestration.pricing.electricity_price_per_kwh` | `*float64` |  | `QUICBAAS_ORCHESTRATION_PRICING_ELECTRICITY_PRICE_PER_KWH` ¹ |
| `orchestration.pricing.engine_power_watts` | `map[string]float64` |  | — |
| `orchestration.pricing.engine_devices` | `map[string]string` |  | — |
| `orchestration.pricing.telemetry_retention` | `time.Duration` |  | `QUICBAAS_ORCHESTRATION_PRICING_TELEMETRY_RETENTION` ¹ |
| `orchestration.pricing.tenants.<name>.models` | `[]ModelPriceConfig` |  | — |
| `orchestration.pricing.tenants.<name>.models[].model` | `string` |  | — |
| `orchestration.pricing.tenants.<name>.models[].aliases` | `[]string` |  | — |
| `orchestration.pricing.tenants.<name>.models[].engine` | `string` |  | — |
| `orchestration.pricing.tenants.<name>.models[].provider` | `string` |  | — |
| `orchestration.pricing.tenants.<name>.models[].input_per_mtok` | `float64` |  | — |
| `orchestration.pricing.tenants.<name>.models[].output_per_mtok` | `float64` |  | — |
| `orchestration.pricing.tenants.<name>.models[].cache_read_per_mtok` | `float64` |  | — |
| `orchestration.pricing.tenants.<name>.models[].cache_write_per_mtok` | `float64` |  | — |
| `orchestration.pricing.tenants.<name>.models[].power_watts` | `float64` |  | — |
| `orchestration.pricing.tenants.<name>.electricity_price_per_kwh` | `*float64` |  | — |
| `orchestration.pricing.tenants.<name>.engine_power_watts` | `map[string]float64` |  | — |

### sdlc

`sdlc.worker_image.npm_registry_url` must be an absolute `https` URL; any other value is refused at load.

| Key | Type | Default | Environment |
|---|---|---|---|
| `sdlc.enabled` | `bool` | `false` | `QUICBAAS_SDLC_ENABLED` |
| `sdlc.issue_page_limit` | `int` | `50` | `QUICBAAS_SDLC_ISSUE_PAGE_LIMIT` |
| `sdlc.checkout_root` | `string` | `"/workspace"` | `QUICBAAS_SDLC_CHECKOUT_ROOT` |
| `sdlc.triage_agent.agent_id` | `string` |  | `QUICBAAS_SDLC_TRIAGE_AGENT_AGENT_ID` |
| `sdlc.triage_agent.pool_id` | `string` |  | `QUICBAAS_SDLC_TRIAGE_AGENT_POOL_ID` |
| `sdlc.repo_hosts` | `[]string` |  | `QUICBAAS_SDLC_REPO_HOSTS` ¹ |
| `sdlc.allow_local_repos` | `bool` |  | `QUICBAAS_SDLC_ALLOW_LOCAL_REPOS` |
| `sdlc.merge_attempts` | `int` | `6` | `QUICBAAS_SDLC_MERGE_ATTEMPTS` |
| `sdlc.rulers.default` | `[]string` |  | `QUICBAAS_SDLC_RULERS_DEFAULT` ¹ |
| `sdlc.rulers.tenants` | `map[string][]string` |  | — |
| `sdlc.surfacing.retry_attempts` | `int` | `5` | `QUICBAAS_SDLC_SURFACING_RETRY_ATTEMPTS` |
| `sdlc.surfacing.retry_interval` | `time.Duration` | 2m | `QUICBAAS_SDLC_SURFACING_RETRY_INTERVAL` |
| `sdlc.surfacing.post_timeout` | `time.Duration` | 30s | `QUICBAAS_SDLC_SURFACING_POST_TIMEOUT` |
| `sdlc.label_reconcile.interval` | `time.Duration` | 5m | `QUICBAAS_SDLC_LABEL_RECONCILE_INTERVAL` |
| `sdlc.label_reconcile.forge_interval` | `time.Duration` | 200ms | `QUICBAAS_SDLC_LABEL_RECONCILE_FORGE_INTERVAL` |
| `sdlc.webhook.max_body` | `int64` | 1 MiB (1048576) | `QUICBAAS_SDLC_WEBHOOK_MAX_BODY` |
| `sdlc.webhook.public_url` | `string` |  | `QUICBAAS_SDLC_WEBHOOK_PUBLIC_URL` |
| `sdlc.forge.read_timeout` | `time.Duration` | 30s | `QUICBAAS_SDLC_FORGE_READ_TIMEOUT` |
| `sdlc.forge.write_timeout` | `time.Duration` | 1m | `QUICBAAS_SDLC_FORGE_WRITE_TIMEOUT` |
| `sdlc.forge.heavy_write_timeout` | `time.Duration` | 5m | `QUICBAAS_SDLC_FORGE_HEAVY_WRITE_TIMEOUT` |
| `sdlc.forge.read_attempts` | `int` | `3` | `QUICBAAS_SDLC_FORGE_READ_ATTEMPTS` |
| `sdlc.forge.retry_backoff` | `time.Duration` | 1s | `QUICBAAS_SDLC_FORGE_RETRY_BACKOFF` |
| `sdlc.forge.token_commands.<name>.argv` | `[]string` |  | — |
| `sdlc.forge.token_commands.<name>.refresh_before` | `time.Duration` |  | — |
| `sdlc.forge.token_commands.<name>.timeout` | `time.Duration` |  | — |
| `sdlc.forge.token_commands.<name>.allowed_base_urls` | `[]string` |  | — |
| `sdlc.forge.token_commands.<name>.grants` | `[]SDLCForgeTokenGrant` |  | — |
| `sdlc.forge.token_commands.<name>.grants[].tenant` | `string` |  | — |
| `sdlc.forge.token_commands.<name>.grants[].base_url` | `string` |  | — |
| `sdlc.forge.token_commands.<name>.grants[].repositories` | `[]string` |  | — |
| `sdlc.triage_sweep_interval` | `time.Duration` |  | `QUICBAAS_SDLC_TRIAGE_SWEEP_INTERVAL` |
| `sdlc.review_sweep_interval` | `time.Duration` |  | `QUICBAAS_SDLC_REVIEW_SWEEP_INTERVAL` |
| `sdlc.unblock_sweep_interval` | `time.Duration` |  | `QUICBAAS_SDLC_UNBLOCK_SWEEP_INTERVAL` |
| `sdlc.worker_image.enabled` | `bool` | `true` | `QUICBAAS_SDLC_WORKER_IMAGE_ENABLED` |
| `sdlc.worker_image.repository` | `string` | `"quicbaas-software-factory-worker"` | `QUICBAAS_SDLC_WORKER_IMAGE_REPOSITORY` |
| `sdlc.worker_image.registry` | `string` |  | `QUICBAAS_SDLC_WORKER_IMAGE_REGISTRY` |
| `sdlc.worker_image.registry_username` | `string` |  | `QUICBAAS_SDLC_WORKER_IMAGE_REGISTRY_USERNAME` |
| `sdlc.worker_image.registry_token_secret` | `string` |  | `QUICBAAS_SDLC_WORKER_IMAGE_REGISTRY_TOKEN_SECRET` |
| `sdlc.worker_image.registry_token_tenant` | `string` |  | `QUICBAAS_SDLC_WORKER_IMAGE_REGISTRY_TOKEN_TENANT` |
| `sdlc.worker_image.npm_registry_url` | `string` | `"https://registry.npmjs.org"` | `QUICBAAS_SDLC_WORKER_IMAGE_NPM_REGISTRY_URL` |
| `sdlc.worker_image.refresh_interval` | `time.Duration` | 24h | `QUICBAAS_SDLC_WORKER_IMAGE_REFRESH_INTERVAL` |
| `sdlc.worker_image.pass_timeout` | `time.Duration` | 1h | `QUICBAAS_SDLC_WORKER_IMAGE_PASS_TIMEOUT` |
| `sdlc.worker_image.smoke_backend` | `string` | `"claude"` | `QUICBAAS_SDLC_WORKER_IMAGE_SMOKE_BACKEND` |
| `sdlc.worker_image.smoke_model` | `string` | `"claude-opus-5-5"` | `QUICBAAS_SDLC_WORKER_IMAGE_SMOKE_MODEL` |
| `sdlc.worker_image.smoke_host` | `string` |  | `QUICBAAS_SDLC_WORKER_IMAGE_SMOKE_HOST` |
| `sdlc.inference.providers` | `[]SDLCInferenceProvider` | `[]SDLCInferenceProvider{ {ID: "ollama", Local: true, ReviewerBackend: "opencode", DisplayName: "Ollama"}, }` | — |
| `sdlc.inference.providers[].id` | `string` |  | — |
| `sdlc.inference.providers[].local` | `bool` |  | — |
| `sdlc.inference.providers[].reviewer_backend` | `string` |  | — |
| `sdlc.inference.providers[].display_name` | `string` |  | — |
| `sdlc.inference.families` | `[]SDLCModelFamily` | `[]SDLCModelFamily{ {Name: "anthropic", Backends: []string{"claude", "claude-code"}, Prefixes: []string{"anthropic/", "claude-"}, RefusesReview: true}, {Name: "openai", Backends: []string{"codex"}, Prefixes: []string{"openai/", "gpt-"}}, {Name: "qwen", Backends: []string{"qwen"}, Prefixes: []string{"qwen/", "qwen", "review-"}}, }` | — |
| `sdlc.inference.families[].name` | `string` |  | — |
| `sdlc.inference.families[].backends` | `[]string` |  | — |
| `sdlc.inference.families[].prefixes` | `[]string` |  | — |
| `sdlc.inference.families[].refuses_review` | `bool` |  | — |

### seal

| Key | Type | Default | Environment |
|---|---|---|---|
| `seal.enabled` | `bool` | `false` | `QUICBAAS_SEAL_ENABLED` |
| `seal.strategy` | `string` | `"passphrase"` | `QUICBAAS_SEAL_STRATEGY` |
| `seal.mode` | `string` | `"manual"` | `QUICBAAS_SEAL_MODE` ¹ |
| `seal.threshold` | `int` | `2` | `QUICBAAS_SEAL_THRESHOLD` |
| `seal.total_shares` | `int` | `3` | `QUICBAAS_SEAL_TOTAL_SHARES` |
| `seal.barrier_dir` | `string` |  | `QUICBAAS_SEAL_BARRIER_DIR` ¹ |
| `seal.preference_order` | `[]string` | `[]string{"passphrase"}` | `QUICBAAS_SEAL_PREFERENCE_ORDER` ¹ |
| `seal.recovery_enabled` | `bool` | `true` | `QUICBAAS_SEAL_RECOVERY_ENABLED` ¹ |
| `seal.recovery_threshold` | `int` | `3` | `QUICBAAS_SEAL_RECOVERY_THRESHOLD` ¹ |
| `seal.recovery_total` | `int` | `5` | `QUICBAAS_SEAL_RECOVERY_TOTAL` ¹ |
| `seal.awskms.region` | `string` |  | `QUICBAAS_SEAL_AWSKMS_REGION` ¹ |
| `seal.awskms.key_id` | `string` |  | `QUICBAAS_SEAL_AWSKMS_KEY_ID` ¹ |
| `seal.awskms.access_key_id` | `string` |  | `QUICBAAS_SEAL_AWSKMS_ACCESS_KEY_ID` ¹ |
| `seal.awskms.secret_access_key` | `string` |  | `QUICBAAS_SEAL_AWSKMS_SECRET_ACCESS_KEY` ¹ |
| `seal.awskms.session_token` | `string` |  | `QUICBAAS_SEAL_AWSKMS_SESSION_TOKEN` ¹ |
| `seal.awskms.endpoint` | `string` |  | `QUICBAAS_SEAL_AWSKMS_ENDPOINT` ¹ |
| `seal.gcpkms.project_id` | `string` |  | `QUICBAAS_SEAL_GCPKMS_PROJECT_ID` ¹ |
| `seal.gcpkms.location_id` | `string` |  | `QUICBAAS_SEAL_GCPKMS_LOCATION_ID` ¹ |
| `seal.gcpkms.key_ring_id` | `string` |  | `QUICBAAS_SEAL_GCPKMS_KEY_RING_ID` ¹ |
| `seal.gcpkms.key_id` | `string` |  | `QUICBAAS_SEAL_GCPKMS_KEY_ID` ¹ |
| `seal.gcpkms.credentials_file` | `string` |  | `QUICBAAS_SEAL_GCPKMS_CREDENTIALS_FILE` ¹ |
| `seal.gcpkms.endpoint` | `string` |  | `QUICBAAS_SEAL_GCPKMS_ENDPOINT` ¹ |
| `seal.azurekv.vault_url` | `string` |  | `QUICBAAS_SEAL_AZUREKV_VAULT_URL` ¹ |
| `seal.azurekv.key_name` | `string` |  | `QUICBAAS_SEAL_AZUREKV_KEY_NAME` ¹ |
| `seal.azurekv.tenant_id` | `string` |  | `QUICBAAS_SEAL_AZUREKV_TENANT_ID` ¹ |
| `seal.azurekv.client_id` | `string` |  | `QUICBAAS_SEAL_AZUREKV_CLIENT_ID` ¹ |
| `seal.azurekv.client_secret` | `string` |  | `QUICBAAS_SEAL_AZUREKV_CLIENT_SECRET` ¹ |
| `seal.vault.address` | `string` |  | `QUICBAAS_SEAL_VAULT_ADDRESS` ¹ |
| `seal.vault.token` | `string` |  | `QUICBAAS_SEAL_VAULT_TOKEN` ¹ |
| `seal.vault.transit_path` | `string` | `"transit"` | `QUICBAAS_SEAL_VAULT_TRANSIT_PATH` ¹ |
| `seal.vault.key_name` | `string` |  | `QUICBAAS_SEAL_VAULT_KEY_NAME` ¹ |
| `seal.vault.namespace` | `string` |  | `QUICBAAS_SEAL_VAULT_NAMESPACE` ¹ |
| `seal.vault.tls_skip_verify` | `bool` |  | `QUICBAAS_SEAL_VAULT_TLS_SKIP_VERIFY` ¹ |
| `seal.tpm2.device` | `string` | `"/dev/tpmrm0"` | `QUICBAAS_SEAL_TPM2_DEVICE` ¹ |
| `seal.tpm2.pcr` | `uint` |  | `QUICBAAS_SEAL_TPM2_PCR` ¹ |
| `seal.tpm2.pcr_bank` | `string` | `"SHA256"` | `QUICBAAS_SEAL_TPM2_PCR_BANK` ¹ |
| `seal.tpm2.srk_handle` | `uint32` |  | `QUICBAAS_SEAL_TPM2_SRK_HANDLE` ¹ |
| `seal.tpm2.key_dir` | `string` |  | `QUICBAAS_SEAL_TPM2_KEY_DIR` ¹ |
| `seal.tpm2.use_simulator` | `bool` |  | `QUICBAAS_SEAL_TPM2_USE_SIMULATOR` ¹ |
| `seal.tpm2.simulator_host` | `string` |  | `QUICBAAS_SEAL_TPM2_SIMULATOR_HOST` ¹ |
| `seal.tpm2.simulator_port` | `int` |  | `QUICBAAS_SEAL_TPM2_SIMULATOR_PORT` ¹ |
| `seal.pkcs11.library` | `string` |  | `QUICBAAS_SEAL_PKCS11_LIBRARY` ¹ |
| `seal.pkcs11.token_label` | `string` |  | `QUICBAAS_SEAL_PKCS11_TOKEN_LABEL` ¹ |
| `seal.pkcs11.slot` | `*int` |  | `QUICBAAS_SEAL_PKCS11_SLOT` ¹ |
| `seal.pkcs11.pin` | `string` |  | `QUICBAAS_SEAL_PKCS11_PIN` ¹ |
| `seal.pkcs11.key_label` | `string` |  | `QUICBAAS_SEAL_PKCS11_KEY_LABEL` ¹ |

### ca

| Key | Type | Default | Environment |
|---|---|---|---|
| `ca.root_common_name` | `string` | `"QuicBaaS Root CA"` | `QUICBAAS_CA_ROOT_COMMON_NAME` ¹ |
| `ca.root_organization` | `string` | `"QuicBaaS"` | `QUICBAAS_CA_ROOT_ORGANIZATION` ¹ |
| `ca.root_valid_years` | `int` | `10` | `QUICBAAS_CA_ROOT_VALID_YEARS` ¹ |
| `ca.root_key_algorithm` | `string` | `"ECDSA"` | `QUICBAAS_CA_ROOT_KEY_ALGORITHM` ¹ |
| `ca.root_key_curve` | `string` | `"P-256"` | `QUICBAAS_CA_ROOT_KEY_CURVE` ¹ |
| `ca.intermediate_enabled` | `bool` | `true` | `QUICBAAS_CA_INTERMEDIATE_ENABLED` ¹ |
| `ca.intermediate_common_name` | `string` | `"QuicBaaS Intermediate CA"` | `QUICBAAS_CA_INTERMEDIATE_COMMON_NAME` ¹ |
| `ca.intermediate_valid_years` | `int` | `5` | `QUICBAAS_CA_INTERMEDIATE_VALID_YEARS` ¹ |
| `ca.intermediate_key_algorithm` | `string` | `"ECDSA"` | `QUICBAAS_CA_INTERMEDIATE_KEY_ALGORITHM` ¹ |
| `ca.intermediate_key_curve` | `string` | `"P-256"` | `QUICBAAS_CA_INTERMEDIATE_KEY_CURVE` ¹ |
| `ca.default_validity_days` | `int` | `365` | `QUICBAAS_CA_DEFAULT_VALIDITY_DAYS` ¹ |
| `ca.include_localhost_sans` | `bool` | `true` | `QUICBAAS_CA_INCLUDE_LOCALHOST_SANS` ¹ |
| `ca.keys_dir` | `string` |  | `QUICBAAS_CA_KEYS_DIR` ¹ |
| `ca.keystore_type` | `string` |  | `QUICBAAS_CA_KEYSTORE_TYPE` ¹ |
| `ca.root_key_password` | `string` |  | `QUICBAAS_CA_ROOT_KEY_PASSWORD` ¹ |
| `ca.tcg.trust_anchor_paths` | `[]string` |  | `QUICBAAS_CA_TCG_TRUST_ANCHOR_PATHS` ¹ |

### databases

| Key | Type | Default | Environment |
|---|---|---|---|
| `databases.enabled` | `bool` | `false` | `QUICBAAS_DATABASES_ENABLED` ¹ |
| `databases.data_dir` | `string` | `"data"` | `QUICBAAS_DATABASES_DATA_DIR` ¹ |
| `databases.max_per_tenant` | `int` | `50` | `QUICBAAS_DATABASES_MAX_PER_TENANT` ¹ |
| `databases.default_backend` | `string` | `"pebble"` | `QUICBAAS_DATABASES_DEFAULT_BACKEND` ¹ |
| `databases.default_engine` | `string` | `"kv"` | `QUICBAAS_DATABASES_DEFAULT_ENGINE` ¹ |
| `databases.allowed_engines` | `[]string` | `[]string{"kv", "timeseries", "vector"}` | `QUICBAAS_DATABASES_ALLOWED_ENGINES` ¹ |
| `databases.allowed_backends` | `[]string` | `[]string{"memory", "pebble"}` | `QUICBAAS_DATABASES_ALLOWED_BACKENDS` ¹ |
| `databases.enable_per_database_encryption` | `bool` | `true` | `QUICBAAS_DATABASES_ENABLE_PER_DATABASE_ENCRYPTION` ¹ |

### xkms

| Key | Type | Default | Environment |
|---|---|---|---|
| `xkms.url` | `string` |  | `QUICBAAS_XKMS_URL` ¹ |
| `xkms.token` | `string` |  | `QUICBAAS_XKMS_TOKEN` ¹ |

### crypto

| Key | Type | Default | Environment |
|---|---|---|---|
| `crypto.backend` | `BackendType` |  | `QUICBAAS_CRYPTO_BACKEND` ¹ |
| `crypto.key_ref` | `string` |  | `QUICBAAS_CRYPTO_KEY_REF` ¹ |
| `crypto.subsystems.kms.backend` | `BackendType` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_KMS_BACKEND` ¹ |
| `crypto.subsystems.kms.key_ref` | `string` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_KMS_KEY_REF` ¹ |
| `crypto.subsystems.ca.backend` | `BackendType` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_CA_BACKEND` ¹ |
| `crypto.subsystems.ca.key_ref` | `string` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_CA_KEY_REF` ¹ |
| `crypto.subsystems.pin.backend` | `BackendType` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_PIN_BACKEND` ¹ |
| `crypto.subsystems.pin.key_ref` | `string` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_PIN_KEY_REF` ¹ |
| `crypto.subsystems.barrier_aead.backend` | `BackendType` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_BARRIER_AEAD_BACKEND` ¹ |
| `crypto.subsystems.barrier_aead.key_ref` | `string` |  | `QUICBAAS_CRYPTO_SUBSYSTEMS_BARRIER_AEAD_KEY_REF` ¹ |

### bootstrap

| Key | Type | Default | Environment |
|---|---|---|---|
| `bootstrap.seed` | `*string` |  | `QUICBAAS_BOOTSTRAP_SEED` |
| `bootstrap.seed_trust` | `*string` |  | `QUICBAAS_BOOTSTRAP_SEED_TRUST` |

### plugin_host

| Key | Type | Default | Environment |
|---|---|---|---|
| `plugin_host.enabled` | `bool` | `false` | `QUICBAAS_PLUGIN_HOST_ENABLED` |

### trust

| Key | Type | Default | Environment |
|---|---|---|---|
| `trust` | `Config` of `sdk/go/xkms/trust/resolver` |  | — |
