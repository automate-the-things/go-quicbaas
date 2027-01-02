# OAuth 2.1 / OIDC — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-29
> Every verb and flag, with runnable examples. Feature folder: `docs/oauth2-oidc/`.

`quicbaas oauth2 client` manages OAuth clients. `quicbaas iam app` manages the same
records with fewer flags; it has no certificate or scope flags. Providers, linked
identities and sessions are under `quicbaas iam`.

The commands connect over the Unix socket unless `--transport` names another
transport or `--address` is a URL or `host:port`. `--tenant` selects the tenant
and defaults to `system`.

| Group flag | Description |
|---|---|
| `--output json\|yaml\|table` | Output format (default `table`); `yaml` prints the table |
| `-y`, `--yes` | Skip confirmation prompts |

## Subcommands

| Command | Description |
|---|---|
| `client register` (alias `create`) | Register a client |
| `client list` | List the tenant's clients |
| `client show <client-id>` | Show one client |
| `client update <client-id>` | Change a client |
| `client rotate-secret <client-id>` | Issue a new client secret |
| `client pin-cert <client-id>` | Replace the certificates of a self-signed mTLS client |
| `client delete <client-id>` | Delete a client |

## quicbaas oauth2 client register

| Flag | Description |
|---|---|
| `--name <name>` | Display name (**required**) |
| `--grant-type <type>` | Grant type, repeatable (default `client_credentials`) |
| `--redirect-uri <uri>` | Redirect URI, repeatable; required for `authorization_code`, and for every client over `--transport rest` or `quic` |
| `--response-type <type>` | Response type, repeatable (`code`) |
| `--resource-prefix <prefix>` | Resource namespace of the client, for attribute policies |
| `--auth-method <method>` | `client_secret_basic` (default), `client_secret_post`, `tls_client_auth` or `self_signed_tls_client_auth`; `tls_client_auth` needs `--cert-pem`, `self_signed_tls_client_auth` one of the three flags below |
| `--cert-pem <file>` | PEM file with the client's certificate |
| `--jwks <file>` | JSON file with a JWK Set that carries the client's certificates in `x5c` |
| `--jwks-uri <uri>` | HTTPS address where the client publishes that set |

The server accepts the grant types `authorization_code`, `client_credentials`,
`refresh_token` and `urn:ietf:params:oauth:grant-type:device_code`. It refuses
`implicit` and `password`.

```bash
# Service client
quicbaas oauth2 client register --tenant acme --name "my-service" \
  --grant-type client_credentials

# Web application
quicbaas oauth2 client register --tenant acme --name "portal" \
  --grant-type authorization_code --grant-type refresh_token \
  --redirect-uri https://portal.example.com/callback \
  --response-type code
```

Registration does not store `--scope`. Set the scopes with `client update` after
registration. For a `tls_client_auth` client it does not store the subject of the
certificate either.

### A client with its own certificate

A `self_signed_tls_client_auth` client (RFC 8705) registers the certificates that it
authenticates with. Give one of `--cert-pem`, `--jwks` and `--jwks-uri`. The
server's listener must trust the certificate, or its issuer, as a client CA. Otherwise
the TLS handshake refuses the certificate before the token endpoint sees it.
Such a client gets no secret.

```bash
# One certificate
quicbaas oauth2 client register --tenant acme --name "gpu-agent" \
  --auth-method self_signed_tls_client_auth --cert-pem ./client.pem \
  --redirect-uri https://gpu-agent.example.com/callback \
  --grant-type authorization_code --grant-type client_credentials \
  --response-type code

# Certificates that the client publishes and changes itself
quicbaas oauth2 client register --tenant acme --name "gpu-agent" \
  --auth-method self_signed_tls_client_auth \
  --jwks-uri https://gpu-agent.example.com/jwks.json \
  --redirect-uri https://gpu-agent.example.com/callback \
  --grant-type authorization_code --grant-type client_credentials \
  --response-type code
```

