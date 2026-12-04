# QuicBaaS Production Deployment Checklist

> **Status: REFERENCE** · Last verified: 2026-10-02
> Production deployment checklist for QuicBaaS.

A step-by-step checklist for deploying QuicBaaS in production environments.

## 1. Pre-Deployment Validation

### 1.1 Hardware Requirements

| Resource | Minimum | Recommended | Notes |
|----------|---------|-------------|-------|
| CPU | 4 cores | 8+ cores | More cores for concurrent compactions |
| RAM | 8 GB | 32+ GB | Cache + memtables + application |
| Disk | 100 GB SSD | 500+ GB NVMe | SSD required for production |
| Network | 1 Gbps | 10 Gbps | Low latency between nodes |

**Checklist:**

- [ ] Verify CPU meets minimum requirements (4+ cores)
- [ ] Verify RAM meets minimum requirements (8+ GB)
- [ ] Verify disk is SSD/NVMe with adequate IOPS (recommend 3000+ IOPS)
- [ ] Verify disk space sufficient for data + 3x space amplification during compaction
- [ ] Verify network bandwidth between cluster nodes (minimum 1 Gbps)
- [ ] Verify network latency between nodes (<10ms for same datacenter)

### 1.2 Software Prerequisites

- [ ] Operating system: Linux (kernel 4.15+), or macOS for development
- [ ] Go runtime not required (statically compiled binary)
- [ ] Required utilities installed: `curl`, `openssl`
- [ ] System time synchronized via NTP
- [ ] File descriptor limits increased (see below)
- [ ] Docker installed if using container deployment

The container image carries the docker CLI and git. A containerised daemon that runs the SDLC pipeline needs the host's docker socket mounted (`-v /var/run/docker.sock:/var/run/docker.sock`) and runs in a group that may use it (`--group-add` with the socket's group ID). Without the mount, worker and train jobs fail to start.

**System Tuning:**

```bash
# /etc/security/limits.conf
quicbaas soft nofile 65535
quicbaas hard nofile 65535
quicbaas soft nproc 32768
quicbaas hard nproc 32768

# /etc/sysctl.conf
net.core.somaxconn = 65535
net.ipv4.tcp_max_syn_backlog = 65535
vm.swappiness = 1
vm.dirty_ratio = 40
vm.dirty_background_ratio = 10
```

- [ ] File descriptor limits set (minimum 65535)
- [ ] TCP connection limits configured
- [ ] Swap minimized (`vm.swappiness=1`)
- [ ] Dirty page settings optimized for SSDs

### 1.3 Network Configuration

**Required Ports:**

`quicbaasd`'s built-in defaults are 8443 (REST), 9443 (gRPC) and 11443 (MCP), bound to 127.0.0.1. A clustered deployment such as `configs/raft-3-node/` overrides them to the ports below on 0.0.0.0. Open the ports your deployed config names.

| Port | Protocol | Purpose | Exposure |
|------|----------|---------|----------|
| 8081 | TCP and UDP | REST API: also the web UI, `/metrics`, `/health`, OIDC, WebAuthn, the ACME directory, the SDLC webhook and WebSocket/MQTT. UDP carries HTTP/3 on the same port. | Application networks and Prometheus |
| 9091 | TCP | gRPC API | Application networks |
| 11081 | TCP | MCP | Application networks |
| 63000 | UDP | Raft consensus (QUIC) | The other cluster members only |

There is no separate metrics, pprof or etcd port. Raft and MCP bind only after unseal. Before unseal, REST (TCP only), gRPC and the Unix socket bind to `server.sealed_bind_host` (127.0.0.1 by default), so run the unseal ceremony on the node or through a tunnel. `quicbaas fleet serve` also defaults to 9091: do not run a fleet daemon on a cluster node unless you move it off that port.

**Firewall Rules Checklist:**

- [ ] Allow port 8081 TCP and UDP (REST API, HTTP/3) from application networks and the metrics scraper
- [ ] Allow port 9091 TCP (gRPC API) from application networks
- [ ] Allow port 11081 TCP (MCP) from application networks
- [ ] Allow port 63000 UDP (Raft) between cluster nodes only
- [ ] Block all other inbound traffic
- [ ] Configure outbound rules for object storage backends (if used)

