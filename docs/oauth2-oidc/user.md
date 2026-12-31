# OAuth 2.1 / OIDC — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How to register clients, get tokens, and use an external identity provider. Feature folder: `docs/oauth2-oidc/`.

QuicBaaS plays two parts:

1. **It issues tokens.** It is an OAuth 2.1 and OpenID Connect provider for your
   services and tools.
2. **It accepts logins from your identity provider.** It sends the user to that
   provider and turns the result into a QuicBaaS user and token.

## Prerequisites

- TLS on the server.
- An account that may manage your tenant's clients.
- For an external provider: a client id and a client secret from it, and permission
  to register a callback address there.

## First run: register a client and get a token

```bash
quicbaas oauth2 client register --tenant acme --name "my-service"
```

The command prints a client id and a secret. The secret is shown **once**; save it
now. Then ask for a token:

```bash
curl -X POST https://quicbaas.example.com/oauth2/token \
  -u "$CLIENT_ID:$CLIENT_SECRET" \
  -d grant_type=client_credentials
```

A new client has no permissions, so its token gives access to nothing. Grant what the
client needs. You can grant only what you hold yourself:

```bash
quicbaas oauth2 client update "$CLIENT_ID" --tenant acme --scope projects:read
```

## Common tasks

### List and inspect clients

```bash
quicbaas oauth2 client list --tenant acme
quicbaas oauth2 client show "$CLIENT_ID" --tenant acme
```

### Replace a secret

```bash
quicbaas oauth2 client rotate-secret "$CLIENT_ID" --tenant acme
```

The old secret stops working at once. Plan a short interruption, or register a second
client, move to it, and delete the first.

### Let users log in with your identity provider

```bash
quicbaas iam provider create --tenant acme \
  --provider okta --domain example.okta.com \
  --client-id "$OKTA_CLIENT_ID" --client-secret "$OKTA_CLIENT_SECRET" \
  --auto-provision --default-roles <role>
quicbaas iam provider list --tenant acme
```

Register this callback address at the provider, with your tenant and the provider's
name:

```text
https://quicbaas.example.com/api/v1/auth/providers/acme/<provider-name>/callback
```

Without `--auto-provision`, a person who has no linked QuicBaaS user is refused.

### Connect an MCP client

An MCP client can find the server from its discovery documents. PKCE with `S256` is
always required, and the token goes in the `Authorization: Bearer` header. The browser flow does not
complete yet, because the authorization page does not log the user in: see
[the known gap](api.md#authorization-endpoint). A client can use a
`client_credentials` token.

### Check a token

Ask the server whether a token is still valid instead of reading its claims
yourself:

```bash
curl -X POST https://quicbaas.example.com/oauth2/introspect \
  -u "$CLIENT_ID:$CLIENT_SECRET" -d token="$TOKEN"
```

The answer has `"active": false` when the token is expired, revoked or not ours.

### Remove access

```bash
quicbaas iam session list --tenant acme
quicbaas iam session revoke <session-id> --tenant acme
quicbaas iam session revoke-all --tenant acme
quicbaas oauth2 client delete "$CLIENT_ID" --tenant acme
```

The session commands reach only the sessions of the signed-in user.

Deleting a client stops new tokens. Tokens that it already has stay valid until they
expire, by default 15 minutes after they were issued.

## Troubleshooting

| Symptom | Cause and action |
|---|---|
| `invalid_client` on a flow that worked before | The secret was rotated or the client was deleted. Rotate again and save the new secret |
| `invalid_scope` | The client was not granted that scope. Grant it with `client update --scope` |
| The token is valid but every request is denied | The client has no scopes, or the user has no roles |
| A token works on one service and fails on another | It was issued for a different audience. Ask for one with the right `resource` |
| `invalid_request` about the code challenge | The client does not use PKCE with `S256`. `plain` is not accepted |
| `invalid_grant` on refresh | The refresh token was already used. Each one works once; keep the newest |
| Federated login is refused although the password was right | The user has no link and automatic provisioning is off |
| Dynamic registration answers `access_denied` | It is off by default. An administrator turns it on, see [configuration](api.md#configuration) |

## What this feature does not do

- **It is not the user directory.** Users, groups and roles are in
  [IAM](../iam/user.md).
- **It does not decide what a token may do.** That is
  [authorization](../authorization/user.md).
- **It does not manage your identity provider.** Manage its users there.
