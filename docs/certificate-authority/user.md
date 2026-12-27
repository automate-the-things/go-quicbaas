# Certificate Authority — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How to reach the CA, ACME and trust services through QuicBaaS.
> Feature folder: `docs/certificate-authority/`.

The certificate authority, ACME and trust anchors are go-xkms services. This
page covers what QuicBaaS adds: the CLI verbs, the permissions and the
transports.

| To learn about | Read (go-xkms) |
|---|---|
| Issuing, checking and revoking certificates; CRLs; profiles | [Certificate Authority — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/certificate-authority/user.md) |
| Getting a certificate over ACME | [ACME Issuance — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/acme-issuance/user.md) |
| Getting the trust bundle safely before you trust the server | [Trust Bootstrap — User Guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/user.md) |

> **To be removed.** The `ca` and `acme` verbs run on QuicBaaS's own
> certificate service, which the go-xkms services replace ([SPEC](../SPEC.md)
> rows `certificate-authority` and `acme`). Do not build on the
> `/api/v1/certificate` and `/api/v1/acme/*` routes.

## Prerequisites

- An initialised, unsealed server ([`../barrier/user.md`](../barrier/user.md)).
  A sealed server does not issue certificates.
- A signed-in user with the permissions for the task:

| Task | Permission |
|---|---|
| Read the CA certificate or bundle, list certificates | `certs:read` |
| Issue a certificate | `certs:generate` |
| Revoke a certificate | `certs:generate` over REST and QUIC; `certs:revoke` over gRPC, Unix and MCP |
| Use the `acme` verbs | `acme:write` |
| Read the cross-signed roots | `trust:read` over REST and QUIC; `certs:read` over gRPC, Unix and MCP |
| Publish DANE records, import CAs | `trust:write`; `certs:generate` over MCP |

Every flag is in [cli.md](cli.md).

## First run

Save the trust anchor, then use it for later commands:

```bash
quicbaas --transport rest ca export-bundle ./ca-chain.crt
quicbaas --tls-ca ./ca-chain.crt iam user list
```

Every client that connects needs this bundle.

## Common tasks

### Issue a certificate

```bash
quicbaas ca issue --common-name api.example.com --dns api.example.com \
  --validity-days 90 --output json > api-cert.json
```

The output holds the certificate, its chain and its private key. Store it
safely: the server does not keep the key.

### List and revoke

```bash
quicbaas --transport rest ca list
quicbaas ca revoke 7a4f3c1d
```

`revoke` takes the serial that `list` shows.

## Troubleshooting

| Symptom | Cause and action |
|---|---|
| Every `ca` verb fails after a restart | The server is sealed. Run `quicbaas barrier status`, then unseal it. |
| `ca info`, `bundle`, `list` or `export-bundle` fails as not implemented | These four verbs work over REST, QUIC and embedded only. Add `--transport rest`. |
| `GenerateCRL`, `IsRevoked` or `IsInitialized` fails in your program | `IsRevoked` works in embedded mode only. `GenerateCRL` and `IsInitialized` work over REST, QUIC and embedded; gRPC, Unix and MCP do not serve them. Use the routes in [api.md](api.md#certificates). |
| `ca revoke` rejects the argument | It takes the certificate serial in hex. |
| `acme renew` always fails | A renewal needs a new CSR. Create a new order and finalize it. |
| ACME validation is refused for a device on a private network | Reserved addresses are refused by default. Set `server.acme.allow_private_challenge_targets: true`. |
| `permission denied` reading the bundle | Grant `certs:read`. |
| `trust publish-dane` reports no publisher | The server has no DANE publisher. The application that embeds the server registers one. |
