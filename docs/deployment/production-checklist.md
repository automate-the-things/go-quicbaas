# QuicBaaS Production Deployment Checklist

> **Status: REFERENCE** · Last verified: 2026-12-27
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

```text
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
| 8081 | TCP and UDP | REST API: also the web UI, `/api/v1/metrics/`, `/api/v1/health`, OIDC, WebAuthn, the ACME directory, the SDLC webhook and WebSocket/MQTT. UDP carries HTTP/3 on the same port. | Application networks and Prometheus |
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

Every listener requires TLS 1.3. No configuration key lowers the version or selects cipher suites.

- [ ] Clients support TLS 1.3

```yaml
# quicbaas.yaml
security:
  tls_cert_file: /etc/quicbaas/certs/server.crt
  tls_key_file: /etc/quicbaas/certs/server.key
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  tls_client_auth: true  # Refuse every client without a certificate
```

TLS is always on; `security.tls_enabled` is not a configuration key.

Without `tls_client_auth`, a client certificate is optional and is verified when
one is given. With it, load balancer health checks, Prometheus and browsers need
a client certificate too.

- [ ] TLS certificates generated and deployed to all nodes
- [ ] Certificate expiration monitoring configured
- [ ] Certificate rotation plan documented

**Raft mTLS (cluster communication):**

- [ ] Generate separate certificates for Raft communication
- [ ] Verify all nodes use same CA for validation

```yaml
# quicbaas.yaml
raft:
  tls_ca_file: /etc/quicbaas/raft-tls/ca.crt
  tls_cert_file: /etc/quicbaas/raft-tls/node1.crt
  tls_key_file: /etc/quicbaas/raft-tls/node1.key
```

Raft between cluster nodes always runs over mutual TLS. Set all three paths: with one or two of them the node ignores them and provisions its own Raft certificate instead. The node does not read `raft.mutual_tls`.

- [ ] Raft certificates deployed to all nodes, all three paths set
- [ ] Each node's certificate key is the one its `spki:` identity was derived from (see [3.3](#33-cluster-membership-configuration))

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

For deployments requiring FIPS 140-3 compliance:

- [ ] Build QuicBaaS in FIPS mode (`make build-fips`), or use the `-fips` release image or binary
- [ ] Use FIPS-approved cryptographic algorithms only
- [ ] Enable FIPS mode in configuration

```yaml
security:
  fips_mode: true
```

- [ ] The start-up log says `FIPS 140-3 mode validation successful`. `fips_mode` on a build without FIPS logs `FIPS mode requested but not enabled in this build` and starts anyway
- [ ] Verify AES-256-GCM used for encryption
- [ ] Verify SHA-256 or higher used for hashing
- [ ] Document FIPS compliance boundaries

### 2.4 Authentication Setup

**JWT Authentication:**

- [ ] Configure a hardware-backed xkms backend (TPM 2.0 or PKCS#11) so the auto-generated ES256 signing key is hardware-protected
- [ ] Configure token TTL (the access token TTL must be between 1 minute and 60 minutes)
- [ ] Set the refresh token lifetime
- [ ] Test token revocation

```yaml
# quicbaas.yaml
auth:
  access_token_ttl: 15m     # the default
  refresh_token_ttl: 168h   # the default
  allow_password_auth: false  # the default; sign in with WebAuthn, OIDC or mTLS
```

There is no JWT secret to generate or manage: the ES256 signing key is created inside the configured xkms backend on first boot and never leaves the keystore.

**OIDC Integration:**

An external identity provider is registered per tenant through the API, not in
`quicbaas.yaml` ([OAuth 2.1 and OIDC guide](../oauth2-oidc/user.md#let-users-log-in-with-your-identity-provider)):
`quicbaas iam provider create` registers it and `quicbaas iam provider list` shows it.

- [ ] Register QuicBaaS with identity provider (Okta, Azure AD, etc.)
- [ ] Configure redirect URIs
- [ ] Register the provider with QuicBaaS for each tenant
- [ ] Test SSO flow end-to-end

- [ ] JWT signing key resides in the xkms keystore (verify no key material in config files or environment)
- [ ] API keys rotated if used
- [ ] Default credentials changed/removed

### 2.5 Authorization

Authorization is on by default and denies a request without an identity that
holds the permission the route needs. Roles, bindings and policies are data in
the cluster, managed through the API; `quicbaas.yaml` holds only the switch:

```yaml
security:
  require_authz: true  # the default; never false in production
