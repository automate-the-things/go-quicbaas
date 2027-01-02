# Certificate Authority — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Implementation contract: TLS and CA configuration, invariants and errors. Feature folder: `docs/certificate-authority/`.

This page is QuicBaaS's own TLS configuration: which key loads which
certificate on which listener. The CA is go-xkms's:

- [Certificate Authority — Engineering](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/engineering.md)
- [Certificate types](https://github.com/automate-the-things/go-xkms/blob/main/docs/ca/certificate-types.md)
- [CA configuration](https://github.com/automate-the-things/go-xkms/blob/main/docs/ca/configuration.md)

The usage of an issue request selects a go-xkms profile and adds none:
`client` selects the `client` profile. Every other value, `server`, `both`, an
empty and an unknown one included, selects the `server` profile. The exception is
the Go SDK's `SignCSR` over gRPC and the Unix socket: it sends any value other
than `client` and `server` as no profile, and the CA applies its default.

Who creates a private key is in
[Architecture — Key Custody](architecture.md#key-custody--who-creates-a-private-key-and-where).

## Where TLS is used

Every network listener requires TLS 1.3. There is no key that turns TLS off.

The minimum holds for outbound connections too: a model provider, identity
provider, forge or registry without TLS 1.3 is refused. The error reads
`<host> does not speak TLS 1.3`, and in Go is a `*transport.PeerTLSVersionError`
(`sdk/go/transport`). Put a TLS 1.3 proxy in front of such a server.

| Channel | Listener keys | Certificate keys |
|---------|-------------|----------------------|
| REST, and QUIC (HTTP/3) on the same port | `server.rest.port` (default 8443), `server.rest.bind_address` | `security.tls_*` |
| gRPC | `server.grpc.port` (default 9443), `server.grpc.bind_address` | `security.tls_*` |
| MCP | `server.mcp.port` (default 11443) | `security.tls_*` |
| Raft between nodes | `raft.raft_address`, `raft.listen_address` | `raft.tls_*` or enrolment, see [below](#raft-between-nodes) |

`security.fips_mode: true` does not change the TLS cipher suites. The
configuration is refused when FIPS mode is not available on the system.

## Server certificate

| Key | Default | Meaning |
|---|---|---|
| `security.tls_cert_file`, `security.tls_key_file` | (none) | The server's own certificate and key. Set both or neither. |
| `security.tls_ca_file` | (none) | Extra client trust anchors. |
| `security.tls_client_auth` | `false` | Require a client certificate. Needs `security.tls_ca_file`; without it the configuration is refused. |
| `security.require_mtls` | `false` | Require a client certificate. |
| `server.additional_san_dns`, `server.additional_san_ips` | (none) | Extra names for the self-issued certificate. |

**With no certificate configured**, the platform CA issues
`<data_dir>/certs/server.crt` and `server.key` and writes its chain to
`<data_dir>/certs/ca-chain.crt`. The certificate names `localhost`,
`127.0.0.1`, `::1`, the configured host, the listeners' bind address when it is
not a wildcard, the machine's host name and the additional SANs. It is issued again at start when a configured name is missing.
It is valid for `ca.default_validity_days` (default 365).

**With a certificate configured** that the server's own CA did not issue, the
server presents it as it is and never issues it again. A configured certificate
that this CA issued for this server stays managed: the server issues it again
when a name is missing and writes it back to the configured paths. For a
certificate from another issuer:

```yaml
security:
  tls_cert_file: "/etc/quicbaas/certs/server.crt"
  tls_key_file: "/etc/quicbaas/certs/server.key"
  tls_ca_file: "/etc/quicbaas/certs/client-ca.crt"
  tls_client_auth: true
```

The server does not start when only one of the two files is set or a configured
path does not exist (`ServerCertPathError`). `quicbaasd` has no TLS flags: start
it with `quicbaasd start --config <file>`.

## Mutual TLS

A client certificate is verified whenever the client sends one.
`security.tls_client_auth: true` or `security.require_mtls: true` makes it
mandatory. The certificate must chain to a trust anchor and allow client
authentication.

### One client trust-anchor set

The client trust anchors are the platform CA, the certificates in
`security.tls_ca_file` and, in a cluster, the members' published platform CAs.
The same set anchors the RFC 8705 `tls_client_auth` authenticator, PIV
smartcard login and PIV invite activation, so a client the handshake accepts is
one they accept too.

- A `tls_ca_file` that cannot be read, or holds no certificate, stops the boot
  with a `ClientTrustAnchorsError`.
- The self-issued CA writes its chain only to
  `<data_dir>/certs/ca-chain.crt`. It never overwrites `tls_ca_file`.

### Connect with a client certificate

```bash
curl --cacert ./ca-chain.crt --cert ./client.crt --key ./client.key \
     https://quicbaas.example.com:8443/api/v1/health

quicbaas --tls --tls-ca ./ca-chain.crt --tls-cert ./client.crt --tls-key ./client.key \
         cluster status
```

## The cluster CA of the go-qrdb node

The embedded go-qrdb node accepts a client certificate only when its direct
issuer is the node's cluster CA or the registered CA of the tenant it claims.
The cluster CA is this server's own platform CA, and it is the only CA accepted
for any tenant. Nothing is added to the listeners' `ClientCAs` for it, and
`tls_ca_file` plays no part in it (`pkg/server/qrdb_cluster_ca.go`).

- The node is built with a cluster CA provider (`WithClusterCAKeyProvider`),
  which holds no CA until `adoptCA` binds the platform CA to it.
- On a boot with sealing on, go-qrdb wires that provider into the node's client
  trust itself and reads it on each use.
- On every other boot the server sets the cluster CA on the node's client trust
  pool (`SetClusterCA`): when the node is built if a CA is already bound, and
  each time `adoptCA` binds one.
- A replaced CA goes through `adoptCA` again, and the provider swaps to it
  atomically.

## Raft between nodes

A cluster with more than one node always uses mutual TLS. The first source that
is configured is used:

| Source | Keys |
|---|---|
| 1. Operator files | `raft.tls_cert_file`, `raft.tls_key_file` and `raft.tls_ca_file`. Set all three: a partial set is ignored. |
| 2. ACME enrolment attested by a TPM | `raft.raft_enrollment.acme.enabled`, `raft.raft_enrollment.acme.directory_url` |
| 3. A node key in hardware | `raft.raft_enrollment.key_backend`: `tpm2` or `pkcs11` |
| 4. Default | None. The first node creates the cluster CA; the other nodes fetch it and enrol with a software key. |

```yaml
raft:
  node_id: 1
  raft_address: "192.0.2.10:63000"
  listen_address: "0.0.0.0:63000"
  tls_cert_file: "/etc/quicbaas/certs/raft-node1.crt"
  tls_key_file: "/etc/quicbaas/certs/raft-node1.key"
  tls_ca_file: "/etc/quicbaas/certs/cluster-ca.crt"
```

A node certificate that you supply must name the host names and IP addresses
under which the other nodes reach it.

## CA configuration

The `ca` section is read when the platform CA is first created.

| Key | Default |
|---|---|
| `ca.root_common_name` | `QuicBaaS Root CA` |
| `ca.root_organization` | `QuicBaaS` |
| `ca.root_valid_years` | `10` |
| `ca.root_key_algorithm`, `ca.root_key_curve` | `ECDSA`, `P-256` |
| `ca.intermediate_enabled` | `true` |
| `ca.intermediate_common_name` | `QuicBaaS Intermediate CA` |
| `ca.intermediate_valid_years` | `5` |
| `ca.intermediate_key_algorithm`, `ca.intermediate_key_curve` | `ECDSA`, `P-256` |
| `ca.default_validity_days` | `365` |
| `ca.keystore_type` | (none): inherit the crypto configuration. `software`, `tpm2` or `pkcs11`. |
| `ca.root_key_password` | (none): the software key is not encrypted. A literal, or a `credential://` or `kms://` reference. |

`ca.keystore_type` places the CA keys. The server's TLS key is always a
software key.

## Certificate rotation

`quicbaasd` does not reload certificates while it runs. Rotation needs a
restart, one node at a time in a cluster.

1. Issue the new certificate, here with the platform CA:

   ```bash
   quicbaas ca issue --common-name quicbaas-server --usage server \
     --dns quicbaas.example.com --ip 192.0.2.10 \
     --validity-days 365 --output json > server-cert-new.json
   ```

2. Write the certificate and the key from that output to the files that
   `security.tls_cert_file` and `security.tls_key_file` name.
3. Restart the server.
4. Check the certificate that it serves:

   ```bash
   openssl s_client -connect quicbaas.example.com:8443 </dev/null 2>/dev/null | \
     openssl x509 -noout -dates
   ```

5. In a cluster, wait until `quicbaas cluster status` shows a healthy cluster
   before you continue with the next node.

There is no verb that replaces the platform CA.

## Troubleshooting

| Error | Cause and action |
|---|---|
| `x509: certificate signed by unknown authority` | The client does not trust the CA. Give it the server's `ca-chain.crt`. |
| `x509: certificate is valid for X, not Y` | The name is not in the certificate. Add it to `server.additional_san_dns` or `server.additional_san_ips` and restart, or issue your own certificate again with it. |
| `x509: certificate has expired or is not yet valid` | Check the dates with `openssl x509 -in server.crt -noout -dates` and the clocks of both machines. |
| `tls: bad certificate` | The client certificate does not chain to a trust anchor. Check it with `openssl verify -CAfile ca.crt client.crt`. |
| `tls: protocol version not supported` | The client does not offer TLS 1.3. |

## See also

- [KMS](../kms/engineering.md): keys for data encryption
- [Barrier](../barrier/engineering.md): the seal of the server