```bash
# Example iptables rule for node-to-node Raft traffic
iptables -A INPUT -p udp --dport 63000 -s <node-cidr> -j ACCEPT
```

- [ ] DNS resolution working for all node hostnames
- [ ] Static IPs or stable DNS names for all cluster nodes
- [ ] Load balancer configured (if using external access)

---

## 2. Security Checklist

### 2.1 TLS/mTLS Configuration

**Client TLS (API endpoints):**

- [ ] Generate or obtain TLS certificates for client connections
- [ ] Configure certificate chain (server cert + intermediate + root CA)
- [ ] Set minimum TLS version to 1.2 or higher
- [ ] Select secure cipher suites

```yaml
# quicbaas.yaml
security:
  tls_enabled: true
  tls_cert_file: /etc/quicbaas/certs/server.crt
  tls_key_file: /etc/quicbaas/certs/server.key
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  tls_client_auth: true  # Enable mTLS for clients
```

- [ ] TLS certificates generated and deployed to all nodes
- [ ] Certificate expiration monitoring configured
- [ ] Certificate rotation plan documented

**Raft mTLS (cluster communication):**

- [ ] Generate separate certificates for Raft communication
- [ ] Configure mutual TLS for all Raft traffic
- [ ] Verify all nodes use same CA for validation

```yaml
# quicbaas.yaml
raft:
  mutual_tls: true
  # Certificate paths configured separately for Raft
```

- [ ] Raft mTLS enabled (`mutual_tls: true`)
- [ ] Raft certificates deployed to all nodes
- [ ] Certificate CN/SAN matches node addresses

### 2.2 Certificate Management