```

The loader also accepts a `security.authorization` section (`provider`, `rbac`,
`abac`, `audit`). The daemon does not read it: do not rely on it.

- [ ] `security.require_authz` is not set to `false` in any node's configuration
- [ ] Define roles based on principle of least privilege
- [ ] Create admin, operator, and read-only roles at minimum
- [ ] Define attribute-based policies where roles are not enough
- [ ] Test the roles and policies with representative scenarios
- [ ] Default deny policy in place
- [ ] Admin accounts use MFA (if IAM enabled)
- [ ] Service accounts have minimal required permissions

### 2.6 Audit Logging Setup

Audit logging is always on: no configuration key enables it or moves it. Each node
appends to `<storage.data_dir>/audit/node-audit.log`, a file whose entries are
chained with an HMAC so that a changed or removed entry is detectable. If the node
cannot use that file it logs the reason at start-up and keeps the entries in memory
only, where a restart loses them. `quicbaas iam audit query` reads the identity events.

- [ ] `<storage.data_dir>/audit/node-audit.log` is on persistent storage on every node and grows
- [ ] Set retention policy
- [ ] Test log completeness
- [ ] Copy the file, do not truncate or edit it: either breaks the chain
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

The daemon takes its Raft identity, membership and TLS from `quicbaas.yaml`
(section 3.3). It does **not** apply the timing, log and queue settings the loader
also accepts: `rtt_millisecond`, `election_rtt`, `heartbeat_rtt`, `request_timeout`,
`snapshot_entries`, `compaction_overhead`, `max_in_mem_log_size` and the queue sizes.
Setting them changes nothing. The embedded qrdb node runs on its own defaults.

- [ ] Network latency between the members is low and stable (<10ms), since the timeouts cannot be raised to suit a slower link
- [ ] All nodes have the same Raft configuration apart from `node_id`, `raft_address`, `member_identities` and the certificate paths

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
- [ ] Secrets `quicbaas-raft-tls` (CA and member identities), `quicbaas-raft-keys` (one certificate and key per pod), `quicbaas-server-tls` (the REST/gRPC serving certificate, a `kubernetes.io/tls` Secret with `tls.crt` and `tls.key`), and ConfigMap `quicbaas-identity` (the SPIFFE trust domain), created first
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
GET /api/v1/health          # Basic health check
GET /api/v1/health/ready    # Readiness (accepting traffic)
GET /api/v1/health/live     # Liveness (process running)
```

They need no credential and are served over HTTPS on the REST port. A sealed node
refuses all three with 503, so they pass only after unseal. To read the state of
a sealed node, use `GET /api/v1/barrier/status`, which it does answer.

**Load Balancer Health Check Configuration:**

| Setting | Value |
|---------|-------|
| Protocol | HTTPS |
| Path | `/api/v1/health/ready` |
| Port | 8081 (`server.rest.port`) |
| Interval | 10 seconds |
| Timeout | 5 seconds |
| Healthy threshold | 2 |
| Unhealthy threshold | 3 |

- [ ] Load balancer health checks passing
- [ ] Traffic distributes across healthy nodes
- [ ] Failover tested with node shutdown

---

## 4. Backup and Recovery

### 4.1 Backup Configuration

```yaml
# quicbaas.yaml
backup:
  enabled: true
  storage_backend: "local"
  work_dir: /var/lib/quicbaas-backup  # The backups are stored here
  default_compression: "zstd"         # or "gzip", "none"
  default_encryption: "aes-256-gcm"
  timeout: 30m
```

