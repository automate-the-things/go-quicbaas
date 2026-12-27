# go-quicbaas threat model

go-quicbaas is the platform's broker. It:

- resolves credentials at the moment they are used;
- federates identity, through external identity providers;
- mints the platform token;
- runs the agentic runtime: agent daemons, AI agents in sandboxes, and an orchestrator;
- holds the accounts for LLM providers.

Authorisation rules are defined in go-qrdb.

This threat model covers the product as an operator deploys it and as its users use it.

## Security properties the product provides

- **Credentials resolved at use time.**
  - Clients hold references, not secrets.
  - The broker resolves a credential when it is used, through go-xkms key custody.
- **Scoped, proof-of-possession tokens.**
  - Platform tokens are short-lived JWTs.
  - Their `scp` claim carries the token's permissions.
  - A token requested with a DPoP proof is bound to that proof's key.
  - Any enforcement point can validate a token offline.
- **The single authorisation point.** Authorisation rules are defined in go-qrdb.
- **Sandboxed AI agents.** Each sandboxed agent runs:
  - in a container with its own network namespace;
  - with deny-by-default bind mounts, and context repositories cloned inside the container.
- **Narrow agent identities.** A session the control plane enrols:
  - runs under its own identity, with a fixed set of permissions;
  - has each tool call checked against those permissions;
  - loses that identity when it ends.
- **Image trust tiers.** A tier that the operator requires and the host cannot prove is refused, never downgraded. The tiers are:
  - pinned: the image is named by its digest, which is verified after launch; a detached signature is verified when one is supplied;
  - attested: pinned, plus a host TPM quote;
  - measured: attested, plus a PCR measurement taken before the container starts.
- **Per-tenant encryption** of stored LLM account credentials.
- **Remote deploy without key exposure.** The deploy SSH key is held in go-xkms and never written to the operator's disk.
- **Invite-only by default.** Self-service registration is off unless the operator turns it on.

## Scope

### Deployment models

- A broker service, alone or clustered. go-qrdb runs inside the broker process.
- Agent daemons on worker hosts, enrolled with mutual TLS.
- AI-agent sandboxes started by those daemons.
- External identity providers.

### Assets

| Asset | Notes |
|---|---|
| The token signing key | Whoever holds it can mint any scope. |
| Identity-provider credentials | The secrets the broker uses with external identity providers. |
| LLM provider credentials | OAuth refresh and access tokens, and API keys. |
| The broker's unseal material | It opens the barrier that encrypts the broker's stored data. |
| Per-job service accounts and short-lived tokens | Whoever holds one acts with its permissions while it is valid. |
| Tenant source code and context | Mounted into agent sandboxes, or cloned inside them. |
| The deploy SSH key | Held in go-xkms. |
| Scheduler jobs and their payloads | A job runs later, for the tenant that owns it. Its payload can hold tenant data. |

### Actors

- **Legitimate:**
  - tenant users and administrators;
  - operators;
  - agent daemons and the AI agents they run;
  - peer platform services.
- **Adversaries:**
  - an external attacker against login;
  - a tenant attacking another tenant;
  - an AI agent steered by prompt injection, through repository content, tool output or issue text;
  - a compromised agent host;
  - a malicious container image;
  - a compromise at an LLM vendor.

### Trust boundaries

