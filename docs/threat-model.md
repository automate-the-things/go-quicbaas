# go-quicbaas threat model

> **Status: NORMATIVE** · Last verified: 2026-12-23

go-quicbaas is the platform's broker. It:

- resolves credentials at the moment they are used;
- federates identity: an operator registers OIDC, SAML, OAuth2 and LDAP identity providers (PAM, TACACS+ and RADIUS are **planned**);
- mints the platform token;
- runs the agentic runtime: agent daemons, AI agents in sandboxes, and an orchestrator;
- holds the accounts for LLM providers.

It keeps no access-control rules of its own. Every enforcement point asks the platform's single authorisation point.

This threat model is built from the product design. It covers the product as an operator deploys it and as its users use it. A control marked **planned** is part of the design; do not rely on it until the release notes for your version say it is available.

## Security properties the product provides

- **Credentials resolved at use time.**
  - Clients hold references, not secrets.
  - The broker resolves a credential when it is used, through go-xkms key custody.
- **Scoped, proof-of-possession tokens.**
  - Platform tokens are short-lived JWTs.
  - Their `scp` claim carries exactly the permissions resolved by the single authorisation point (go-qrdb).
  - Each token is bound to a DPoP key.
  - Any enforcement point can validate a token offline.
- **The single authorisation point.** The broker has no local role rules, so every decision is made by one policy decision point.
- **Sandboxed AI agents.** Each agent runs:
  - in a container with a private network namespace;
  - with deny-by-default bind mounts and read-only context repositories;
  - under a per-job service account, with a tool list filtered to that job's scopes;
  - with its tokens revoked when the job ends.
- **Image trust tiers.** An image tier is refused, never downgraded. The tiers are:
  - pinned: digest plus a detached signature;
  - attested: a host TPM quote;
  - measured: a PCR measurement.
- **Per-tenant encryption** of stored LLM account credentials.
- **Remote deploy without key exposure.** The deploy SSH key is held in go-xkms and never written to the operator's disk.
- **Invite-only by default.** Self-service registration is off unless the operator turns it on.

## Scope

### Deployment models

- A broker service, alone or clustered with go-qrdb.
- Agent daemons on worker hosts, enrolled with mutual TLS.
- AI-agent sandboxes started by those daemons.
- Identity providers: OIDC, SAML, OAuth2 and LDAP. PAM, TACACS+ and RADIUS are **planned**.

### Assets

| Asset | Notes |
|---|---|
| The token signing key | Whoever holds it can mint any scope. |
| Identity-provider credentials | Federation client secrets and LDAP bind credentials; RADIUS and TACACS+ shared secrets once those backends exist. |
| LLM provider credentials | OAuth refresh and access tokens, and API keys. |
| The broker's unseal material | — |
| Per-job service accounts and short-lived tokens | — |
| Tenant source code and context | Mounted into agent sandboxes. |
| The deploy SSH key | Held in go-xkms. |
| Scheduler jobs and their payloads | — |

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

1. **Users to the broker,** over REST, gRPC and MCP.
2. **The broker to the identity providers.**
3. **The broker to go-qrdb and go-xkms.**
4. **The control plane to the agent daemons,** over mutual TLS with tenant-bound certificates.
5. **A daemon to its AI-agent sandbox.**
6. **An AI agent to its LLM vendor.** This is the only sanctioned outbound boundary.
7. **The operator to a remote host,** for SSH deploy.

### Entry points

- The login endpoints, invitation redemption and registration.
- Token minting.
- The agent runtime operations: enroll, spawn, prompt, status, close, infer, list models and heartbeat.
- The MCP listener.
- Scheduler job submission.
- LLM account onboarding: the OAuth PKCE callback and API-key entry.
- Remote deploy.

## Threats