- `storage_backend` is a provider type (`local`, `s3`, `minio`, `gcs`, `azure`), not the name of an `object_storage` backend. The daemon hands the provider only a path and a prefix, no bucket, endpoint or credentials, so use `local` and copy the directory off the node.
- Without `work_dir` the backups go to `<storage.data_dir>/backups`.
- Set the key in `QUICBAAS_BACKUP_ENCRYPTION_KEY`: 32 bytes, raw or base64 (`openssl rand -base64 32`). Any other length stops the daemon at start-up. Without a key `aes-256-gcm` logs a warning and the backups are **not encrypted**. A configuration file does not expand `${VAR}`; if you put the key itself there, as `backup.encryption_key`, keep the file at mode 0600.
- Every backup is a snapshot of the whole store. There is no incremental or point-in-time backup.

**Backup Commands:**

The backup commands reach a node only over REST, which an `https://` address
selects. Over gRPC, which a bare `host:port` address selects, they print success
and **do nothing**. Always give the `https://` address and the CA:

```bash
# Create a backup
quicbaas backup create daily --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt

# List backups and their IDs
quicbaas backup list --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt

# Verify backup integrity
quicbaas backup verify <backup-id> --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
```

A node acts on the name and the backup ID. It ignores the other options these
commands take, such as `--incremental`, `--storage-type` and `--point-in-time`;
compression and encryption come from `quicbaas.yaml`.

**Recommended Schedule:**

| Backup Type | Frequency | Retention |
|-------------|-----------|-----------|
| Full | Daily | 30 days |

- [ ] `work_dir` on persistent storage and copied off the node
- [ ] After the first `backup create`, a new file is in `work_dir` on that node
- [ ] Backup encryption key set, and no `disabling backup encryption` warning in the log
- [ ] The encryption key is stored outside the cluster: without it no encrypted backup can be restored
- [ ] Backup schedule automated outside the daemon (cron, Kubernetes CronJob): `quicbaas.yaml` has no schedule
- [ ] Backup location geographically separate from cluster

### 4.2 Retention Policies

- [ ] Define the backup retention period
- [ ] Automate the removal of expired backups (`quicbaas backup delete <backup-id>`), from the same job that creates them
- [ ] Verify backup storage capacity for retention period
- [ ] Document compliance requirements for retention

### 4.3 Recovery Testing

Recovery should be tested regularly:

- [ ] Document step-by-step recovery procedure
- [ ] Test recovery to staging environment quarterly
- [ ] Measure and document Recovery Time Objective (RTO)
- [ ] Measure and document Recovery Point Objective (RPO): at most the time between two backups
- [ ] Test partial recovery (single node failure)
- [ ] Test full recovery (complete cluster loss)

**Recovery Commands:**

```bash
# Find the backup ID
quicbaas backup list --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt

# Verify the backup, then restore it (restore also verifies first by default)
quicbaas backup verify <backup-id> --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
quicbaas backup restore <backup-id> --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
```

- [ ] After a test restore, read back known records: do not rely on the command's own message
- [ ] Recovery tested within last 90 days
- [ ] Recovery documentation current
- [ ] Recovery time meets SLA requirements

---

## 5. Monitoring and Alerting

### 5.1 Prometheus Metrics Endpoints

Each node serves its metrics at `/api/v1/metrics/` on the REST port
(`server.rest.port`), over HTTPS, to an authenticated caller. Give Prometheus an
OAuth client of its own; it needs no scope. The secret is shown once:

```bash
quicbaas oauth2 client create --tenant <tenant> --name prometheus --grant-type client_credentials --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
```

```yaml
# prometheus.yml
rule_files:
  - alerts.yml  # deployments/prometheus/alerts.yml

scrape_configs:
  - job_name: 'quicbaas'  # the alert rules select this name
    scrape_interval: 15s
    scheme: https
    metrics_path: /api/v1/metrics/
    tls_config:
      ca_file: /etc/prometheus/ca.crt
    oauth2:
      client_id: <client-id>
      client_secret_file: /etc/prometheus/quicbaas-client-secret
      token_url: https://node1.example.com:8081/oauth2/token
      tls_config:
        ca_file: /etc/prometheus/ca.crt
    static_configs:
      - targets:
        - 'node1.example.com:8081'
        - 'node2.example.com:8081'
        - 'node3.example.com:8081'

  - job_name: 'node'  # node_exporter on the same hosts
    static_configs:
      - targets:
        - 'node1.example.com:9100'
        - 'node2.example.com:9100'
        - 'node3.example.com:9100'
```