The rows of the [threat table](#threats) that cover each boundary are in brackets.

1. **Users to the broker,** over REST, gRPC and MCP. (T1, T2, T3, T13, T19)
2. **The broker to the external identity providers.** (T17)
3. **The broker to go-qrdb and go-xkms.** (T16, T18)
4. **The control plane to the agent daemons,** over mutual TLS 1.3. (T23, T24)
5. **A daemon to its AI-agent sandbox.** (T7, T9, T11)
6. **An AI agent to its LLM vendor.** (T6, T8)
7. **The operator to a remote host,** for SSH deploy. (T14)

### Entry points

- The login endpoints, invitation redemption and registration. (T5, T17, T19, T20)
- Token minting. (T1, T2, T3, T19)
- The agent runtime operations: enroll, spawn, prompt, status, close, infer, list models and heartbeat. (T7, T9, T11, T23, T24)
- The MCP listener. (T7, T13)
- Scheduler job submission. (T21)
- LLM account onboarding: a tenant submits an API key or OAuth tokens, or names a stored secret. (T22)
- Remote deploy. (T14)

## Threats

| ID | STRIDE | Threat | How the product mitigates it | Residual risk | What the operator must do |
|---|---|---|---|---|---|
| T1 | Spoofing, Elevation of privilege | The token signing key is stolen or misused. | Keys are published in a JWKS by key ID. Validators check `aud`, `exp` and, for a bound token, the DPoP `cnf` claim. | Whoever holds the key controls every enforcement point. | Rotate the signing key on schedule, and protect where the JWKS is published. |
| T2 | Spoofing | A captured DPoP proof is replayed. | Each proof is bound to the HTTP method and URL (`htm`, `htu`), to the token and its key thumbprint, and to a short `iat` window. A proof whose `jti` was already used is refused. | Each node remembers the proofs it has seen, so within the `iat` window a captured proof and token could be replayed to the same URL on another node. | Use TLS on every hop, and keep the clocks of clients and nodes synchronised. |
| T3 | Elevation of privilege | A disabled user or a removed role keeps access until the token expires. | Short-lived tokens. | Access lasts up to the token lifetime. | Keep token lifetimes short. |
| T5 | Elevation of privilege | Self-service registration grants an unintended role or isolation mode. | Off by default. When on, an account waits for an administrator's approval by default, the default role must be a built-in one, only the keyspace and barrier isolation modes are accepted, and reserved tenant names are refused. | An approved registrant administers the new tenant. The name and e-mail address that the approver sees are the ones the registrant typed. | Keep administrator approval on, confirm who the registrant is by another channel, and keep the default role minimal. |
| T6 | Information disclosure | An AI agent reads the LLM credential it uses and exfiltrates it under prompt injection. | The credential is never on the command line. A container receives it through a file readable only by its owner. It is encrypted at rest per tenant. | The agent process can read the credential it uses. | Prefer short-lived access tokens to long-lived keys. Set spend and rate limits at the vendor. |
| T7 | Elevation of privilege | Prompt injection steers an agent to misuse its tools or token. | A session the control plane enrols has its own identity with a fixed set of permissions. Each tool call is checked against them, and the identity is removed when the session ends. | Anything within the session's permissions is reachable by a steered agent. | Grant each workflow the narrowest scopes. Review the actions an agent takes. |
| T8 | Information disclosure | Data leaves through the outbound access an agent needs to reach its LLM vendor. | A container has its own network namespace by default. Host networking is only by operator configuration, and a spawn request that names it is refused. | The vendor endpoint receives the context the agent sends. The default sandbox network has outbound access. | Agree data-handling terms with each vendor. Filter outbound traffic from agent hosts. Do not enable host networking for sandboxes. |
| T9 | Elevation of privilege | An agent escapes its sandbox through bind mounts, container privileges or a runtime socket. | A deny-by-default mount allowlist, applied after symbolic links are resolved. A container starts with all capabilities dropped and a small set given back. | Container isolation depends on the host kernel and runtime. | Set the sandbox policy to `required`. Never allowlist the container runtime socket or sensitive host paths. Keep the runtime patched. Prefer rootless containers. |
| T11 | Tampering | A malicious or swapped container image runs. | Image trust tiers (pinned, attested, measured). A session below the operator's floor, or on a host that cannot prove the tier, is refused. A tenant can only tighten the floor. | A pinned image is the one that was named; whether its content is safe rests on who chose the digest and on the signer keys. | Set `orchestration.trust_policy` to `pinned` or higher, and remove retired signers. |
| T13 | Information disclosure | Tool discovery reveals the tool registry. | Every tool call needs an authenticated caller with the tool's permission, except three health tools. A tool with no permission mapping is refused. | The names of tools may be visible to an authenticated caller. | Do not expose the MCP listener publicly. |
| T14 | Spoofing | Remote deploy connects to an impostor host. | The deploy key is held in go-xkms. Host keys are checked fail-closed: a deploy with no pinned host key is refused, unless the operator sets the spec's `InsecureHostKey` opt-out, which accepts any host key. | With `InsecureHostKey` set, an impostor host is not detected. | Register target host keys before the first deploy, and never set `InsecureHostKey`. |
| T16 | Information disclosure | The broker's own unseal material is exposed. | It unseals through the go-qrdb barrier strategies. | A passphrase strategy is open to offline guessing. | Use a hardware or Shamir strategy, and never pass unseal material through environment variables. |
| T17 | Spoofing, Elevation of privilege | A forged or replayed answer from an external identity provider signs an attacker in, or takes over an existing account. | The login state is random, used once and short-lived. The ID token's signature, issuer, audience, freshness and nonce are checked. An existing account is linked by e-mail only when the provider allows it, the address is verified and its domain is listed; administrators, tenant owners and accounts with a second factor are never linked this way. | Whoever controls a provider can sign in as the users linked to it. | Enable only providers you trust. Leave linking and automatic provisioning off unless you need them, and list the allowed domains. |
| T18 | Information disclosure, Tampering | A tenant's request, or a reader of the disk, reaches keys or data held in go-qrdb or go-xkms. | go-qrdb runs inside the broker process, with no network link between them. Tenant key-value operations cannot reach the system keyspace, and the barrier encrypts stored data. | Whoever controls the broker process can use every key and read all data it can open. | Restrict access to the broker host. Never run with the seal strategy `none`. Use hardware-backed keys where you can. |
| T19 | Spoofing, Information disclosure, Denial of service | An attacker guesses credentials at the login and token endpoints, learns which accounts exist, or floods them. | A failed login gives one answer, whatever the reason, and the reason goes to the audit log. Requests are limited by source address, with a separate limit on the token endpoints that check a client secret. | An attacker who uses many source addresses gets a limit for each. | Require a phishing-resistant factor. Keep the rate limit on. Watch the audit log for failed logins. |
| T20 | Spoofing | A stolen or guessed invitation activates another person's account. | An invitation works once, in its own tenant, for 24 hours by default and 7 days at most. An unknown, used or expired one gives the same answer. | Whoever holds an unused invitation can redeem it first. | Send each invitation over a private channel, and keep its lifetime short. |
| T21 | Elevation of privilege, Denial of service | A submitted job runs in another tenant, runs a platform task, or takes the scheduler's capacity. | Creating a job needs the scheduler's create permission. A tenant's job is held to that tenant, and a job that names a platform handler is refused. The number of jobs that run at once is limited. | Tenants share that limit, so many jobs of one tenant can delay the jobs of another. | Grant the create permission sparingly, and watch the job history. |
| T22 | Information disclosure, Tampering | An attacker reads an LLM account's credential, or replaces it. | Creating, rotating and releasing a credential each need a permission. The credential is encrypted per tenant, and only the release operation returns it. The product runs no interactive OAuth sign-in. | A caller with the release permission can read the credential. | Grant the release permission only to those that start agents. Rotate a credential that may have leaked. |
| T23 | Spoofing | An impostor enrols as an agent daemon, or acts as one that is enrolled. | A daemon enrols with a client certificate issued by the server's CA. The certificate's tenant must be the one requested, and a name that another node holds is refused. | Whoever holds a daemon's private key can act as that daemon while it is enrolled. | Protect the key on each worker host, issue node certificates only to hosts you know, and [disable a node](agent-fleet/api.md) that may be compromised. |
| T24 | Spoofing, Elevation of privilege | An impostor of the control plane gives work to an agent daemon. | A daemon serves its runtime only over TLS 1.3 and requires a client certificate from the cluster's CA. It accepts calls only from a control-plane credential; a matching name is not enough. | Whoever holds the cluster CA's key, or a control-plane credential, can command the daemons. | Protect the CA key and the control-plane hosts. Do not expose the daemon's port beyond the control plane. |

A number is not used again when its row is removed.

## Cryptography that is not FIPS-approved

The standard build uses or offers these algorithms. [FIPS 140-3 compliance](security-hardening/engineering.md#fips-140-3-compliance) tells how to build and run the FIPS build.

| Algorithm | Where it is used | In the FIPS build |
|---|---|---|
| Argon2id | Derives keys from the barrier passphrase, and hashes stored PINs. | PBKDF2 is used. |
| HMAC-SHA1 | The default for TOTP codes. | HMAC-SHA256 is used, and SHA1 enrolments are refused. |
| ChaCha20-Poly1305 and XChaCha20-Poly1305 | Can be chosen for data encryption keys and for secrets. The default is AES-256-GCM. | Creating or rotating such a data encryption key is refused. Choose AES-GCM for secrets. |
| ChaCha20-Poly1305 in TLS 1.3 | One of the cipher suites offered. | Only the AES-GCM suites are offered. |
| X25519 and ChaCha20-Poly1305 in SSH | Offered when a node is deployed over SSH. | ECDH on the NIST curves, AES-CTR and HMAC-SHA-2 are used. |
| X25519 and X448 | Can be chosen for key-exchange keys in the software key backend. | Choose ECDH P-256 or P-384. |
| X25519 and XEdDSA | The Signal bridge. | Refused when the process runs with `GODEBUG=fips140=only`. |
| SHA-1 | The WebSocket handshake, where it is not a security function. | The WebSocket server does not start with `GODEBUG=fips140=only`. |
| BLAKE2b | Places keys on the consistent-hash ring, where it is not a security function. | It stays the default. SHA-256 can be selected. |

## Out of scope

- The authorisation decision point itself: see [go-qrdb](https://github.com/jeremyhahn/go-qrdb).
- The CA and key service: see [go-xkms](https://github.com/jeremyhahn/go-xkms).
- The platform's reverse proxy and attestation: see [go-trusted-platform](https://github.com/jeremyhahn/go-trusted-platform).
- The security of LLM vendors, and model behaviour outside the sandbox controls. The operator chooses the vendors; [provider accounts](accounts/user.md) tells how to cap and rotate their accounts.
- Security of the host operating system and physical security. The operator covers both; start from the [production checklist](deployment/production-checklist.md).
- The build and release process of the product. The operator checks the origin of the release that is installed.
