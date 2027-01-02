# Certificate Authority — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Every verb and flag, with runnable examples. Feature folder: `docs/certificate-authority/`.

What a CA, ACME or trust operation does is documented in go-xkms:
[CA CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/cli.md),
[ACME CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/cli.md),
[Trust Bootstrap CLI](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/cli.md).
This page lists the QuicBaaS verbs, their flags and their transports.

> **To be removed.** The `ca` and `acme` verbs run on QuicBaaS's own
> certificate service, which the go-xkms services replace ([SPEC](../SPEC.md)
> rows `certificate-authority` and `acme`).

## quicbaas ca

`ca` accepts `--output <json|table>` (default `table`).

| Verb | Purpose | Transports |
|------|---------|---|
| `info` | Show the issuing CA's metadata | REST, QUIC, embedded |
| `bundle` | Print the CA chain as PEM | REST, QUIC, embedded |
| `list` | List certificates the CA issued | REST, QUIC, embedded |
| `issue` | Issue a certificate; the server creates the key | All six |
| `revoke <serial>` | Revoke a certificate | All six |
| `export-bundle <path>` | Write the CA chain to a file | REST, QUIC, embedded |

On another transport the first three and `export-bundle` fail as not
implemented; add `--transport rest`.

### info and bundle

```bash
quicbaas --transport rest ca info
quicbaas --transport rest ca bundle > ./quicbaas-ca.pem
quicbaas --transport rest ca bundle --output json
```

### list

By default only certificates that are valid now are listed: not revoked and not
expired.

```bash
quicbaas --transport rest ca list --common-name api. --limit 50
```

| Flag | Default | Description |
|------|---------|-------------|
| `--common-name <substr>` | (none) | Case-insensitive substring filter on Common Name |
| `--include-revoked` | `false` | Include revoked certificates |
| `--include-expired` | `false` | Include expired certificates |
| `--limit <int>` | `0` | Maximum certificates to return (0 = no limit from the caller) |

The table ends with `(showing X of Y total)`, so a shortened list is visible.

### issue

The response holds the certificate, the chain and the private key as PEM. The
server does not keep the key.

```bash
quicbaas ca issue --common-name api.example.com --dns api.example.com --validity-days 90
quicbaas ca issue --common-name client-1 --usage client --key-algorithm ecdsa
```

| Flag | Default | Description |
|------|---------|-------------|
| `--common-name <string>` | (required) | Certificate Common Name |
| `--organization <string>` | (none) | Subject Organization |
| `--dns <name>` (repeatable) | (none) | DNS SAN entries |
| `--ip <addr>` (repeatable) | (none) | IP SAN entries |
| `--validity-days <int>` | `0` (server default) | Certificate validity in days |
| `--usage <profile>` | (none): `server` | `client`, `server` or `both`. `both` is refused until the go-xkms release in use carries the `tls-peer` profile, and any other value is refused. |
| `--key-algorithm <name>` | (none): `ecdsa-p256` | `ecdsa` (P-256), `rsa` (2048 bits), `ecdsa-p384`, `rsa-3072`, `rsa-4096` or `ed25519` |
| `--key-size <int>` | `0` | Sent to the server, which does not use it. Choose the size with `--key-algorithm`. |

### revoke

```bash
quicbaas ca revoke 7a4f3c1d
quicbaas ca revoke 0x7a4f3c1d           # 0x prefix accepted
```

The serial is the hex serial from `issue` or `list`.

### export-bundle

```bash
quicbaas --transport rest ca export-bundle ./quicbaas-ca.pem
quicbaas --transport rest ca export-bundle -          # write to stdout
```

The file is written with mode `0644` and replaces an existing file. A
confirmation line follows, except when the path is `-`.

### Errors

| Type | When |
|------|------|
| `CAArgRequiredError` | The positional argument is blank |
| `CAFlagRequiredError` | A required flag is missing, or `--limit` is negative |
| `CAExportWriteError` | `export-bundle` cannot write the target path; it wraps the file error |