Memory and disk figures of the host come from Prometheus's `node_exporter`, which
runs beside QuicBaaS on each node. QuicBaaS does not emit them.

- [ ] Prometheus scraping all nodes
- [ ] Metrics endpoint accessible
- [ ] Grafana dashboards deployed

### 5.2 Key Metrics to Monitor

**Availability Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Node health | Node up/down status | `up{job="quicbaas"}` |
| Cluster quorum | Healthy node count | `sum(up{job="quicbaas"})` |
| Failed Raft operations | Reads and writes the Raft store refused, as when there is no leader | `sum by (instance) (rate(quicbaas_service_errors_total{error_type="raft_error"}[5m]))` |

No metric names the Raft leader; `quicbaas cluster status` does.

**Performance Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Read latency P99 | 99th percentile read time | `histogram_quantile(0.99, sum by (instance, le) (rate(quicbaas_service_request_duration_seconds_bucket{operation="Get"}[5m])))` |
| Write latency P99 | 99th percentile write time | `histogram_quantile(0.99, sum by (instance, le) (rate(quicbaas_service_request_duration_seconds_bucket{operation="Put"}[5m])))` |
| Throughput | Operations per second | `sum(rate(quicbaas_service_requests_total[5m]))` |
| Error rate | Share of failed requests | `sum(rate(quicbaas_service_requests_total{status="error"}[5m])) / sum(rate(quicbaas_service_requests_total[5m]))` |
| Requests in progress | Concurrent service requests | `quicbaas_service_active_requests` |

A series appears after the first request of its kind, so an idle node shows none.

**Resource Metrics:**

| Metric | Description | Query |
|--------|-------------|-------|
| Process memory | Resident memory of the daemon | `process_resident_memory_bytes{job="quicbaas"}` |
| Host memory | Memory in use (node_exporter) | `1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes` |
| CPU usage | Share of the CPUs the daemon may use | `rate(process_cpu_seconds_total{job="quicbaas"}[5m]) / go_sched_gomaxprocs_threads{job="quicbaas"}` |
| Disk space | Free share of each file system (node_exporter) | `node_filesystem_avail_bytes / node_filesystem_size_bytes` |
| File descriptors | Share of the limit in use | `process_open_fds{job="quicbaas"} / process_max_fds{job="quicbaas"}` |
| Goroutines | Go routine count | `go_goroutines{job="quicbaas"}` |

**Backup Metrics** (only with `backup.enabled: true`):

| Metric | Description | Query |
|--------|-------------|-------|
| Backup age | Seconds since the last backup on any node | `time() - max(max_over_time(quicbaas_backup_last_backup_timestamp_seconds[2d]))` |
| Backup errors | Failed backups | `increase(quicbaas_backup_backup_errors_total[1h])` |
| Restore errors | Failed restores | `increase(quicbaas_backup_restore_errors_total[1h])` |

There are no metrics for the storage engine's cache and compaction, for Raft
snapshots, or for upgrades and rebalancing. A general request-duration metric and
a Raft proposal latency metric are registered but never recorded.

- [ ] Dashboard showing all key metrics
- [ ] Historical data retention configured (minimum 30 days)

### 5.3 Recommended Alert Thresholds

These are the rules in `deployments/prometheus/alerts.yml`.

**Critical Alerts (Immediate Action Required):**

| Alert | Condition | For |
|-------|-----------|-----|
| QuicBaaSNodeDown | Node unreachable | 1 minute |
| RaftOperationsFailing | The Raft store refuses reads or writes | 2 minutes |
| ClusterQuorumLost | Healthy nodes < quorum | 30 seconds |
| HighDiskUsage | Available space < 10% | 5 minutes |

