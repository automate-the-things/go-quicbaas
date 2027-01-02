# Security Hardening — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-15
> Implementation contract: exported surface, invariants, errors, configuration, tests. Feature folder: `docs/security-hardening/`.

This guide provides actionable recommendations for hardening QuicBaaS deployments in production environments. Follow these guidelines to minimize attack surface, enforce defense-in-depth, and meet compliance requirements.

## Table of Contents

1. [Network Security](#network-security)
2. [Authentication Hardening](#authentication-hardening)
3. [Authorization Hardening](#authorization-hardening)
4. [Encryption](#encryption)
5. [Audit Logging](#audit-logging)
6. [FIPS 140-3 Mode](#fips-140-3-mode)
7. [Operational Security](#operational-security)

---

## Network Security

### Binding to Specific Interfaces

Each listener is enabled and bound by its own block under `server`.
`server.host` is `127.0.0.1` by default, so nothing is reachable from another
machine until the configuration says so:

```yaml
server:
  host: "127.0.0.1"              # Default: loopback only
  sealed_bind_host: "127.0.0.1"  # Sealed-window (pre-unseal) listeners; loopback default
  rest:
    enabled: true
    port: 8443
  grpc:
    enabled: true
    port: 9090
  mcp:
    enabled: false
  unix:
    enabled: true
    socket: "/var/run/quicbaas/quicbaas.sock"   # Default: quicbaas.sock in the home directory
  max_connections: 1000          # Default
```

To serve one internal network, set `server.host` to the address of that
interface. A `bind_address` inside a listener's block sets the address of that
listener.

In Kubernetes the pod network needs `host: "0.0.0.0"`. The sealed-window
listeners stay on loopback; set `sealed_bind_host: "0.0.0.0"` only if remote
Shamir officers must reach the sealed surface from outside the pod.

### Firewall Configuration

The rules below use the ports of the example above and the default Raft port,
63000. Use the ports your configuration sets.

**Linux iptables rules:**

```bash
# Allow internal network access to QuicBaaS ports
iptables -A INPUT -p tcp -s 192.0.2.0/24 --dport 8443 -j ACCEPT
iptables -A INPUT -p tcp -s 192.0.2.0/24 --dport 9090 -j ACCEPT

# Allow Raft cluster communication between nodes
iptables -A INPUT -p tcp -s 198.51.100.0/24 --dport 63000 -j ACCEPT

# Drop all other traffic to QuicBaaS ports
iptables -A INPUT -p tcp --dport 8443 -j DROP
iptables -A INPUT -p tcp --dport 9090 -j DROP
iptables -A INPUT -p tcp --dport 63000 -j DROP
```

**UFW (Ubuntu Firewall):**

```bash
# Allow from specific subnets
ufw allow from 198.51.100.0/24 to any port 8443 proto tcp
ufw allow from 198.51.100.0/24 to any port 9090 proto tcp
ufw allow from 198.51.100.0/24 to any port 63000 proto tcp

# Deny from everywhere else
ufw deny 8443/tcp
ufw deny 9090/tcp
ufw deny 63000/tcp
```

**Kubernetes NetworkPolicy:**

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: quicbaas-network-policy
  namespace: quicbaas
spec:
  podSelector:
    matchLabels:
      app: quicbaas
  policyTypes:
    - Ingress
    - Egress
  ingress:
    # Allow client connections from app namespace
    - from:
        - namespaceSelector:
            matchLabels:
              name: production
        - podSelector:
            matchLabels:
              access: quicbaas
      ports:
        - protocol: TCP
          port: 8443
        - protocol: TCP
          port: 9090
    # Allow Raft cluster communication
    - from:
        - podSelector:
            matchLabels:
              app: quicbaas
      ports:
        - protocol: TCP
          port: 63000
  egress:
    # Allow Raft cluster communication
    - to:
        - podSelector:
            matchLabels:
              app: quicbaas
      ports:
        - protocol: TCP
          port: 63000
    # Allow DNS
    - to:
        - namespaceSelector: {}
          podSelector:
            matchLabels:
              k8s-app: kube-dns
      ports:
        - protocol: UDP
          port: 53
```

### Unix Socket vs TCP

Unix sockets provide stronger security than TCP for local communication:

| Feature | Unix Socket | TCP |
|---------|-------------|-----|
| Network exposure | None | Yes |
| File permissions | Yes | No |
| SELinux/AppArmor | Yes | Limited |
| Performance | Higher | Lower |
| Remote access | No | Yes |
| Peer credentials | Yes (SO_PEERCRED) | No |

**Unix socket with restrictive permissions:**

```yaml
server:
  unix:
    enabled: true
    socket: "/var/run/quicbaas/quicbaas.sock"
```

```bash
# Set socket permissions (owner and group only)
chmod 660 /var/run/quicbaas/quicbaas.sock
chown quicbaas:quicbaas /var/run/quicbaas/quicbaas.sock

# Restrict directory access
chmod 750 /var/run/quicbaas
```

**SELinux policy for Unix socket:**

```bash
# Allow QuicBaaS to create and bind to Unix socket
semanage fcontext -a -t quicbaas_var_run_t "/var/run/quicbaas(/.*)?"
restorecon -Rv /var/run/quicbaas
```

### gRPC Peer Credentials (SO_PEERCRED)

`pkg/api/grpc` has transport credentials, verifiers and interceptors that read the UID, GID and PID of the process on the other end of a Unix socket from the kernel (`SO_PEERCRED`). They are a library for a gRPC server you build yourself: the daemon does not install them on its own Unix listener, and no configuration key turns them on. Protect that socket with file permissions.

**Benefits:**
- **Zero-trust local auth**: Verify client identity without passwords or tokens
- **Kernel-verified**: Credentials come from the OS, not the application
- **No spoofing**: Client cannot fake UID/GID/PID
- **Audit trail**: Log which processes access the database

**Choosing a verifier:**

```go
import grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"

// Only allow specific users to connect
verifier := grpcapi.NewUIDVerifier(
    1000, // quicbaas service account
    1001, // app service account
)

// Or use group-based verification
verifier := grpcapi.NewGIDVerifier(
    100, // quicbaas group
)

// Or allow only root
verifier := &grpcapi.RootOnlyVerifier{}

// Chain multiple verifiers (all must pass)
verifier := grpcapi.NewChainVerifier(
    grpcapi.NewUIDVerifier(1000, 1001),
    grpcapi.NewGIDVerifier(100),
)
```

**Credential types:**

| Type | Description |
|------|-------------|
| `PeerCredentials` | Struct containing PID, UID, GID |
| `PeerCredentialsAuthInfo` | gRPC AuthInfo implementation |
| `UnixTransportCredentials` | gRPC TransportCredentials for Unix sockets |

**Verifier types:**

| Verifier | Use Case |
|----------|----------|
| `AllowAllVerifier` | Testing/development |
| `RootOnlyVerifier` | System services only |
| `UIDVerifier` | Allow specific user IDs |
| `GIDVerifier` | Allow specific group IDs |
| `ChainVerifier` | Combine multiple verifiers |

**Accessing credentials in handlers:**

```go
creds := grpcapi.PeerCredentialsFromContext(ctx)
if creds != nil {
    log.Printf("Request from UID=%d, GID=%d, PID=%d",
        creds.UID, creds.GID, creds.PID)
}
```

**Platform notes:**
- Linux: Full SO_PEERCRED support
- macOS/Windows: Stub returns `PeerCredentialsUnavailableError`

---

## Authentication Hardening

### Requiring Authentication and Authorization

```yaml
auth:
  enabled: true                 # Default: false
  max_login_attempts: 5         # Failed logins before lockout; 0 turns lockout off
  login_lockout_duration: 15m   # Default

security:
  require_authz: true           # Default
  authz_mode: "hybrid"          # Default
```

`security.authorization` is accepted in the file but nothing reads it. Leave
`insecure_dev_mode` unset under both `auth` and `security` in production.

### Token Expiration Settings

```yaml
auth:
  token_ttl: 1h                 # Default
  access_token_ttl: 15m         # Default; between 5m and 15m
  id_token_ttl: 1h              # Default
  refresh_token_ttl: 24h        # Default: 168h
  auth_code_ttl: 10m            # Default
```

Tokens are signed with the ES256 key auto-generated in the xkms keystore at first boot; there is no JWT secret to configure.

### WebAuthn/FIDO2 Setup

WebAuthn is part of the IAM module, which is always compiled in. It is
configured under the top-level `iam` block:

```yaml
iam:
  webauthn:
    rp_id: "quicbaas.example.com"
    rp_display_name: "QuicBaaS"               # Default
    rp_origins:
      - "https://quicbaas.example.com"
    user_verification: "required"             # Default: preferred
    assurance: "hardware"                     # Default; or any, insecure-allow-software-administrators
    attestation_roots_file: "/etc/quicbaas/attestation-roots.pem"
    resident_key_requirement: "required"
    authenticator_attachment: "cross-platform"
```

With `assurance: hardware` the attestation preference is raised to `direct`,
and enrolling a hardware key needs `attestation_roots_file`. `iam.aaguid.mode`
and `iam.aaguid.allowlist_file` restrict which authenticator models may
register.

In Go, `iam.XKMSWebAuthnManager` runs the ceremony: `BeginRegistration(ctx,
tenantID, userID)` returns the creation options and `FinishRegistration(ctx,
tenantID, userID, credential)` returns the attestation result.

### MFA

No configuration key controls MFA. A tenant carries an `mfa_required` setting,
and users enroll with the CLI; `totp` is the only method it enrolls:

```bash
# Set the tenant's mfa_required setting
quicbaas iam tenant update <tenant-id> --mfa-required

# Enroll a user
quicbaas iam mfa enroll --tenant production --user alice --method totp

# Complete enrollment with a code from the authenticator app
quicbaas iam mfa verify <enrollment-id> --user alice --code 123456

# Check MFA status
quicbaas iam mfa status --tenant production --user alice
```

### TOTP in FIPS Mode

FIPS mode is a constrained variant of the same product: the code is identical,
and only the algorithms the process is permitted to use change.

RFC 6238 baselines TOTP on HMAC-SHA1, and that remains the default outside FIPS
mode — every authenticator app implements it and existing enrollments are
unaffected. HMAC-SHA1 is not FIPS 140-3 approved, so in FIPS mode QuicBaaS
derives TOTP codes with HMAC-SHA256 instead.

| | Normal build | FIPS mode |
|---|---|---|
| Default algorithm for new enrollments | SHA1 | SHA256 |
| Enrollment with `MFAConfig.Algorithm` `SHA256` / `SHA512` | supported | supported |
| Enrollment with `MFAConfig.Algorithm` `SHA1` | supported | refused — `TOTP algorithm SHA1 is not FIPS 140-3 approved` |
| Verifying a secret enrolled as SHA1 | supported, using the algorithm the secret was provisioned with | refused — the user must re-enroll |

Each secret records the algorithm it was provisioned with (`MFASecret.Algorithm`)
and verification uses that stored value, never the current default. A pending
enrollment likewise records the parameters baked into the QR code it issued, so
an enrollment started before a switch into FIPS mode still completes against the
code the authenticator app was provisioned to produce. Changing the configured
default therefore never invalidates an existing enrollment; a deployment can move
to SHA256 and keep verifying every SHA1 secret already in the store.

**Re-enrollment is required for SHA1 secrets in FIPS mode.** The shared secret is
bound to the algorithm the authenticator app was provisioned with, so an
HMAC-SHA1 code cannot be computed without HMAC-SHA1. There is no migration that
preserves such a secret — the operator must have those users re-enroll. QuicBaaS
never silently downgrades to SHA1 to make an existing secret work, and the
refusal is a typed error (`*iam.MFAAlgorithmNotApprovedError`) on the normal
error path, not a panic.

To find the affected enrollments before switching a deployment into FIPS mode,
list the stored secrets whose `algorithm` is `SHA1` or empty (an empty value
predates the field and means SHA1).

Newly issued secrets are 160 bits (RFC 4226 recommends at least 128); FIPS
140-only mode additionally rejects HMAC keys shorter than 112 bits.

### Where the TOTP Shared Secret Lives in Memory

The shared secret is a long-lived key. go-auth's `pkg/otp` accepts it only as
`otp.Config.Seed`, a go-enclave `*enclave.MemoryEnclave` in locked memory that
each HMAC borrows for the moment a code is derived; it has no plaintext string
path. `otp.DecodeSeed` decodes a stored base32 secret straight into the
enclave, `otp.NewAuthenticator` takes ownership of it, and the manager closes
the authenticator — wiping the seed — as soon as the check or the provisioning
URI is done. The submitted code is copied into its own enclave for the
constant-time compare.

This closes the derivation, not the whole path. The secret's route from
persistence to code derivation is:

| Segment | Protected? |
|---|---|
| At rest in the tenant barrier (encrypted with the tenant DEK) | yes, encrypted at rest |
| `KVStore.Get` result — plaintext JSON bytes on the Go heap | no |
| `MFASecret.Secret` / `MFAEnrollment.Secret` — a Go string from `json.Unmarshal` | no; a string cannot be wiped |
| Decoded key in `otp.Config.Seed` | yes — locked enclave, destroyed after each check |

The two unprotected segments are properties of the storage interface handing
the secret back as a string, not of the MFA manager, and closing them requires
the store — and the KV read below it — to return protected memory. Enrollment
additionally renders the base32 form deliberately: the user has to scan or type
it, so that copy is inherent to enrolling a shared secret.

**Accepted known limitation (go-quicbaas#402).** The two unprotected segments
are accepted as the boundary for now; QuicBaaS does not work around them. The
KV read belongs to go-qrdb: `interfaces.KVStore.Get` returns `[]byte` from the
qrdb read beneath it, so only a qrdb read that returns protected memory can
close the first segment. A local shim would copy the plaintext into an enclave
after it had already reached the heap, which removes nothing. Once go-qrdb
adopts go-enclave, a protected-bytes KV read is to be filed on go-qrdb.
QuicBaaS then moves the MFA store and `MFASecret.Secret` /
`MFAEnrollment.Secret` onto that read, which closes both segments.

Each enclave is destroyed when the authenticator built from it is done, so the
protection is released rather than held for the process lifetime.

#### Accepted boundary: the KV read and MFA storage

The two unprotected segments above are an **accepted boundary**
(go-quicbaas#402). Today a TOTP secret is protected at rest by
the tenant barrier and during code derivation by the go-enclave seed; between
the two it is ordinary heap memory — the `KVStore.Get` bytes and the
`MFASecret.Secret` string. QuicBaaS does not work around this in the MFA
manager: closing it needs a KV read that returns protected bytes, which is
go-qrdb's to provide, and the MFA store moves to it once it exists.

---

## Authorization Hardening

### Least Privilege Principles

Roles, permissions and the decision are go-qrdb's. The built-in roles are
`Admin`, `Operator`, `User`, `Auditor`, `Custodian` and `SO`. Give each user
and service the narrowest one that does the job, and keep `Admin` and `SO` for
people who need them.

```bash
quicbaas iam role list --tenant <tenant-id>
quicbaas iam role create <role-id> --name "Key manager" --tenant <tenant-id>
quicbaas iam role assign <user-id> <role-id> --tenant <tenant-id>
```

Design roles by job function, not by person.

### ABAC Policies

A tenant's ABAC policies are stored on the server; no directory of policy files
is read. Validate and apply a policy file with the CLI:

```bash
quicbaas iam policy validate -f policy.yaml
quicbaas iam policy apply -f policy.yaml
```

A condition sees only the subject: its ID, tenant, roles and string-valued
attributes. Source address and time of day are not passed, so a condition on
them never matches; restrict by network with the firewall instead. Writing and
testing a policy is in the
[authorization user guide](../authorization/user.md#2-write-a-tenant-abac-policy).

---

## Encryption

### Data at Rest Encryption (KMS)

At-rest encryption is provided by the embedded qrdb seal/barrier subsystem;
there is no standalone key-file toggle. The KMS serves application-level key
operations:

```yaml
kms:
  enabled: true                # Default: false
  cache:
    enabled: true              # Default

crypto:
  subsystems:
    kms:
      backend: software        # Or tpm2, pkcs11, awskms, gcpkms, azurekv, vault
```

`crypto.subsystems.kms.backend` comes first, then `crypto.backend`, then
`kms.backend`. `pkcs11`, `awskms`, `gcpkms`, `azurekv` and `vault` each need a
build with the tag of the same name; a backend that is not compiled in fails
the start. The keys and the precedence are in
[KMS engineering](../kms/engineering.md#backend-selection-the-crypto-block).

The KMS backend connects with the settings of the matching `seal` block, not
with the per-backend blocks under `kms`:

```yaml
seal:
  awskms:
    region: us-east-1
    key_id: "alias/quicbaas-master"
  vault:
    address: "https://vault.example.com:8200"
    transit_path: transit
    key_name: quicbaas-master
    tls_skip_verify: false
```

The daemon does not expand `${VAR}` in its configuration file.

### Key Rotation Procedures

Rotation is an operator's action:

```bash
# Rotate a key; --grace-period is optional
quicbaas kms key rotate my-encryption-key

# Look at the key and its versions
quicbaas kms key get my-encryption-key
quicbaas kms key versions my-encryption-key

# Re-wrap one ciphertext, given as hex, with the current version
quicbaas crypto rewrap my-encryption-key --data <hex>
```

### TPM/HSM Integration

```yaml
# PKCS#11 needs: go build -tags pkcs11 ./cmd/quicbaasd
seal:
  pkcs11:
    library: "/usr/lib/softhsm/libsofthsm2.so"
    slot: 0
    key_label: "quicbaas-master"

# TPM 2.0 is always compiled in
  tpm2:
    device: "/dev/tpmrm0"      # Default
```

TPM behaviour, PCR binding and TPM policies are documented in go-xkms:
[TPM 2.0](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm2/user.md) and
[TPM Policies](https://github.com/automate-the-things/go-xkms/blob/main/docs/tpm-policies/user.md).

---

## Audit Logging

### The Server's Audit Trail

The server records IAM audit events in the node's audit store. Read them with
the CLI:

```bash
quicbaas iam audit query --tenant production --outcome failure \
  --start-time 2026-01-07T00:00:00Z
quicbaas iam audit get <event-id>
```

Events, routes and permissions are in
[audit logging architecture](../audit-logging/architecture.md), and an
investigation step by step in the
[audit logging user guide](../audit-logging/user.md).

### The `pkg/security` Audit Logger

`security.NewAuditLogger` is a Go library for programs that write their own
audit file. The daemon does not create one, and no configuration section turns
it on. Its `security.AuditConfig` covers:

- a file with rotation (`max_size` in MB, `max_backups`) and gzip compression;
- syslog, local or remote over UDP, TCP or a Unix socket; there is no TLS setting;
- HTTP delivery to a SIEM in CEF, LEEF or JSON;
- HMAC-SHA256 signatures (`sign_logs`, `sign_key`).

The signing key must be at least 14 bytes (112 bits) per FIPS 140-3
(SP 800-107); the logger refuses to start with a shorter key. It holds the key
only in protected memory (#23). `AuditLogger.VerifySignature(event)` checks an
event; the CLI has no verifier.

### Process Logs

The daemon's own log lines can go to the systemd journal:

```ini
[Service]
StandardOutput=journal
StandardError=journal
SyslogIdentifier=quicbaas
```

---

## FIPS 140-3 Mode

### Enabling FIPS Mode

The FIPS artifacts (the `-fips` binaries and image, and the FIPS fleet agent):
Built on the Go Cryptographic Module v1.26.0, NIST certificate 5581, run in its approved mode.

```bash
# Builds bin/quicbaasd-fips and bin/quicbaas-fips with GOFIPS140=v1.26.0
make build-fips
```

```yaml
security:
  fips_mode: true
```

The daemon refuses `fips_mode: true` at startup unless the kernel is in FIPS
mode (below). Every connection is TLS 1.3, in FIPS mode and outside it; no
setting selects a version.

**Enable kernel FIPS mode:**

```bash
# RHEL
sudo fips-mode-setup --enable
sudo reboot

# Verify
cat /proc/sys/crypto/fips_enabled
# Output: 1
```

### Approved Algorithms

The table lists the common approved algorithms. The Go module refuses an unapproved operation only when the process runs with `GODEBUG=fips140=only`; the refusals QuicBaaS makes itself are in the sections below.

| Category | Algorithm | Key Size | Notes |
|----------|-----------|----------|-------|
| Symmetric Encryption | AES-128-GCM | 128-bit | Authenticated encryption |
| Symmetric Encryption | AES-256-GCM | 256-bit | Recommended |
| Hash | SHA-256 | 256-bit | Standard hash |
| Hash | SHA-384 | 384-bit | Extended security |
| Hash | SHA-512 | 512-bit | Maximum security |
| Digital Signature | ECDSA P-256 | 256-bit | secp256r1 |
| Digital Signature | ECDSA P-384 | 384-bit | secp384r1 |
| Digital Signature | RSA-2048 | 2048-bit | Minimum for FIPS |
| Digital Signature | RSA-3072 | 3072-bit | Recommended |
| Key Agreement | ECDH P-256 | 256-bit | Elliptic curve DH |
| Key Agreement | ECDH P-384 | 384-bit | Elliptic curve DH |
| Key Derivation | HKDF | N/A | HMAC-based KDF |
| Key Derivation | PBKDF2 | N/A | Password-based KDF |
| MAC | HMAC-SHA-256 | 256-bit | Message authentication |
| MAC | HMAC-SHA-512 | 512-bit | Extended MAC |

**Check FIPS status programmatically:**

```go
import "github.com/jeremyhahn/go-quicbaas/pkg/fips"

// Check if FIPS mode is enabled
if fips.Enabled() {
    fmt.Println("Running in FIPS 140-3 mode")
}

// Get detailed status
status := fips.GetStatus()
fmt.Printf("FIPS Enabled: %v\n", status.Enabled)
fmt.Printf("Kernel FIPS Mode: %v\n", status.KernelFIPSMode)
fmt.Printf("Kernel Cmdline: %v\n", status.KernelCmdline)
```

### Data Encryption Keys Under FIPS

ChaCha20-Poly1305 remains a supported DEK algorithm; FIPS activation is what
takes it away. The artifact is the same either way — a FIPS-capable build that
becomes FIPS-activated at runtime — so the refusal has to name the mode, not
the algorithm, or it reads as an unknown-algorithm bug.

| | Normal build | FIPS-activated |
|---|---|---|
| `kms.defaults.algorithm: AES-256-GCM` | accepted | accepted |
| `kms.defaults.algorithm: CHACHA20-POLY1305` | accepted | refused at startup |
| `CreateDEK` with AES-128/192/256-GCM | accepted | accepted |
| `CreateDEK` with (X)ChaCha20-Poly1305 | accepted | refused |
| `RotateDEK` of an existing ChaCha20 DEK | accepted | refused |

Both refusals carry a typed `*fips.AEADNotApprovedError`, reachable with
`errors.As`, naming the operation, the algorithm and the approved set:

```
kms.CreateDEK: CHACHA20-POLY1305 is not a FIPS 140-3 approved AEAD and this
process is FIPS-activated; approved: AES-128-GCM, AES-192-GCM, AES-256-GCM
```

A rotation is refused as well as a creation, because re-keying carries the
stored algorithm forward — it would hand a FIPS-activated process a fresh
unapproved key. Existing ChaCha20 DEK records are left intact and readable by a
process that is not FIPS-activated; switch the deployment's algorithm and
create a new DEK to move the data.

Nothing is silently substituted. A deployment that asked for ChaCha20 and got
AES without being told would be holding a key that is not the one its
configuration names.

### Placement Hashing Under FIPS

The consistent-hash ring (`pkg/util/hash`) keeps **blake2b** as its default.
Placing a key on the ring decides which node owns it; it is not a
cryptographic security function, and nothing about the placement is a secret, a
signature or a key. Blake2b is also not served by the Go Cryptographic Module,
so `GODEBUG=fips140=only` does not refuse it.

**SHA-256 is selectable** for deployments that would rather every hash come
from an approved module:

```go
hashFunc, err := hash.Select("sha256")   // "blake2b" (default), "sha256", "fnv1a"
if err != nil {
    return err
}
ring, err := hash.New(hash.Config{VirtualNodes: 150, HashFunc: hashFunc})
```

An unknown name yields a typed `*hash.UnknownAlgorithmError` listing what would
have been accepted, so a ring is never built with a hash other than the one
that was asked for. Changing the algorithm re-places every key: pick it when
the ring is created, not while it is serving.

### Conformance Pass

`GOFIPS140=v1.26.0` selects the module; `GODEBUG=fips140=only` makes it
**refuse** unapproved algorithms rather than merely deprioritize them. The
second is what proves conformance, and it is what this target runs:

```bash
make test-fips-conformance
```

It covers client-secret login (PBKDF2-HMAC-SHA256), envelope field encryption,
the DEK algorithm gate, placement hashing and configuration validation. The
TOTP surface is deliberately outside this pass: it carries protocol-mandated
HMAC-SHA1, which has its own FIPS treatment documented under *TOTP in FIPS
Mode* above.

**Four AES-GCM call sites carry `#nosec G407`:** in `pkg/storage/encryption`,
`pkg/catalog`, `pkg/backup` and `pkg/secrets`.
`cipher.NewGCMWithRandomNonce`'s `Seal` takes a nil nonce by contract — it
panics on a non-empty one and draws the nonce from the module DRBG itself —
but gosec matches the literal argument, not the constructor, and reads it as a
hardcoded IV. The annotation sits on each of those lines with the reason written
out, which is what `GOSEC_EXCLUDE` in the Makefile prescribes: G407 is
deliberately absent from the repo-wide exclude list, so each site that
raises it is answered where a reviewer reads the code rather than silenced for
every future site as well.

`test-fips-conformance` is the curated, fast subset. The scoped gate below runs
the whole module under the same mode, but it is not a required check yet: run
it by hand, and nightly's `test-fips-shard` is the run that catches a
regression automatically.

### Scoped FIPS Gate

```bash
make test-fips-gate
```

runs every package of the root module (`FIPS_PKGS`, untagged, `api/proto`
included) under `GOFIPS140=v1.26.0 GODEBUG=fips140=only`, minus `FIPS_EXCLUDE`.
`FIPS_TEST_MODULE=latest` on any FIPS test target tests the module of the Go
toolchain instead; the nightly run does both.
Run it before a push that touches cryptography. A green run shows that the
selected tests passed with Go's FIPS-only enforcement on: a test that reaches
an operation the Go Cryptographic Module refuses fails it. It does not show
that every primitive those tests exercise is approved: an algorithm outside
the module is not checked, and BLAKE2b in `pkg/util/hash` (Placement Hashing
Under FIPS, above) runs under `fips140=only` unrefused.

No push runs the target yet: a ci.yml `fips-gate` job that runs it, in two
shards, on every push to main waits on a CI change of its own (#2846, ci.yml
is a protected path), and test/buildgates skips its check until the job
exists. That job will not be in CI Gate's needs, one of the Makefile's
`UNIT_PASSES` or a leg of ci.yml's required `unit-pass` matrix: it becomes a
required check in a CI change of its own once the FIPS test shards are green,
not in the security-hardening row's PR. The nightly run (`test-fips-shard`,
nightly.yml) is the other full, unexcluded one. It adds the unit-test build
tags (`FIPS_TEST_TAGS`), without `tpm_simulator` and `quicbaas_signal`.

`FIPS_EXCLUDE` is empty, and the gate passes over the whole module. The 11
packages #3229 listed had been remediated on main before it landed:

| Package | Remediated by |
|---|---|
| `pkg/api/grpc`, `pkg/server` | #2710 (RSA key policy, HMAC key length) |
| `pkg/backup`, `pkg/catalog` | #2939 (random-nonce AES-GCM, same stored layout) |
| `pkg/secrets` | #2939, #3037 (random-nonce AES-GCM; the ChaCha20-Poly1305 refusal is asserted) |
| `pkg/iam` | #3036, #2710 (the SHA-1 TOTP refusal is asserted) |
| `pkg/sdlc` | #2710 (webhook HMAC key floor) |
| `pkg/security` | #3037 (keyring decrypt opens through random-nonce AES-GCM) |
| `pkg/service` | #2710, #3037, #3239 (RSA key policy, AEAD refusals, RSA-PSS salt) |
| `pkg/signalbridge` | #3037 (the X25519 and SHA-1 refusals are asserted) |
| `pkg/xkms` | #2940, #3063 (Ed25519 random source; the explicit-IV AES-GCM refusal is asserted) |

`pkg/security`'s keyring encryption, which this page once listed as a known
gap, is among them, on both paths. `EncryptionManager.Encrypt` seals through
go-xkms's symmetric encrypter with no caller-supplied nonce
(`Keyring.Encrypt` passes none), so the encrypter draws one itself, which
`fips140=only` approves. Since #3037 `EncryptionManager.Decrypt` opens with
go-xkms's `GCMNonceModeRandom` over the same stored layout. No go-xkms change
was needed. `TestEncryptionManager_EncryptDrawsAFreshNonce`
(`pkg/security/encryption_test.go`) seals the same plaintext twice, asserts
two distinct nonces and opens both; in the gate it runs under `fips140=only`.

The list is not the evidence; a full-module run is. `pkg/policy` was never
excluded, yet its test fixtures signed with HMAC keys under the 112-bit floor
and failed the gate until they got 32-byte keys. The gate selects every
package, `api/proto` included, and excludes none.

The list may only shrink. An entry is one package with the remediation issue
in its comment. test/buildgates checks that Make evaluates the list empty and
that every assignment to it, `FIPS_EXCLUDE+=` and the other spellings
included, cites one; the target fails
on an entry that names no package or that leaves nothing to test
(`TestFIPSGateRefusesABadExclusion`). Adding an entry means a change made a
compliant package refuse: fix the change instead.

Two refusals the gate keeps as behaviour, not failures. Both shipped on main
before this row; each is pinned by the tests named here:

- Webhook HMAC secrets shorter than 14 bytes (112 bits, the FIPS 140-3 HMAC
  key floor, `sdlc.MinWebhookSecretBytes` in `pkg/sdlc/forge_gitea.go`) are
  refused in every mode. At configuration time the refusal is an
  `sdlc.InvalidInputError` on `secret`
  (`TestEnsureWebhook_RefusesASecretShorterThan112Bits` (`pkg/sdlc/forge_gitea_test.go`)).
  At verification it is an `sdlc.WebhookUnverifiedError`
  (`TestVerifyWebhook_RefusesASecretShorterThan112Bits` (`pkg/sdlc/forge_gitea_test.go`),
  `TestGitHubVerifyWebhook_FIPSRefusesAShortSecret` (`pkg/sdlc/forge_github_webhook_test.go`)).
  So a binding that works without FIPS cannot start failing when
  `fips140=only` is turned on.
- In FIPS mode, RSA-PSS signing refuses a salt longer than the hash with
  `kms.ErrPSSSaltLength` (FIPS 186-5 caps it at the hash length;
  `pkg/kms/xkms_backend.go`, #3239)
  (`TestXKMSBackend_SignPSS_RefusesBadDigestAndSaltLength` (`pkg/kms/xkms_backend_pss_test.go`)).


### Validation Requirements

**Pre-deployment checklist:**

```bash
# 1. Verify Go version (1.24+)
go version

# 2. Verify kernel FIPS mode
cat /proc/sys/crypto/fips_enabled
# Output: 1

# 3. Check kernel cmdline
cat /proc/cmdline | grep fips
# Should contain fips=1

# 4. Verify TLS configuration
openssl s_client -connect localhost:8443 -tls1_3 < /dev/null
# Should connect with TLS_AES_128_GCM_SHA256 or TLS_AES_256_GCM_SHA384

# 5. Verify that TLS 1.2 is refused
openssl s_client -connect localhost:8443 -tls1_2 < /dev/null
# Should fail with "alert protocol version"
```

---

## Operational Security

### Secrets Management

**JWT signing keys are not managed secrets.** There is no `jwt_secret` — no JWT key material can be configured at all. The ES256 token-signing key is generated inside the configured xkms backend at first boot and never leaves the keystore. The hardening decision is backend choice: select a hardware-backed xkms backend (TPM 2.0 or PKCS#11) so the signing key is hardware-protected.

**The daemon does not expand `${VAR}` in its configuration file.** A value such as `"${BACKUP_ENCRYPTION_KEY}"` is taken as those characters. A configuration file that holds a secret is itself a secret: keep it out of version control, set its mode to 600, and in Kubernetes mount the whole file from a `Secret`.

### Backup Encryption

```yaml
backup:
  enabled: true                        # Default: false
  storage_backend: "s3"
  default_compression: "zstd"          # Default
  default_encryption: "aes-256-gcm"    # Or "none"
  encryption_key: "<32-byte key, base64 or raw>"
  timeout: "30m"                       # Default
```

Without `encryption_key` the server logs a warning and writes unencrypted
backups, so check the log after the first start.

The CLI encrypts with a 32-byte key of its own, under a different algorithm
name:

```bash
quicbaas backup create nightly \
  --compression zstd \
  --encryption aes256 \
  --encrypt-key "$BACKUP_KEY" \
  --storage-type s3 --bucket quicbaas-backups --region us-east-1

quicbaas backup restore <backup-id> \
  --encrypt-key "$BACKUP_KEY" \
  --storage-type s3 --bucket quicbaas-backups --region us-east-1
```

### Secure Configuration Storage

**File permissions:**

```bash
# Configuration file permissions
chmod 600 /etc/quicbaas/.quicbaas.yaml
chown quicbaas:quicbaas /etc/quicbaas/.quicbaas.yaml

# Data directory permissions
chmod 700 /var/lib/quicbaas
chown -R quicbaas:quicbaas /var/lib/quicbaas

# Key storage permissions
chmod 700 /var/lib/quicbaas/keys
chmod 600 /var/lib/quicbaas/keys/*

# Log directory permissions
chmod 750 /var/log/quicbaas
chown quicbaas:adm /var/log/quicbaas
```

**AppArmor profile:**

```
#include <tunables/global>

profile quicbaasd /usr/bin/quicbaasd {
  #include <abstractions/base>
  #include <abstractions/nameservice>

  # Binary
  /usr/bin/quicbaasd mr,

  # Configuration
  /etc/quicbaas/** r,
  /etc/quicbaas/.quicbaas.yaml r,

  # Data
  /var/lib/quicbaas/ rw,
  /var/lib/quicbaas/** rwk,

  # Logs
  /var/log/quicbaas/ rw,
  /var/log/quicbaas/** rw,

  # Runtime
  /var/run/quicbaas/ rw,
  /var/run/quicbaas/** rw,

  # Network
  network inet stream,
  network inet6 stream,
  network unix stream,

  # Deny everything else
  deny /home/** rwx,
  deny /root/** rwx,
}
```

**SELinux policy:**

```bash
# Create custom SELinux policy for QuicBaaS
cat > quicbaas.te << 'EOF'
module quicbaas 1.0;

require {
    type quicbaas_t;
    type quicbaas_exec_t;
    type quicbaas_var_lib_t;
    type quicbaas_log_t;
    type quicbaas_var_run_t;
}

# Define domain
type quicbaas_t;
type quicbaas_exec_t;
domain_type(quicbaas_t)
domain_entry_file(quicbaas_t, quicbaas_exec_t)

# Allow network access
allow quicbaas_t self:tcp_socket create_stream_socket_perms;
allow quicbaas_t self:udp_socket create_socket_perms;
corenet_tcp_bind_all_ports(quicbaas_t)

# Allow file access
allow quicbaas_t quicbaas_var_lib_t:dir rw_dir_perms;
allow quicbaas_t quicbaas_var_lib_t:file rw_file_perms;
allow quicbaas_t quicbaas_log_t:dir rw_dir_perms;
allow quicbaas_t quicbaas_log_t:file rw_file_perms;
EOF

# Compile and install
checkmodule -M -m -o quicbaas.mod quicbaas.te
semodule_package -o quicbaas.pp -m quicbaas.mod
semodule -i quicbaas.pp
```

---

## Security Checklist

Use this checklist to verify your hardening implementation:

### Network Security
- [ ] Bind to specific interfaces (not 0.0.0.0 in production)
- [ ] Firewall rules configured
- [ ] NetworkPolicy applied (Kubernetes)
- [ ] Unix socket preferred for local access
- [ ] Listeners that are not needed disabled

### Authentication
- [ ] `auth.enabled: true` and `security.require_authz: true`
- [ ] Short access token TTL (5-15 minutes)
- [ ] Refresh token TTL configured
- [ ] Privileged users enrolled in MFA
- [ ] WebAuthn/FIDO2 enabled (optional)

### Authorization
- [ ] Least privilege roles assigned
- [ ] Custom roles for specific functions
- [ ] No wildcard permissions (except admin)
- [ ] ABAC policies for complex requirements
- [ ] Regular role audits scheduled

### Encryption
- [ ] Encryption at rest enabled
- [ ] KMS backend configured
- [ ] Key rotation scheduled
- [ ] Backup encryption enabled
- [ ] TLS for all network traffic

### Audit Logging
- [ ] IAM audit trail readable by the auditors (`quicbaas iam audit query`)
- [ ] Regular log reviews scheduled

### FIPS Mode (if required)
- [ ] Binaries built with `make build-fips`
- [ ] Kernel FIPS mode enabled
- [ ] Kernel cmdline contains fips=1
- [ ] TLS 1.3 on every connection

### Operational Security
- [ ] Configuration files that hold secrets have mode 600
- [ ] Restrictive file permissions
- [ ] AppArmor/SELinux configured
- [ ] Backup encryption enabled
- [ ] Regular security audits scheduled

---

## See Also

- [Architecture](architecture.md) · [API](api.md) · [CLI](cli.md) · [User guide](user.md)
- [Audit logging](../audit-logging/architecture.md)
- [Authorization](../authorization/user.md)
- [KMS](../kms/engineering.md)

---

## FIPS 140-3 Mode Reference

This section covers the configuration, the approved algorithms and the checks of FIPS 140-3 mode.

### Overview

QuicBaaS leverages Go 1.24+'s native FIPS 140-3 support via the `crypto/fips140` package. When FIPS mode is enabled:

- The Go crypto library uses the Go Cryptographic Module
- Under `GODEBUG=fips140=only`, non-approved cryptographic operations fail at runtime
- TLS automatically uses only approved cipher suites

### Configuration

#### Enable FIPS Mode

```yaml
security:
  fips_mode: true    # Refused at startup unless the kernel is in FIPS mode
```

#### Build with FIPS Support

```bash
# Builds bin/quicbaasd-fips and bin/quicbaas-fips
make build-fips
```

#### Check FIPS Status

```go
import "github.com/jeremyhahn/go-quicbaas/pkg/fips"

// Check if FIPS mode is enabled
if fips.Enabled() {
    fmt.Println("Running in FIPS 140-3 mode")
}

// Get detailed status for diagnostics
status := fips.GetStatus()
fmt.Printf("FIPS Enabled: %v\n", status.Enabled)
fmt.Printf("Kernel FIPS Mode: %v\n", status.KernelFIPSMode)
fmt.Printf("Kernel Cmdline: %v\n", status.KernelCmdline)
fmt.Printf("Crypto Provider: %s\n", status.CryptoProvider)

// Log status for audit purposes
fips.LogStatus()
```

### Approved Algorithms

These are the common approved algorithms. Others fail only under `GODEBUG=fips140=only`.

#### Symmetric Encryption

| Algorithm | Key Size | Description |
|-----------|----------|-------------|
| AES-128-GCM | 128 bits | AES-128-GCM authenticated encryption |
| AES-256-GCM | 256 bits | AES-256-GCM authenticated encryption |

#### Hash Functions

| Algorithm | Output Size | Description |
|-----------|-------------|-------------|
| SHA-256 | 256 bits | SHA-256 |
| SHA-384 | 384 bits | SHA-384 |
| SHA-512 | 512 bits | SHA-512 |

#### Digital Signatures

| Algorithm | Key Size | Description |
|-----------|----------|-------------|
| ECDSA P-256 | 256 bits | ECDSA with P-256 curve |
| ECDSA P-384 | 384 bits | ECDSA with P-384 curve |
| ECDSA P-521 | 521 bits | ECDSA with P-521 curve |
| RSA-2048 | 2048 bits | RSA (minimum for FIPS) |
| RSA-3072 | 3072 bits | RSA |
| RSA-4096 | 4096 bits | RSA |

#### Key Agreement

| Algorithm | Key Size | Description |
|-----------|----------|-------------|
| ECDH P-256 | 256 bits | ECDH with P-256 curve |
| ECDH P-384 | 384 bits | ECDH with P-384 curve |
| ECDH P-521 | 521 bits | ECDH with P-521 curve |

#### Key Derivation

| Algorithm | Description |
|-----------|-------------|
| HKDF | HMAC-based Key Derivation Function |
| PBKDF2 | Password-Based Key Derivation Function 2 |

#### Message Authentication

| Algorithm | Description |
|-----------|-------------|
| HMAC-SHA-256 | HMAC with SHA-256 |
| HMAC-SHA-384 | HMAC with SHA-384 |
| HMAC-SHA-512 | HMAC with SHA-512 |

### TLS Requirements

#### Minimum TLS Version

Every QuicBaaS connection is TLS 1.3, in FIPS mode and outside it. No setting selects a version.

#### Approved Cipher Suites

TLS 1.3 cipher suites:

| Cipher Suite | Description |
|--------------|-------------|
| TLS_AES_128_GCM_SHA256 | AES-128-GCM with SHA-256 |
| TLS_AES_256_GCM_SHA384 | AES-256-GCM with SHA-384 |

#### Server Certificate SANs

When no operator cert is configured, the server issues its own TLS
certificate from its CA (`pkg/server/server_cert_sans.go`). Its SANs are:

- `localhost`, `127.0.0.1` and `::1`;
- `server.host`, unless it is empty or `0.0.0.0`;
- the host the listeners bind, unless it is a wildcard;
- the machine hostname;
- `server.additional_san_dns` and `server.additional_san_ips`.

Each SAN appears once. DNS names are compared without regard to case. IPs
are compared by value, so `::1` and `0:0:0:0:0:0:0:1` are one entry. A host
or DNS entry that parses as an IP becomes an IP SAN. The config validator
rejects an entry in `server.additional_san_ips` that is not an IP.

On each boot the server compares the stored certificate with this set. If a
configured SAN is missing, the server revokes the stored certificate
(reason: superseded) and issues a new one over the same key. It logs one
line naming the added SANs. Adding a SAN to the configuration therefore
takes effect at the next restart. A certificate that already covers the set
is kept as it is.

Before revoking, the server asks the CA whether the stored serial is already
revoked. A boot that revoked the certificate but stopped before deleting it
leaves a revoked certificate stored; the next boot skips the revocation,
which the CA would refuse, and replaces the certificate. If the CA cannot
answer, the server refuses to start.

`security.tls_cert_file` and `security.tls_key_file` decide where the server
certificate comes from. There are four outcomes:

- **Neither path configured.** The server issues its own certificate and
  writes it to the default certs directory. On later boots the SAN check
  above runs on it.
- **Both files exist and hold this server's certificate.** The server treats
  the certificate as self-issued when its leaf is byte-identical to the
  certificate the CA stores for the server CN and chains to this CA. The
  server keeps managing it: the SAN check runs on it, and a re-issued
  certificate is written back to the configured paths.
- **Both files exist and hold any other certificate.** This covers a
  certificate from another CA, or one this CA has since superseded. The
  server treats it as the operator's, serves it as given and never re-issues
  it or writes over it.
- **A configured path is absent, or only one of the two is configured.** The
  boot fails with `ServerCertPathError` (matching `ErrServerCertPath`). The
  error names both configured paths and says which key is absent or unset.
  The server writes no certificate or key file.



### Linux Kernel FIPS Mode

QuicBaaS can detect and integrate with Linux kernel FIPS mode.

#### Check Kernel FIPS Mode

```bash
# Check if kernel FIPS mode is enabled
cat /proc/sys/crypto/fips_enabled
# 1 = enabled, 0 = disabled

# Check kernel command line
cat /proc/cmdline | grep fips
```

#### Enable Kernel FIPS Mode

```bash
# Add to kernel boot parameters
fips=1

# On RHEL/CentOS
sudo fips-mode-setup --enable
sudo reboot

# On Ubuntu/Debian
sudo apt-get install fips-initramfs
sudo update-initramfs -u
# Add fips=1 to GRUB_CMDLINE_LINUX in /etc/default/grub
sudo update-grub
sudo reboot
```

#### Automatic Detection

`fips.LogStatus()` logs this block; the daemon does not call it:

```
=== FIPS 140-3 Status ===
Go FIPS Mode: true
Kernel FIPS Mode: true
Kernel Cmdline fips=1: true
Crypto Provider: Go FIPS 140-3
========================
```

### Go 1.24+ FIPS Support

Go 1.24+ includes native FIPS 140-3 support. Build with GOFIPS140 to enable.

#### Build Requirements

```bash
# Requires Go 1.24+
export GOFIPS140=v1.26.0
go build ./cmd/quicbaasd
```

#### Verify FIPS Mode

Check if FIPS mode is active:

```go
import "github.com/jeremyhahn/go-quicbaas/pkg/fips"

status := fips.GetStatus()
if status.Enabled {
    fmt.Println("Go FIPS 140-3 Module active")
} else {
    fmt.Println("Using Go Standard Crypto")
}
```

### FIPS Mode Checklist

#### Build Requirements

- [ ] Go 1.24+
- [ ] `sh scripts/check-fips-module.sh fips <binary>` passes: the binary records the pinned module

#### Configuration

- [ ] fips_mode: true in configuration
- [ ] Every peer accepts TLS 1.3

#### Runtime

- [ ] FIPS mode enabled at startup
- [ ] Kernel FIPS mode enabled (if applicable)

#### Monitoring

- [ ] FIPS status logged at startup
- [ ] Non-compliant connections rejected

### Error Messages

| Error | Cause | Resolution |
|-------|-------|------------|
| crypto operation failed | Using non-approved algorithm | Use only FIPS-approved algorithms |
| TLS version below minimum | TLS 1.2 or lower | Enable TLS 1.3 on the peer |

### See Also

- [Go FIPS Documentation](https://go.dev/doc/fips) - Official Go FIPS docs