## quicbaas acme

The verbs exist over REST and embedded only. With `--transport` `grpc`, `quic`,
`unix` or `mcp` the SDK opens a REST connection to the same `--address`; when
no REST address can be derived, the verb fails with a transport error.

`acme` accepts `--output <json|yaml|table>` (default `table`).

| Verb | Flags |
|------|-------|
| `register-challenge <name>` | `<name>` is `dns-01`, `endorse-01`, `enroll-01` or `http-01` |
| `issue` | `--csr <path\|->` (required), `--challenge-type` (required), `--challenge-value`, `--cert-output` |
| `new-order` | `--identifier <type>:<value>` (required, repeatable), `--challenge-type` |
| `finalize-order` | `--order-url` (required), `--csr <path\|->` (required), `--cert-output` |
| `renew <cert-url>` | `--cert-output` |

```bash
quicbaas acme register-challenge dns-01
quicbaas acme issue --csr ./api.csr --challenge-type http-01 --challenge-value api.example.com
quicbaas acme new-order --identifier dns:api.example.com --challenge-type http-01
quicbaas acme finalize-order --order-url <order-url> --csr ./api.csr --cert-output ./api.crt
```

`renew` always fails, because a renewal needs a new CSR. Use `new-order` and
`finalize-order`.

### ACME errors

| Type | Condition |
|------|-----------|
| `ACMEFlagRequiredError` | A required flag is missing |
| `ACMEArgRequiredError` | The positional argument is blank |
| `ACMEUnknownChallengeError` | The challenge name is not known |
| `ACMEIdentifierFormatError` | `--identifier` is not `<type>:<value>` |
| `ACMEReadError`, `ACMEWriteError` | A CSR cannot be read, or a certificate cannot be written |
| `ACMEEnrollCAUnsupportedError` | The CA cannot verify an enroll-01 request |

## quicbaas trust

The verbs work over REST, gRPC, QUIC, the Unix socket and embedded. Over MCP,
call the server's trust tools directly ([api.md](api.md#trust)); this CLI's
`cross-signed-roots` and `auto-import-aia` fail there. To fetch the first CA
bundle of a server you do not trust yet, use `quicbaas bootstrap`.

`trust` accepts `--output <json|yaml|table>` (default `table`).

| Verb | Purpose |
|------|---------|
| `publish-dane` | Publish DANE TLSA records for a name, port and certificate |
| `cross-signed-roots` | List the cross-signed roots |
| `auto-import-aia` | Import the CAs that a chain's AIA extensions name |

### publish-dane

```bash
quicbaas trust publish-dane --name api.example.com --port 443 --cert ./api.crt
```

| Flag | Meaning |
|------|---------|
| `--name` | DNS name for the TLSA records (required) |
| `--port` | TCP port for the TLSA records (required, 1–65535) |
| `--cert` | PEM certificate; `-` reads stdin (required) |

The server derives the records and hands them to the DANE publisher that the
embedding application registered. `quicbaasd` registers none, so the verb fails
with `TrustDANEPublisherError`, which names the cause.

### cross-signed-roots

```bash
quicbaas trust cross-signed-roots
quicbaas trust cross-signed-roots --roots-output ./cross-signed-roots.txt
```

The output is a list of subjects, not PEM. `--roots-output` writes the list to
a file.

### auto-import-aia

```bash
quicbaas trust auto-import-aia --chain ./leaf-and-intermediates.pem
```

`--chain` (required) takes a PEM file with one or more certificates; `-` reads
stdin.

### Trust errors

| Type | Condition |
|------|-----------|
| `TrustFlagRequiredError` | A required flag is missing |
| `TrustInvalidPortError` | `--port` is outside 1–65535 |
| `TrustReadError`, `TrustWriteError` | A file cannot be read or written |
| `TrustNoCertificatesError` | The PEM holds no `CERTIFICATE` block |
| `TrustCertificateParseError` | A `CERTIFICATE` block is not valid DER |
| `TrustDANEPublisherError` | `publish-dane` failed |