**Warning Alerts (Action Within Hours):**

| Alert | Condition | For |
|-------|-----------|-----|
| HighReadLatency | P99 > 100ms | 5 minutes |
| HighWriteLatency | P99 > 250ms | 5 minutes |
| HighErrorRate | Errors > 5% | 5 minutes |
| HighMemoryUsage | Host memory > 90% | 5 minutes |
| HighCPUUsage | CPU > 80% | 10 minutes |
| HighGoRoutines | More than 10000 goroutines | 5 minutes |
| BackupFailed | A backup failed in the last hour | 1 minute |
| BackupTooOld | Last backup on any node > 24h ago | 1 hour |

`LowThroughput` (info) reports less than 10 operations per second; remove it for
a cluster that is meant to be quiet. `BackupTooOld` also fires on a cluster that
has backups enabled and has never made one.

- [ ] Alert rules deployed to Prometheus
- [ ] Alert routing configured (PagerDuty, Slack, email)
- [ ] On-call rotation established
- [ ] Runbooks created for each alert

---

## 6. Performance Tuning

### 6.1 Cache Sizing

The in-memory cache improves read performance by keeping frequently read entries.

```yaml
# quicbaas.yaml
cache:
  enabled: true
  default_ttl: 5m
  max_size: 10000       # Entries, not bytes
  cleanup_interval: 1m
```

The server uses these four keys. It does not use `cache.write_through` or the `cache.l2_*` (Redis) keys.

- [ ] `max_size` times the size of a typical entry fits in the RAM left after the working set
- [ ] Host memory watched while `max_size` is raised (section 5.2)

### 6.2 Connection Limits

```yaml
# quicbaas.yaml
server:
  shutdown_timeout: 30s
```

`server.max_connections`, `read_timeout`, `write_timeout` and `idle_timeout` apply to the REST listener that runs while the node is sealed. After unseal the node's own listener serves REST and does not take them, so limit connections at the load balancer.