- [ ] Certificate Authority (CA) established or external CA selected
- [ ] Private keys protected with restrictive permissions (`chmod 600`)
- [ ] Certificate rotation procedure documented (Raft replica certificates are renewed on their existing key; see [Kubernetes](kubernetes.md#renewing-a-raft-certificate))
- [ ] Automated certificate renewal configured (Let's Encrypt, cert-manager)
- [ ] Certificate expiration alerts configured (minimum 30 days before expiry)

```bash
# Generate CA (if self-signed)
openssl genrsa -out ca.key 4096
openssl req -x509 -new -nodes -key ca.key -sha256 -days 1826 -out ca.crt

# Generate server certificate
openssl genrsa -out server.key 2048
openssl req -new -key server.key -out server.csr
openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -out server.crt -days 365
```

### 2.3 FIPS Mode Considerations

For deployments requiring FIPS 140-2 compliance:

- [ ] Build QuicBaaS with FIPS-enabled Go toolchain
- [ ] Use FIPS-approved cryptographic algorithms only
- [ ] Enable FIPS mode in configuration

```yaml
security:
  fips_mode: true
```

- [ ] Verify AES-256-GCM used for encryption
- [ ] Verify SHA-256 or higher used for hashing
- [ ] Document FIPS compliance boundaries

### 2.4 Authentication Setup

**JWT Authentication:**

- [ ] Configure a hardware-backed xkms backend (TPM 2.0 or PKCS#11) so the auto-generated ES256 signing key is hardware-protected
- [ ] Configure token TTL (recommended 1 hour or less)
- [ ] Set up refresh token mechanism
- [ ] Configure token revocation

```yaml
# quicbaas.yaml (when IAM module enabled)
iam:
  enabled: true
  auth:
    local:
      enabled: true
      token_ttl: 1h
```

There is no JWT secret to generate or manage: the ES256 signing key is created inside the configured xkms backend on first boot and never leaves the keystore.

**OIDC Integration:**

- [ ] Register QuicBaaS with identity provider (Okta, Azure AD, etc.)
- [ ] Configure redirect URIs
- [ ] Set up token validation
- [ ] Test SSO flow end-to-end

```yaml
iam:
  oidc:
    issuer: "https://identity.example.com"
    client_id: ${OIDC_CLIENT_ID}
    client_secret: ${OIDC_CLIENT_SECRET}
```

- [ ] JWT signing key resides in the xkms keystore (verify no key material in config files or environment)
- [ ] API keys rotated if used
- [ ] Default credentials changed/removed

### 2.5 RBAC/ABAC Configuration

**RBAC Setup:**

- [ ] Define roles based on principle of least privilege
- [ ] Create admin, operator, and read-only roles at minimum
- [ ] Disable anonymous access for production

```yaml
security:
  authorization:
    provider: "rbac"
    rbac:
      enabled: true
      default_role: ""  # Empty = deny unauthenticated
      allow_anonymous: false  # Disable for production
```

**ABAC Setup (Advanced):**

- [ ] Define attribute-based policies
- [ ] Test policies with representative scenarios
- [ ] Enable policy caching for performance

```yaml
security:
  authorization:
    provider: "abac"
    abac:
      enabled: true
      cache_ttl: "5m"
      policy_dir: /etc/quicbaas/policies
```

- [ ] Default deny policy in place
- [ ] Admin accounts use MFA (if IAM enabled)
- [ ] Service accounts have minimal required permissions

### 2.6 Audit Logging Setup

- [ ] Enable audit logging for security events
- [ ] Configure log destination (file, syslog, SIEM)
- [ ] Set retention policy
- [ ] Test log completeness

```yaml
security:
  audit_log_enabled: true
  audit_log_file: /var/log/quicbaas/audit.log
  authorization:
    audit:
      enabled: true
      log_denied: true
      log_allowed: false  # Enable for verbose logging
```

- [ ] Audit logs written to persistent storage
- [ ] Log rotation configured
- [ ] Log shipping to central SIEM (if applicable)
- [ ] Audit log access restricted to security team

---

## 3. High Availability Setup

### 3.1 Minimum Node Count

| Configuration | Nodes | Fault Tolerance | Use Case |
|---------------|-------|-----------------|----------|
| Minimum | 3 | 1 node failure | Small production |
| Recommended | 5 | 2 node failures | Standard production |
| High Availability | 7 | 3 node failures | Critical systems |

**Checklist:**

- [ ] Minimum 3 nodes deployed for Raft quorum
- [ ] Odd number of nodes configured
- [ ] Nodes distributed across failure domains (racks, availability zones)
- [ ] Node IDs assigned (unique positive integers)

### 3.2 Raft Configuration

```yaml
# quicbaas.yaml
raft:
  node_id: 1  # Unique per node
  election_rtt: 10
  heartbeat_rtt: 1
  rtt_millisecond: 200  # Base RTT (tune for network)
  snapshot_entries: 10000
  compaction_overhead: 5000
  request_timeout: 5s
  raft_address: "node1.example.com:63000"
  max_in_mem_log_size: 67108864  # 64MB
```

**Tuning for Environment:**

Same datacenter (low latency):
```yaml
raft:
  rtt_millisecond: 50
  election_rtt: 20
  heartbeat_rtt: 2
```

Cross-region (high latency):
```yaml
raft:
  rtt_millisecond: 500
  election_rtt: 10
  heartbeat_rtt: 1
```

- [ ] RTT configured appropriately for network latency
- [ ] Election timeout allows for 2-3 missed heartbeats
- [ ] Snapshot entries tuned for write volume
- [ ] All nodes have consistent Raft configuration

### 3.3 Cluster Membership Configuration

The three nodes of a cluster bootstrap one Raft group from the same member
list, in `id=host:port` form; each node names itself with `node_id` and the
address it advertises with `raft_address`. Raft runs over QUIC (UDP) with
mutual TLS, so every node carries its own certificate from one cluster CA.

Every founder must also list the other two founders' Raft identities in
`member_identities`, as `<node_id>=spki:<sha256>`: the SHA-256, in hex, of
each founder certificate's SubjectPublicKeyInfo. The node derives its own
identity from its certificate. Without the other founders' identities the
cluster refuses to bootstrap. Derive them from the certificates; on node 1:

```bash
spki() { openssl x509 -in "$1" -noout -pubkey |
  openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1; }
printf '2=spki:%s\n3=spki:%s\n' "$(spki node2.crt)" "$(spki node3.crt)"
```

```yaml
raft:
  node_id: 1                     # 2 and 3 on the other nodes
  deployment_id: 1               # the same on every node of the cluster
  raft_address: "node1.example.com:63000"
  join_addresses:
    - "1=node1.example.com:63000"
    - "2=node2.example.com:63000"
    - "3=node3.example.com:63000"
  member_identities:            # the other founders; node 2 lists 1 and 3
    - "2=spki:<sha256 of node2.crt SubjectPublicKeyInfo>"
    - "3=spki:<sha256 of node3.crt SubjectPublicKeyInfo>"
  mutual_tls: true
  tls_ca_file: /etc/quicbaas/raft-tls/ca.crt
  tls_cert_file: /etc/quicbaas/raft-tls/node1.crt
  tls_key_file: /etc/quicbaas/raft-tls/node1.key
```

A node added to a running cluster starts with `raft.join: true` and is added
through the leader; it never bootstraps.

- [ ] Every node runs the same go-quicbaas release tag
- [ ] `deployment_id` identical, and `node_id` unique, on every node
- [ ] `join_addresses` identical on every node and lists all three members
- [ ] member_identities on every founder lists the other two founders' spki identities
- [ ] UDP 63000 open between the nodes only
- [ ] Per-node Raft certificates issued by one cluster CA

### 3.3a Kubernetes

`deployments/kubernetes` is the cluster as a kustomization
([kubernetes.md](kubernetes.md) is the guide):

- [ ] `kustomization.yaml`'s `newTag` is set to a release that serves REST (not `0.16.0-alpha` or `0.16.1-alpha`)
- [ ] Secrets `quicbaas-raft-tls` (CA and member identities), `quicbaas-raft-keys` (one certificate and key per pod), `quicbaas-server-tls` (the REST/gRPC serving certificate, a `kubernetes.io/tls` Secret with `tls.crt` and `tls.key`) and `quicbaas-seal`, and ConfigMap `quicbaas-identity` (the SPIFFE trust domain), created first
- [ ] The three pods land on three distinct nodes (required anti-affinity)
- [ ] The PodDisruptionBudget (`minAvailable: 2`) is in place before any node drain
- [ ] Upgrades apply the new `newTag`, then run `deployments/kubernetes/rolling-upgrade.sh`; no pod is deleted by hand
- [ ] The StorageClass behind the `data` claims is SSD-backed with `reclaimPolicy: Retain`
- [ ] `kubectl -n quicbaas get pods` shows three ready pods before clients are pointed at the `quicbaas` Service

### 3.4 Load Balancer Setup

- [ ] Layer 4 (TCP) load balancer configured for gRPC (`server.grpc.port`, 9443 by default; 9091 in the example cluster configuration `configs/raft-3-node/`)
- [ ] Layer 7 (HTTP) load balancer configured for REST (`server.rest.port`, 8443 by default; 8081 in the example cluster configuration `configs/raft-3-node/`)
- [ ] Health checks configured for each endpoint
- [ ] Session affinity disabled (stateless protocols)
- [ ] Connection draining enabled for graceful shutdown

**Health Check Endpoints:**

```
GET /health          # Basic health check
GET /health/ready    # Readiness (accepting traffic)
GET /health/live     # Liveness (process running)
```

**Load Balancer Health Check Configuration:**

| Setting | Value |
|---------|-------|
| Protocol | HTTP |
| Path | /health/ready |
| Port | 8080 |
| Interval | 10 seconds |
| Timeout | 5 seconds |
| Healthy threshold | 2 |
| Unhealthy threshold | 3 |

- [ ] Load balancer health checks passing
- [ ] Traffic distributes across healthy nodes
- [ ] Failover tested with node shutdown

---

## 4. Backup and Recovery

### 4.1 Backup Schedule Configuration

```yaml
# quicbaas.yaml
backup:
  enabled: true
  storage_backend: "s3"  # Reference to object_storage backend
  default_compression: "zstd"
  default_encryption: "aes-256-gcm"
  encryption_key: ${BACKUP_ENCRYPTION_KEY}
  work_dir: /tmp/quicbaas-backup
  timeout: 30m
```

**Backup Commands:**

```bash
# Manual full backup
quicbaas backup create --type full --name daily-backup

# Incremental backup
quicbaas backup create --type incremental --name hourly-backup

# List backups
quicbaas backup list

# Verify backup integrity
quicbaas backup verify --name daily-backup
```

**Recommended Schedule:**

| Backup Type | Frequency | Retention |
|-------------|-----------|-----------|
| Full | Daily | 30 days |
| Incremental | Hourly | 7 days |
| Point-in-time | Continuous | 24 hours |

- [ ] Backup storage backend configured (S3, GCS, Azure, local)
- [ ] Backup encryption enabled
- [ ] Backup schedule automated (cron, Kubernetes CronJob)
- [ ] Backup location geographically separate from cluster

### 4.2 Retention Policies

- [ ] Define retention periods per backup type
- [ ] Configure automatic cleanup of expired backups
- [ ] Verify backup storage capacity for retention period
- [ ] Document compliance requirements for retention

### 4.3 Recovery Testing

Recovery should be tested regularly:

- [ ] Document step-by-step recovery procedure
- [ ] Test recovery to staging environment quarterly
- [ ] Measure and document Recovery Time Objective (RTO)
- [ ] Measure and document Recovery Point Objective (RPO)
- [ ] Test partial recovery (single node failure)
- [ ] Test full recovery (complete cluster loss)

**Recovery Commands:**

```bash
# Find the backup ID
quicbaas backup list

# Verify the backup, then restore it (restore also verifies first by default)
quicbaas backup verify <backup-id>
quicbaas backup restore <backup-id>

# Point-in-time recovery
quicbaas backup restore <backup-id> --point-in-time 2025-01-07T10:00:00Z
```

- [ ] Recovery tested within last 90 days
- [ ] Recovery documentation current
- [ ] Recovery time meets SLA requirements

---

## 5. Monitoring and Alerting

### 5.1 Prometheus Metrics Endpoints

QuicBaaS exposes Prometheus metrics at `/metrics` on the REST API port (8080).

```yaml
# prometheus.yml
scrape_configs:
  - job_name: 'quicbaas'
    scrape_interval: 15s
    static_configs:
      - targets:
        - 'node1.example.com:8080'
        - 'node2.example.com:8080'
        - 'node3.example.com:8080'
    scheme: https  # If TLS enabled
    tls_config:
      ca_file: /etc/prometheus/ca.crt
```

- [ ] Prometheus scraping all nodes
- [ ] Metrics endpoint accessible
- [ ] Grafana dashboards deployed

### 5.2 Key Metrics to Monitor

**Availability Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Node health | Node up/down status | `up{job="quicbaas"}` |
| Leader presence | Raft leader elected | `quicbaas_raft_leader_id != 0` |
| Cluster quorum | Healthy node count | `count(up{job="quicbaas"} == 1)` |

**Performance Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Read latency P99 | 99th percentile read time | `histogram_quantile(0.99, rate(quicbaas_request_duration_seconds_bucket{operation="get"}[5m]))` |
| Write latency P99 | 99th percentile write time | `histogram_quantile(0.99, rate(quicbaas_request_duration_seconds_bucket{operation="set"}[5m]))` |
| Throughput | Operations per second | `rate(quicbaas_request_duration_seconds_count[1m])` |
| Error rate | Percentage of failed requests | `rate(quicbaas_request_duration_seconds_count{status="error"}[5m]) / rate(quicbaas_request_duration_seconds_count[5m])` |

**Resource Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Memory usage | Process memory | `process_resident_memory_bytes{job="quicbaas"}` |
| CPU usage | CPU utilization | `rate(process_cpu_seconds_total{job="quicbaas"}[5m])` |
| Disk usage | Storage utilization | `node_filesystem_avail_bytes{mountpoint="/data"}` |
| Goroutines | Go routine count | `go_goroutines{job="quicbaas"}` |

**Storage Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Cache hit rate | Cache effectiveness | `rate(quicbaas_storage_cache_hits_total[5m]) / (rate(quicbaas_storage_cache_hits_total[5m]) + rate(quicbaas_storage_cache_misses_total[5m]))` |
| Compaction backlog | Pending compaction bytes | `quicbaas_storage_compaction_pending_bytes` |

- [ ] Dashboard showing all key metrics
- [ ] Historical data retention configured (minimum 30 days)

### 5.3 Recommended Alert Thresholds

**Critical Alerts (Immediate Action Required):**

| Alert | Condition | Threshold |
|-------|-----------|-----------|
| Node Down | Node unreachable | 1 minute |
| Leader Missing | No Raft leader | 30 seconds |
| Quorum Lost | Healthy nodes < quorum | 30 seconds |
| Disk Full | Available space < 10% | 5 minutes |

**Warning Alerts (Action Within Hours):**

| Alert | Condition | Threshold |
|-------|-----------|-----------|
| High Read Latency | P99 > 100ms | 5 minutes |
| High Write Latency | P99 > 250ms | 5 minutes |
| High Error Rate | Errors > 5% | 5 minutes |
| High Memory | Memory > 90% | 5 minutes |
| High CPU | CPU > 80% | 10 minutes |
| Backup Failed | Backup error | Immediate |
| Backup Too Old | Last backup > 24h | 1 hour |

**Alert Rules (deploy to Prometheus):**

```yaml
# See deployments/prometheus/alerts.yml for complete rules
```

- [ ] Alert rules deployed to Prometheus
- [ ] Alert routing configured (PagerDuty, Slack, email)
- [ ] On-call rotation established
- [ ] Runbooks created for each alert

---

## 6. Performance Tuning

### 6.1 Cache Sizing

The cache improves read performance by keeping frequently accessed data in memory.

**Formula:**

```
cache_size = (working_set_size * 0.1) to (working_set_size * 0.2)
```

**Configuration:**

```yaml
# quicbaas.yaml
storage:
  cache_size: 10737418240  # 10 GB for production

cache:
  enabled: true
  default_ttl: 5m
  max_size: 10000
  cleanup_interval: 1m
  write_through: true
```

| Environment | RAM | Recommended Cache |
|-------------|-----|-------------------|
| Development | 8 GB | 128 MB |
| Small Production | 32 GB | 2-4 GB |
| Medium Production | 64 GB | 10-15 GB |
| Large Production | 128+ GB | 20-30 GB |

- [ ] Cache size configured based on available RAM
- [ ] Cache hit rate monitored (target > 80%)
- [ ] L2 cache (Redis) configured if needed for distributed caching

### 6.2 Connection Limits

```yaml
# quicbaas.yaml
server:
  max_connections: 1000
  read_timeout: 30s
  write_timeout: 30s
  idle_timeout: 60s
  shutdown_timeout: 30s

storage:
  max_open_files: 1000
  max_concurrent_reads: 100
  max_concurrent_writes: 100
```

**Tuning Guidelines:**

| Setting | Small | Medium | Large |
|---------|-------|--------|-------|
| max_connections | 500 | 1000 | 5000 |
| max_open_files | 500 | 1000 | 5000 |
| max_concurrent_reads | 50 | 100 | 500 |
| max_concurrent_writes | 50 | 100 | 500 |

- [ ] Connection limits set based on expected load
- [ ] File descriptor limits support max_open_files
- [ ] Timeout values appropriate for network latency

### 6.3 Graceful Shutdown (durability-critical)

`quicbaasd` must terminate through its own SIGINT/SIGTERM handler. That handler
runs `Server.Shutdown`, which closes the embedded qrdb node and therefore its
PebbleDB. Closing the store is what flushes writes still held in the memtable
and the unsynced WAL block (`SyncWrites: false` — the store is not fsynced per
write). A process that exits without it silently loses every write made since
the last flush.

- [ ] Supervisor sends `SIGTERM` (not `SIGKILL`) and waits for the process to
      exit before restarting. `server.shutdown_timeout` bounds the drain; give
      the supervisor a stop timeout that exceeds it
      (systemd `TimeoutStopSec`, Kubernetes `terminationGracePeriodSeconds`,
      `docker stop -t`).
- [ ] A graceful stop exits **0**. A non-zero exit on `SIGTERM` means something
      terminated the process from inside a signal handler and the store was not
      closed — treat it as a data-loss defect, not a cosmetic exit code.
- [ ] The shutdown log contains `Performing graceful shutdown...` followed by
      `Embedded qrdb node shutdown complete`.

`main()` defers `secure.WipeAll()`, which destroys every live locked-memory
enclave and the process sealer on every orderly exit, and installs no signal
handler: SIGTERM reaches the daemon's own graceful shutdown. Never reintroduce a
handler that exits from inside the signal handler (the memguard-era
`CatchInterrupt` did): it always beats the graceful path and reintroduces the
data loss. The invariant is pinned by `test/integration/durability` and
`TestSecureSubsystem_DoesNotInstallProcessKillingSignalHandler`.

#### Locked-memory budget

At startup, before anything allocates protected memory, `quicbaasd` (and
`quicbaasd init`, for its embedded server) installs one process-wide
locked-memory budget. Every protected buffer and every opened secret admits
against it, so no request path can exhaust the host's `RLIMIT_MEMLOCK` for the
rest of the process.

```yaml
server:
  secure_memory_budget_mib: 0   # QUICBAAS_SERVER_SECURE_MEMORY_BUDGET_MIB
```

| Value | Budget |
|-------|--------|
| `0` (default) | Derived from the host: 64 MiB, or `RLIMIT_MEMLOCK` less 2 MiB of headroom when that is smaller, rounded down to whole pages. An unlimited ceiling (or `CAP_IPC_LOCK`) gets 64 MiB. |
| `> 0` | Used as given, in MiB. |
| `< 0` | Invalid: the daemon refuses to start. |

The daemon refuses to start, with a `SecureMemoryBudgetError` naming the
configured value, when a configured budget exceeds `RLIMIT_MEMLOCK`, when a
derived budget would be under 1 MiB, or when the ceiling cannot be read. The
log line `Secure memory budget: N bytes (configured|default|derived from
RLIMIT_MEMLOCK)` records what was installed.

- [ ] `RLIMIT_MEMLOCK` fits the budget: `ulimit -l`, systemd `LimitMEMLOCK=`,
      or `--ulimit memlock=…` / `--cap-add IPC_LOCK` for a container.
- [ ] A configured budget, if any, is below that ceiling.

### 6.4 Raft Timeouts

**Same Datacenter (low latency <5ms):**

```yaml
raft:
  rtt_millisecond: 50
  election_rtt: 20      # 1 second election timeout
  heartbeat_rtt: 2      # 100ms heartbeat
  request_timeout: 2s
```

**Cross-Region (high latency 50-200ms):**

```yaml
raft:
  rtt_millisecond: 500
  election_rtt: 10      # 5 second election timeout
  heartbeat_rtt: 1      # 500ms heartbeat
  request_timeout: 10s
```

**Hybrid (mixed latency):**

```yaml
raft:
  rtt_millisecond: 200
  election_rtt: 15      # 3 second election timeout
  heartbeat_rtt: 1      # 200ms heartbeat
  request_timeout: 5s
```

- [ ] RTT configured based on measured network latency
- [ ] Election timeout prevents unnecessary elections
- [ ] Heartbeat interval keeps followers synced

### 6.5 Storage Engine Tuning

**Write-Heavy Workloads:**

```yaml
storage:
  mem_table_size: 268435456  # 256 MB
  l0_compaction_threshold: 8
  sync_writes: false  # Async for performance (data loss risk)
```

**Read-Heavy Workloads:**

```yaml
storage:
  cache_size: 21474836480  # 20 GB
  compression_type: "zstd"
  max_concurrent_reads: 500
```

**Balanced Workloads:**

```yaml
storage:
  cache_size: 10737418240  # 10 GB
  mem_table_size: 67108864  # 64 MB
  l0_compaction_threshold: 4
  sync_writes: true
  compression_type: "snappy"
```

- [ ] Storage configuration matches workload profile
- [ ] Compaction keeping pace with writes (L0 files < 12)
- [ ] Write amplification within acceptable range (10-30x)

---

## 7. Final Verification

### 7.1 Pre-Launch Checklist

**Infrastructure:**

- [ ] All nodes provisioned with correct specifications
- [ ] Storage volumes attached and formatted
- [ ] Network connectivity verified between all nodes
- [ ] DNS resolution working
- [ ] Time synchronized across all nodes

**Security:**

- [ ] TLS certificates deployed and valid
- [ ] mTLS enabled for Raft communication
- [ ] Authentication configured and tested
- [ ] Authorization policies deployed
- [ ] Audit logging enabled
- [ ] Firewall rules applied

**High Availability:**

- [ ] Minimum 3 nodes deployed
- [ ] Raft cluster formed and leader elected
- [ ] Cluster status shows all nodes healthy
- [ ] Load balancer health checks passing

**Backup and Recovery:**

- [ ] Backup storage configured
- [ ] Initial backup completed successfully
- [ ] Recovery procedure documented
- [ ] Recovery tested successfully

**Monitoring:**

- [ ] Prometheus scraping all nodes
- [ ] Dashboards deployed and showing data
- [ ] Alert rules configured
- [ ] Alert routing tested

**Performance:**

- [ ] Cache sized appropriately
- [ ] Connection limits set
- [ ] Raft timeouts tuned
- [ ] Load testing completed

### 7.2 Launch Verification Commands

```bash
# Check cluster health
quicbaas cluster status

# Verify all nodes
quicbaas node list

# Check Raft status
quicbaas cluster status --output json | jq '.raft'

# Test basic operations
quicbaas data put test key1 "value1"
quicbaas data get test key1

# Verify replication
# (run on follower node)
quicbaas data get test key1

# Check metrics endpoint
curl -s http://localhost:8080/metrics | head -50

# Verify health endpoints
curl -s http://localhost:8080/health
curl -s http://localhost:8080/health/ready
curl -s http://localhost:8080/health/live
```

### 7.3 Post-Launch Monitoring (First 24 Hours)

- [ ] Monitor error rates (should be < 0.1%)
- [ ] Monitor latency (P99 within expected range)
- [ ] Monitor resource utilization (CPU < 70%, Memory < 80%)
- [ ] Verify no leader elections (indicates stability)
- [ ] Confirm backup completed successfully
- [ ] Review audit logs for unexpected access

---

## Quick Reference

### Essential Configuration File

```yaml
# /etc/quicbaas/quicbaas.yaml - Production configuration
server:
  host: "0.0.0.0"
  # Sealed-window (pre-unseal ceremony/unseal) listeners default to loopback;
  # opt in to "0.0.0.0" only for remote Shamir officer ceremonies.
  sealed_bind_host: "127.0.0.1"
  mode: cluster
  rest:
    enabled: true
    port: 8081
  grpc:
    enabled: true
    port: 9091
  max_connections: 1000

raft:
  node_id: 1  # Change per node
  rtt_millisecond: 200
  election_rtt: 10
  heartbeat_rtt: 1
  deployment_id: 1  # The same on every node
  raft_address: "node1.example.com:63000"  # Change per node
  join_addresses:
    - "1=node1.example.com:63000"
    - "2=node2.example.com:63000"
    - "3=node3.example.com:63000"
  member_identities:  # Change per node: the other two founders
    - "2=spki:<sha256 of node2.crt SubjectPublicKeyInfo>"
    - "3=spki:<sha256 of node3.crt SubjectPublicKeyInfo>"
  mutual_tls: true
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  tls_cert_file: /etc/quicbaas/certs/node1.crt  # Change per node
  tls_key_file: /etc/quicbaas/certs/node1.key   # Change per node

storage:
  data_dir: /var/lib/quicbaas/data
  cache_size: 10737418240  # 10 GB
  sync_writes: true

security:
  tls_enabled: true
  tls_cert_file: /etc/quicbaas/certs/server.crt
  tls_key_file: /etc/quicbaas/certs/server.key
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  audit_log_enabled: true
  authorization:
    provider: "rbac"
    rbac:
      enabled: true
      allow_anonymous: false

backup:
  enabled: true
  storage_backend: "s3"
  default_compression: "zstd"
  default_encryption: "aes-256-gcm"

logging:
  level: "info"
  format: "json"
```

### Emergency Contacts

| Role | Contact |
|------|---------|
| On-call Engineer | (configure) |
| Database Admin | (configure) |
| Security Team | (configure) |

---

Last Updated: 2026-02-03