`--cert-pem` takes a file with one certificate. To register several, for example the
old and the new one during a change, use `--jwks`. The rules for the set and for the
address are in [`api.md`](api.md#client-certificates). A client that authenticates
with a secret refuses the three flags.

### The client secret is shown once

`register` and `rotate-secret` print the `client_secret` once. The server keeps
only a digest, so the secret cannot be shown again. If it is lost, rotate it.

## quicbaas oauth2 client update

`update` takes `--name`, `--grant-type`, `--redirect-uri`, `--response-type`,
`--resource-prefix`, `--scope`, `--auth-method`, `--cert-pem`, `--jwks` and
`--jwks-uri`. Only the flags that you pass are applied. A
repeatable flag **replaces** the stored list.

```bash
quicbaas oauth2 client update app_acme_ABC123 --name "Portal"

# Grant scopes. You can grant only scopes that you hold yourself.
quicbaas oauth2 client update app_acme_ABC123 --scope projects:read
```

To change a client to its own certificate, give the method and the certificate in one
command:

```bash
quicbaas oauth2 client update app_acme_ABC123 \
  --auth-method self_signed_tls_client_auth --cert-pem ./client.pem
```

A certificate, a set or an address replaces what the client had. A change to another
authentication method removes the client's certificates.

## quicbaas oauth2 client pin-cert

Replaces all certificates of a `self_signed_tls_client_auth` client. Give one of
`--cert-pem`, `--jwks` and `--jwks-uri`. A client whose certificate was pinned by its
thumbprint keeps working until you replace it here.

```bash
quicbaas oauth2 client pin-cert app_acme_ABC123 --cert-pem ./client-new.pem
```

## quicbaas oauth2 client rotate-secret

```bash
quicbaas oauth2 client rotate-secret app_acme_ABC123 --yes
```

Asks for confirmation unless `--yes` is given. The previous secret stops working
when the command succeeds.

## quicbaas oauth2 client delete

```bash
quicbaas oauth2 client delete app_acme_ABC123 --yes
```

The client can get no new tokens. Tokens that it already has stay valid until they
expire or are revoked.

## Identity providers

The commands act in the tenant that `--tenant` names (default `system`);
`operator` always acts in `system`.

| Command | Description |
|---|---|
| `iam provider create` | Register a provider |
| `iam provider list` | List the tenant's providers |
| `iam provider get --provider-id <id>` | Show one provider |
| `iam provider update --provider-id <id>` | Change a provider |
| `iam provider delete --provider-id <id>` | Delete a provider |
| `iam provider operator` | Register a provider for operators, in the system tenant |

| `create` flag | Description |
|---|---|
| `--provider <preset>` | `google`, `microsoft`, `azure`, `okta`, `auth0`, `github`, `gitlab` or `keycloak`; fills in the type, issuer and scopes |
| `--domain <domain>` | Provider domain; required for `okta`, `auth0`, `azure` and `keycloak`. `keycloak` takes the server alone (`keycloak.example.com`, realm `master`) or with a realm (`keycloak.example.com/realms/myrealm`) |
| `--provider-id <id>`, `--name <name>` | Identifier and display name |
| `--type <type>` | `oidc` or `oauth2`, without a preset |
| `--client-id <id>`, `--client-secret <secret>` | Credentials from the provider; the id is required |
| `--issuer-url <url>` | Issuer; required for `oidc` without a preset |
| `--scopes <list>` | Scopes to request |
| `--auto-provision` | Create a user on first login |
| `--default-roles <list>` | Roles of a new user |

`--allow-linking` needs `--allowed-email-domains`. gRPC and the Unix socket refuse
that list, and REST cannot store it, so these two flags work only with
`--transport embedded`.

```bash
quicbaas iam provider create --tenant acme \
  --provider okta --domain example \
  --client-id "$OKTA_CLIENT_ID" --client-secret "$OKTA_CLIENT_SECRET" \
  --auto-provision --default-roles <role>
```

## Linked identities and sessions

The `iam identity` commands act in the tenant that `--tenant` names (default
`system`).

| Command | Description |
|---|---|
| `iam identity link --user-id <id> --provider-id <id> --auth-code <code>` | Link an external identity to a user |
| `iam identity list --user-id <id>` | List a user's external identities |
| `iam identity unlink --user-id <id> --provider-id <id>` | Remove a link |
| `iam session list` | List your own sessions; `--user`, `--limit` |
| `iam session get <id>` | Show one of your own sessions |
| `iam session revoke <id>` | Revoke one of your own sessions |
| `iam session revoke-all` | Revoke all your own sessions; `--keep-current`, `--user` |

The session commands act for the signed-in user only: `--user` can name no one
else. They need `--tenant`, the signed-in user's tenant.