- [ ] Connection limits set at the load balancer, based on expected load
- [ ] File descriptor limits set (see [1.2](#12-software-prerequisites))

### 6.3 Graceful Shutdown (durability-critical)

`quicbaasd` must terminate through its own SIGINT/SIGTERM handler. That handler
runs `Server.Shutdown`, which closes the embedded qrdb node and therefore its
PebbleDB in order. A write the server acknowledged is synced to disk and
survives a killed process (`test/integration/durability/sigkill_test.go`). That
does not hold when `QRDB_NOSYNC_WRITES=1` is set, which is for tests only: its
unflushed writes are lost unless the node stops gracefully. A killed process also
drops the requests in progress; the graceful path drains them and leaves the
store clean for the next start.

- [ ] `QRDB_NOSYNC_WRITES` is not set on any node
- [ ] Supervisor sends `SIGTERM` (not `SIGKILL`) and waits for the process to
      exit before restarting. `server.shutdown_timeout` bounds the drain; give
      the supervisor a stop timeout that exceeds it
      (systemd `TimeoutStopSec`, Kubernetes `terminationGracePeriodSeconds`,
      `docker stop -t`).
- [ ] A graceful stop exits **0**. A non-zero exit on `SIGTERM` means something
      terminated the process from inside a signal handler and the store was not
      closed: find the cause.
- [ ] The shutdown log contains `Performing graceful shutdown...` followed by
      `Embedded qrdb node shutdown complete`.

`main()` defers `secure.WipeAll()`, which destroys every live locked-memory
enclave and the process sealer on every orderly exit, and installs no signal
handler: SIGTERM reaches the daemon's own graceful shutdown. Never reintroduce a
handler that exits from inside the signal handler (the memguard-era
`CatchInterrupt` did): it always beats the graceful path, so the store is not
closed. The invariant is pinned by `test/integration/durability` and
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

### 6.4 Settings That Do Nothing

The loader accepts these keys and the daemon does not apply them. Do not copy
them from older examples, and do not count on them:

- Raft timing, log and queue settings (see [3.2](#32-raft-configuration)).
- Storage engine settings under `storage`: `cache_size`, `mem_table_size`, `max_open_files`, `max_concurrent_reads`, `max_concurrent_writes`, `l0_*`, `compression_type`, `sync_writes`, `disable_wal` and the rest. Of `storage.*` the node uses `backend` and `data_dir`.
- The cache keys named in section 6.1.
- `security.authorization` (section 2.5).

What an operator can tune is the hardware, the kernel and file limits (section
1.2), the cache (section 6.1) and the locked-memory budget (section 6.3).

- [ ] None of these keys is in the deployed configuration
- [ ] Load test run with the engine's defaults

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
- [ ] Raft certificates deployed
- [ ] Authentication configured and tested
- [ ] Roles and policies created
- [ ] Audit log present on every node and shipped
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
- [ ] Load testing completed

### 7.2 Launch Verification Commands

The CLI and `curl` need the CA that signed the server certificate, and all but the
health routes need credentials. `CLIENT_ID` and `CLIENT_SECRET` are those of the
OAuth client from section 5.1.

```bash
# Health, on each node
curl -sS --cacert /etc/quicbaas/certs/ca.crt https://node1.example.com:8081/api/v1/health
curl -sS --cacert /etc/quicbaas/certs/ca.crt https://node1.example.com:8081/api/v1/health/ready
curl -sS --cacert /etc/quicbaas/certs/ca.crt https://node1.example.com:8081/api/v1/health/live

# Members and leader: every node lists three nodes and the same leader
quicbaas cluster status --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
quicbaas cluster status --output json --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt | jq '.leader_id'

# Write on one node, read it back on another
quicbaas data put test key1 "value1" --address https://node1.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt
quicbaas data get test key1 --address https://node2.example.com:8081 --tls-ca /etc/quicbaas/certs/ca.crt

# Metrics, as Prometheus reads them
TOKEN=$(curl -sS --cacert /etc/quicbaas/certs/ca.crt -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials https://node1.example.com:8081/oauth2/token | jq -r .access_token)
curl -sS --cacert /etc/quicbaas/certs/ca.crt -H "Authorization: Bearer $TOKEN" \
  https://node1.example.com:8081/api/v1/metrics/ | head -50
```

`quicbaas node list` is not a check of the cluster: it lists a manager the command
creates for itself.

### 7.3 Post-Launch Monitoring (First 24 Hours)

- [ ] Monitor error rates (should be < 0.1%)
- [ ] Monitor latency (P99 within expected range)
- [ ] Monitor resource utilization (CPU < 70%, Memory < 80%)
- [ ] `leader_id` in `quicbaas cluster status` stays the same (indicates stability)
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

raft:
  node_id: 1  # Change per node
  deployment_id: 1  # The same on every node
  raft_address: "node1.example.com:63000"  # Change per node
  join_addresses:
    - "1=node1.example.com:63000"
    - "2=node2.example.com:63000"
    - "3=node3.example.com:63000"
  member_identities:  # Change per node: the other two founders
    - "2=spki:<sha256 of node2.crt SubjectPublicKeyInfo>"
    - "3=spki:<sha256 of node3.crt SubjectPublicKeyInfo>"
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  tls_cert_file: /etc/quicbaas/certs/node1.crt  # Change per node
  tls_key_file: /etc/quicbaas/certs/node1.key   # Change per node

storage:
  data_dir: /var/lib/quicbaas/data

security:
  tls_cert_file: /etc/quicbaas/certs/server.crt
  tls_key_file: /etc/quicbaas/certs/server.key
  tls_ca_file: /etc/quicbaas/certs/ca.crt
  require_authz: true

backup:
  enabled: true
  storage_backend: "local"
  work_dir: /var/lib/quicbaas-backup
  default_compression: "zstd"
  default_encryption: "aes-256-gcm"  # Needs QUICBAAS_BACKUP_ENCRYPTION_KEY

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
