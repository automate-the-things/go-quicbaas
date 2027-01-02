# IAM — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/iam/`.

IAM is built into every `quicbaas` node: tenants, users, roles, OAuth 2.1 / OpenID Connect applications, policies, MFA, sessions, federation with outside identity providers, delegated administration, GDPR requests and the audit log. It is always on; there is no switch to enable it and no separate IAM cluster. Its data replicates with the node's store.

Logins are passwordless: a user signs in with a passkey, a security key, a PIV smart card or a client certificate. The authenticators are go-xkms's ([WebAuthn](https://github.com/automate-the-things/go-xkms/blob/main/docs/webauthn/user.md), [PIV](https://github.com/automate-the-things/go-xkms/blob/main/docs/piv-smartcard/user.md)) and are enrolled as go-qrdb [auth factors](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth-factors/user.md). Policy decisions are go-qrdb's ([ABAC](https://github.com/automate-the-things/go-qrdb/blob/main/docs/auth/abac.md)).

## Prerequisites

- A running `quicbaas` node and an operator login (`quicbaas auth login`, see [CLI: quicbaas auth](cli.md#quicbaas-auth)).
- For passkey login, the WebAuthn relying party in the node's configuration. Every key is in [engineering: Configuration](engineering.md#configuration).

```yaml
# quicbaas.yaml
iam:
  webauthn:
    rp_id: "example.com"
    rp_display_name: "Example Application"
    rp_origins: ["https://example.com"]
    attestation_roots_file: "/etc/quicbaasd/fido-attestation-roots.pem"
  aaguid:
    allowlist_file: "/etc/quicbaasd/aaguid.json"
```

## First run

1. Create and provision a tenant with its first admin:

   ```bash
   quicbaas iam tenant provision acme-corp --name "Acme Corp" \
     --isolation-type prefix --admin-enrollment invite
   ```

2. Create a user. The user is `pending` until they enroll an authenticator:

   ```bash
   quicbaas iam user create alice@acme.com --tenant acme-corp --name "Alice" --roles developer
   ```

3. Register an OAuth application for your service:

   ```bash
   quicbaas iam app register --tenant acme-corp --name my-app \
     --redirect-uris "https://myapp.example.com/callback"
   ```

   The application uses the authorization code grant with PKCE (`S256`); the endpoints are published at `/.well-known/openid-configuration`.

4. Apply a policy:

   ```yaml
   apiVersion: iam.quicbaas.automatethethings.com/v1
   kind: Policy
   metadata:
     name: basic-access
     tenant: acme-corp
   spec:
     subjects:
       authenticated: true
     rules:
       - name: read-orders
         effect: allow
         actions: [read]
         resources:
           - orders/**
   ```

   `apiVersion` is `iam.quicbaas.automatethethings.com/v1` or `abac.quicbaas.automatethethings.com/v1`, which are read the same. A document with any other name is refused, and the error gives both. A batch import that holds such a policy is refused whole. A policy already stored under an earlier name keeps applying: it is read under the current name, and its next write stores that name.

   ```bash
   quicbaas iam policy apply -f basic-access.yaml --tenant acme-corp
   ```

## Common tasks

| Task | Command |
|------|---------|
| Ask whether a subject may act | `quicbaas iam pep check --tenant acme-corp --subject '{"id":"u1"}' --action read --resource orders/1` |
| Grant a role | `quicbaas iam role assign <user-id> <role-id> --tenant acme-corp` |
| Approve or reject a self-registered user | `quicbaas iam user approve <user-id>`, `quicbaas iam user reject <user-id> --reason "..."` |
| Enroll TOTP MFA | `quicbaas iam mfa enroll --user <user-id>`, then `quicbaas iam mfa verify <enrollment-id> --user <user-id> --code <code>` |
| Remove a lost passkey | `quicbaas iam webauthn delete --user <user-id> --credential <id>` |
| Sign a user out everywhere | `quicbaas iam session revoke-all --user <user-id>` |
| Add an outside identity provider | `quicbaas iam provider create --provider okta --domain acme --client-id <id> --client-secret <secret>` |
| Give an admin rights in other tenants | `quicbaas iam admin assignment create --user <user-id> --role <role> --tenant-ids t1,t2 --granted-by <admin-user-id>` |
| Record a consent or an erasure request | `quicbaas iam gdpr consent grant --user-id <id> --purpose <p> --version <v>`, `quicbaas iam gdpr deletion request --user-id <id>` |
| Read the audit log | `quicbaas iam audit query --event-type <type> --limit 50` |

Every verb and flag is in the [CLI reference](cli.md); every route and RPC is in the [API reference](api.md).

## Troubleshooting

| Symptom | Cause and fix |
|---------|---------------|
| A new user cannot sign in | The user is `pending` until they enroll a passkey, security key or PIV card. |
| `user suspend` fails with `UserSuspensionUnsupportedError` | Suspension is not served yet; the command changes nothing. Revoke the user's sessions or delete the user instead. |
| The authorize request fails with `invalid_request` | `code_challenge` and `code_challenge_method=S256` are required, and `redirect_uri` must equal a registered URI exactly. Only loopback `http://127.0.0.1` and `http://[::1]` URIs may use any port. |
| `redirect_uri` omitted and the request is refused | Omitting it works only when the application registered exactly one redirect URI. |
| The token request fails with `invalid_client` | Send `client_id` and `client_secret` in the form body or with HTTP Basic; the URL query is not read. |
| A refresh token is rejected after one use | Every refresh returns a new refresh token and revokes the one presented; store the new one. |