| ID | STRIDE | Threat | How the product mitigates it | Residual risk | What the operator must do |
|---|---|---|---|---|---|
| T1 | Spoofing, Elevation of privilege | The token signing key is stolen or misused. | Keys are published in a JWKS by key ID. Validators check `aud`, `exp` and the DPoP `cnf` claim. **Planned:** the signing key is held non-exportable in go-xkms, with a documented rotation procedure. | Whoever holds the key controls every enforcement point. | Rotate the signing key on schedule, and protect where the JWKS is published. |
| T2 | Spoofing | A captured DPoP proof is replayed. | Each proof is bound to the HTTP method and URL (`htm`, `htu`), to the token's key thumbprint, and to a short `iat` window. The broker's own token and session endpoints reject a reused proof `jti` from an in-memory replay cache held for the proof's lifetime (5 minutes when the proof has no `exp`). **Planned:** a `jti` replay cache at every other enforcement point. | The broker's replay cache is per process, so a proof replayed to another node, or to an enforcement point without a cache, inside the `iat` window is accepted. | Use TLS on every hop. Keep the proof window short. |
| T3 | Elevation of privilege | A disabled user or a removed role keeps access until the token expires. | Short-lived tokens. In the `online` and `hybrid` authorization modes (`security.authz_mode`, `hybrid` by default) each request also checks the token's liveness; `hybrid` caches a positive answer for `security.liveness_cache_ttl` (15 s by default). **Planned:** a revocation floor (a minimum `iat`) pushed to enforcement points when an account is disabled. | In `offline` mode access lasts up to the token lifetime; in `hybrid` mode up to the cache TTL. | Keep token lifetimes short. Use `hybrid` or `online` mode. |
| T4 | Spoofing, Information disclosure | Weaknesses in the identity providers: LDAP injection, LDAP without TLS, weak RADIUS algorithms, shared-secret reuse. | **Planned:** escaping of user input in LDAP filters, account lockout in the broker, and RADIUS and TACACS+ clients that FIPS mode restricts to approved algorithms. | Protocols such as RADIUS rely on shared secrets by design. | Use LDAPS or StartTLS. Keep RADIUS and TACACS+ on a management network, with a unique secret per client. |
| T5 | Elevation of privilege | Self-service registration grants an unintended role or isolation mode. | Off by default. When on, it offers administrator approval, a default role and allowed isolation modes. **Planned:** configuration that names a privileged default role is refused at load. | — | Keep the default role minimal and require administrator approval. |
| T6 | Information disclosure | An AI agent reads the LLM credential it uses and exfiltrates it under prompt injection. | The credential is passed through a file readable only by its owner, never on the command line. It is encrypted at rest per tenant. **Planned:** an inference proxy in the broker, so the sandbox holds only a job-scoped token for the proxy and never the provider credential. | Until the proxy is in place, the agent process can read the credential it uses. | Prefer short-lived access tokens to long-lived keys. Set spend and rate limits at the vendor. |
| T7 | Elevation of privilege | Prompt injection steers an agent to misuse its tools or token. | A per-job service account; the tool list filtered by scope; read-only context; tokens revoked when the job ends. **Planned:** per-call human approval for tools that write outside the tenant or send data out, and tool calls recorded in the audit log. | Anything within the job's scopes is reachable by a steered agent. | Grant each workflow the narrowest scopes. Review the actions an agent takes. |
| T8 | Information disclosure | Data leaves through the sanctioned LLM egress. | A private network namespace by default. Host networking is only by operator configuration. **Planned:** egress pinned to the vendor hosts in the tenant's account configuration. | The vendor endpoint receives the context the agent sends. | Agree data-handling terms with each vendor. Do not enable host networking for sandboxes. |
| T9 | Elevation of privilege | An agent escapes its sandbox through bind mounts, container privileges or a runtime socket. | A deny-by-default mount allowlist; symlinks resolved in both the control plane and the daemon; privilege flags folded into the trust-tier digest. **Planned:** mounts resolved by file descriptor rather than by path. | Container isolation depends on the host kernel and runtime. | Never allowlist the container runtime socket or sensitive host paths. Keep the runtime patched. Prefer rootless containers. |
| T10 | Spoofing | An agent daemon of one tenant accepts work for another tenant. | Daemon certificates carry the tenant. **Planned:** dispatch is bound to the certificate's tenant, and the CA profile sets that field. | — | Run separate daemon hosts for tenants with different trust levels. |
| T11 | Tampering | A malicious or swapped container image runs. | Image trust tiers (pinned, attested, measured); a tier is refused, never downgraded. | Trust rests on the signer key set. | Manage the signer keys in go-xkms, and remove retired signers. |
| T12 | Tampering, Repudiation | A scheduled job fires twice when leadership changes. | The scheduler asks go-qrdb who leads on every firing, uncached. A clustered scheduler cannot be built without a firing claim: each firing is claimed by one atomic compare-and-write in the store, and only the winner runs it. A claim that cannot be decided is not run. | — | Make job handlers idempotent. |
| T13 | Information disclosure | Tool discovery reveals the tool registry. | Every tool call needs a valid token and scope. A tool with no permission mapping is denied and left out of `tools/list`. **Planned:** discovery itself needs authentication. | The names of tools may be visible. | Do not expose the MCP listener publicly. |
| T14 | Spoofing | Remote deploy connects to an impostor host. | The deploy key is held in go-xkms. Host keys are checked fail-closed: a deploy with no pinned host key is refused, unless the operator sets the spec's `InsecureHostKey` opt-out, which accepts any host key. | With `InsecureHostKey` set, an impostor host is not detected. | Register target host keys before the first deploy, and never set `InsecureHostKey`. |
| T15 | Denial of service | Spawn or inference floods exhaust a host. | Every runtime call is checked against its scope. **Planned:** per-tenant quotas on concurrent spawns and on inference. | — | Set limits on the agent hosts. |
| T16 | Information disclosure | The broker's own unseal material is exposed. | It unseals through the go-qrdb barrier strategies. | A passphrase strategy is open to offline guessing. | Use a hardware or Shamir strategy, and never pass unseal material through environment variables. |

## Out of scope

- The authorisation decision point itself (go-qrdb).
- The CA and key service (go-xkms).
- The platform's reverse proxy and attestation (go-trusted-platform).
- The security of LLM vendors, and model behaviour outside the sandbox controls.
- Security of the host operating system and physical security.
- The build and release process of the product.
