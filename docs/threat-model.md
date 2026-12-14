# Threat model: go-quicbaas

**Layer 4, the broker.** quicbaas:

- resolves credentials at the time they are used;
- is the IAM front end (LDAP, PAM, TACACS+ and RADIUS through go-auth);
- mints the platform token: a JWT whose `scp` carries the permissions resolved by qrdb;
- is the agentic runtime: agent daemons, AI agents in sandboxes, and the orchestrator (handbook 16);
- holds the LLM provider accounts, which are the platform's only outbound trust boundary (handbook 23).

It has **no local RBAC**: every enforcement point calls `sdk/go/platformtoken` `(*Validator).Authorize` (handbook 08 §PDP).

**Status:** design-level. Code verification is owed.

## Scope

- **In scope:**
  - IAM authentication and backends;
  - platform-token minting and validation (offline, exact match on `scp`, DPoP);
  - `iam.self_service_registration`;
  - the secret resolver schemes `kms://` and `remote-kms://`;
  - agent daemons (`quicbaas agent serve`, gRPC `AgentRuntime`);
  - AI-agent sandboxes and trust tiers;
  - MCP (`tools/list` filtering);
  - the scheduler;
  - remote deploy;
  - the LLM account store (`account_secret_store.go`, a per-tenant DEK);
  - build and release (Makefile, bake).
- **Out of scope:**
  - the PDP itself (go-qrdb);
  - the CA and KMS (go-xkms);
  - the TP proxy (go-trusted-platform).

## Assets

| Asset | Notes |
|---|---|
| B1: platform-token signing key and its JWKS | Whoever signs a token with any `scp` controls every PEP in quicbaas and TP. |
| B2: IAM backend credentials | LDAP bind, RADIUS and TACACS+ shared secrets. |
| B3: LLM provider OAuth refresh and access tokens, and static API keys | Refresh tokens rotate strictly and are anchored to the original login (handbook 23). |
| B4: the broker's seal passphrase and the qrdb unlock path | IS-39. |
| B5: agent-job ServiceAccounts and short-lived OIDC tokens | Scoped by the workflow's `mcp_scopes`. |
| B6: tenant source code and context repos | Mounted read-only into agent sandboxes. |
| B7: the xkms-held SSH key used for remote deploy | — |
| B8: scheduler jobs and payloads | Stored under bare `sys:scheduler/` (V24). |

## Actors

- **Legitimate:**
  - tenants' users and admins;
  - operators;
  - agent daemons;
  - AI agents (Claude Code, Codex, OpenCode, Ollama);
  - TP and xkms as peers.
- **Adversaries:**
  - an external user attacking IAM;
  - a tenant attacking another tenant;
  - **a prompt-injected AI agent**, steered by repo content, MCP tool output or issue text;
  - a compromised agent host;
  - a malicious container image;
  - an LLM vendor-side compromise;
  - an attacker on the build host.

## Trust boundaries

1. **User to quicbaas** over REST, gRPC and MCP: authentication.
2. **quicbaas to the IAM backends** (LDAP, RADIUS, TACACS+, PAM).
3. **quicbaas to qrdb and xkms**: SDK calls, plus the **V1** direct `pkg` imports.
4. **Control plane to agent daemon** (mTLS, `OU=agents, O=<tenant>`).
5. **Daemon to AI-agent sandbox**: container, private netns, bind-mount allowlist, a 0600 env-file.
6. **AI agent to the outside world**: the LLM vendors. This is the only sanctioned outbound boundary.
7. **Operator to remote host** (SSH deploy).

## Entry points

- The login endpoints and the pre-auth invitation and registration routes.
- Token minting.
- `AgentRuntime`: Enroll, Spawn, Prompt, Status, Close, Infer, ListModels, Heartbeat.
- The MCP listener.
- Scheduler job submission.
- Account onboarding: the OAuth PKCE callback and static-key paste.
- Remote deploy.
- `make` and bake for builds.

## Threats

| ID | STRIDE | Threat | Existing control (design) | Gap / question | Risk |
|---|---|---|---|---|---|
| BA-1 | S/E | **Token signing key (B1) compromise or misuse.** | JWKS by kid; validators check `aud`, `exp` and the DPoP `cnf`. | Where the signing key lives. It should be an xkms key that never leaves the backend, not a file or a V28 local key. How kid rotation and revocation work. | H |
| BA-2 | S | **DPoP proof replay** at offline validators. | `htm`/`htu` binding, `cnf` thumbprint. | Offline validation has no shared `jti` cache, so a captured proof can be replayed within its `iat` window to the same `htu`. Bound the window tightly, and add a per-PEP `jti` cache. | M |
| BA-3 | E | **No revocation before `exp`.** A removed role or disabled user keeps access until expiry. | Short-lived tokens. | State the maximum TTL; push a revocation list or a minimum `iat` (not-before) to PEPs for disable events. | M |
| BA-4 | S/I | **IAM backend weaknesses:** LDAP filter injection, LDAP without TLS, RADIUS on HMAC-MD5 (an interop surface under ruling 7), TACACS+ secret reuse, PAM on the broker host. | go-auth; FIPS ruling 7 restricts or disables interop algorithms under FIPS. | Escape usernames in LDAP filters; require LDAPS or StartTLS; keep RADIUS and TACACS+ on a management VLAN; lock accounts in the broker, not only in the backend. | M |
| BA-5 | E | **Self-service registration**, if enabled, grants a role or an isolation mode the tenant did not intend. | `enabled: false` by default (invite-only); `require_admin_approval`, `default_role`, `allowed_isolation_modes`. | When it is enabled, `default_role` must not be able to name `admin`, `so` or `owner`. Validate the config at load. | M |
| BA-6 | I/T | **System records under bare `sys:`** (scheduler jobs with payloads, KMS version status, DB records) are enumerable by a tenant prefix sweep and writable through MVCC restore. | — | **V24 (medium-high, LIVE).** See go-qrdb DB-3. | H |
| BA-7 | I | **Parallel crypto outside xkms:** a local KMS, a crypto manager and `pkg/security/encryption.go`. | — | **V28, V29:** keys and algorithms outside the reviewed owner, without xkms policy, audit or rotation. | M |
| BA-8 | E | **Direct import of xkms internals** skips SDK authorisation hooks. | — | **V1 (high):** 66 importers, 17 of them non-test. | H |
| BA-9 | I | **An AI agent reads its own LLM credential** (B3), which is written into its env or config at spawn, and exfiltrates it under prompt injection. | 0600 env-file, never `-e`; per-tenant DEK at rest. | The env-file is 0600 *outside* the container, but the agent process inside reads the material by design. A refresh token handed to a sandbox gives long-lived account access, anchored to the original login. Prefer a broker-side inference proxy so the sandbox never holds B3; failing that, hand over access tokens only, never refresh tokens. | H |
| BA-10 | E | **Prompt injection** through context repos, issue text or MCP tool output steers the agent to misuse its scoped token or tools. | Per-job ServiceAccount; `tools/list` filtered by scope; read-only context repos; tokens revoked at job end. | Scope filtering limits the damage, but anything inside `mcp_scopes` is reachable. Mark tools that write or reach outside the tenant as needing human approval; record tool calls in the chained audit. (Precedent: N-7 in report.md, where fork text reached lane briefs.) | H |
| BA-11 | I | **Exfiltration through the sanctioned LLM egress.** A private netns blocks general egress, but the agent must reach its vendor. | Private netns by default; `host` only by operator config. | The vendor endpoint is an open channel for tenant code (B6). Pin vendor hosts in the egress filter, and state the data-handling terms per tenant. | M |
| BA-12 | E | **Sandbox escape** through bind mounts (symlink TOCTOU), container privilege, or the host Docker socket. | Deny-by-default allowlist, symlink resolution in both the control plane and the daemon; a config digest folds the privilege flags into the trust tier. | Resolve mounts with `openat2(RESOLVE_NO_SYMLINKS)` or an fd-based mount, not path resolution followed by a mount. Make sure the Docker socket is never in the allowlist. | M |
| BA-13 | S | **Cross-tenant agent daemon.** A daemon certificate for tenant A accepts spawns for tenant B. | `O=<tenant>` in the certificate. | Check that the control plane binds dispatch to the certificate's `O`, and that the CA refuses a CSR-chosen `O` (go-xkms KM-2). | M |
| BA-14 | T | **Malicious or swapped container image.** | Tier 0 pinned: digest plus a detached signature checked by the xkms verifier. Tier 1 attested: host TPM quote. Tier 2 measured: PCR 16. A tier is refused, not downgraded. | Strong design. Check the signer key set and how it is rotated. | L |
| BA-15 | T/R | **Scheduler double-fire on leader churn.** | CAS claim. | **V4.** Handbook 16 §7 still lists "no non-idempotent handler until a CAS claim lands". Check whether the claim has landed. | M |
| BA-16 | I | **MCP `tools/list` without authentication** discloses the tool registry. | Calls are refused. | **IS-9 (low)**, go-quicbaas#1127. | L |
| BA-17 | S | **Remote deploy trusts the target host key on first use.** | The SSH key is held in xkms and never lands on operator disk. | How the target host key is pinned. deployer-pin in TP is fail-closed with no TOFU; reuse it. | M |
| BA-18 | I | **The seal passphrase in clear** on the old node, passed through the env. | — | **IS-39.** Move to the xkms hardware strategy or Shamir, and never pass it through the env. | M |
| BA-19 | T | **Build-host weakening:** bake's filesystem entitlement check off for every build; a gate that prints matches; a private module needed to build. | — | **IS-24, IS-22, IS-26.** | M |
| BA-20 | D | **Spawn flooding** through `AgentRuntime` exhausts the host. | Per-RPC IAM scopes. | Per-tenant quotas on concurrent spawns and inference. | L |

## Related register and boundary items

- **Register:** IS-9, IS-22, IS-24, IS-26, IS-39, IS-54 (the review bot's login, on the SDLC-automation path), and IS-25 and IS-62 (credentials sent to the wrong forge; the factory precedent quicbaas's SDLC automation must avoid).
- **Boundary violations:** V1, V4, V23, V24, V28, V29, V31, V34 (the TP SDK exposes quicbaas `kmspb`).

## Recommendations (InfoSec proposes; Software applies)

1. **Keep LLM credentials out of the sandbox.** Run an inference proxy in the broker that attaches B3 on the way out, so the sandbox holds a job-scoped token for the proxy only. Until it exists, hand over short-lived access tokens, never refresh tokens.
2. **Hold the token-signing key in xkms** (non-exportable) and publish a rotation procedure. Add a per-PEP DPoP `jti` cache and a revocation floor (a minimum `iat`).
3. **Close V24, V28, V29 and V1** (in that order of exposure): system records under `__sys:`, crypto through xkms, and SDK calls instead of `pkg` imports.
4. **Gate dangerous tools.** Tools that write outside the tenant, push to a forge or send email need per-call human approval, whatever the scope says.
5. **Pin deploy host keys** through deployer-pin (fail-closed), not TOFU.
6. **Revert IS-24:** scope `BUILDX_BAKE_ENTITLEMENTS_FS` to the one target that needs it.
7. **Pin egress:** the agent netns may reach only the vendor hosts named in the tenant's account config.

## Code verification owed

- [ ] Where the token-signing key comes from and how kid rotation works (BA-1).
- [ ] DPoP `iat` window and any `jti` handling in `platformtoken` (BA-2).
- [ ] What spawn writes into the sandbox env and config from `account_secret_store.go` (BA-9).
- [ ] Bind-mount resolution: path-based or fd-based (BA-12).
- [ ] Dispatch bound to the certificate `O` (BA-13).
- [ ] The state of the scheduler CAS claim (BA-15).
- [ ] Remote-deploy host-key handling (BA-17).

## Basis, method and common threats

### Basis and limits

- **What the models rest on.** They were built from the handbook (`../handbook/software/docs/` 00–23, and mostly 01, 04, 05, 07, 08, 10, 12, 15, 16, 17, 18, 22, 23) and from this repository's register.md. Each statement cites its section and register item (IS-n) or boundary-violation item (V-n, from handbook 18).
- **These models are design-level:** they were built from the design documents, not from a read of the source code. Each ends with a list of code verification still owed.
- **No secret values appear in any model.** Paths, shapes and evidence only.
- **Unconfirmed items stay here.** A threat in a model is a hypothesis until it is verified. Only a confirmed exposure goes into `register.md`, with a severity, an owner and a fix.

### Method

- **Decomposition.** For each model: the assets, the actors, the trust boundaries (handbook 04 §nesting: TP ⊃ quicbaas ⊃ xkms ⊃ qrdb ⊃ quicraft) and the entry points.
- **Threats.** STRIDE per boundary crossing and per entry point. Each threat names its existing control (as the design states it), its gap, and a risk rating.
- **Risk rating.** Impact × likelihood at the project's current stage (alpha, not yet exposed to customers unless stated):
  - **H**: key or tenant-data compromise, or a cross-tenant break, reachable by a realistic actor;
  - **M**: needs an insider, a prior foothold or an unusual configuration, or a lower-impact break;
  - **L**: defence in depth, or hygiene.
- **Recommendations** prefer go-enclave (in-memory material), go-xkms (keys and certificates), go-quicbaas (credentials resolved at use time) and go-trusted-platform (attestation decides who receives what), per `handbook/software/conventions/dogfooding.md`.

### Threats common to every model

These hold for all ten models and are not repeated in each one.

| ID | Threat | Evidence | Risk |
|---|---|---|---|
| C-1 | **Release tampering.** Releases are unsigned and replaceable, and a release tag has been moved once already. A consumer pinned by tag can receive different code. | IS-14 (go-xkms), IS-43 (go-qrdb) | H |
| C-2 | **Unsigned history on main.** The signatures rule was removed from the P1 rulesets, and one ruleset requires no signed commits. A forged or unsigned commit is not stopped at merge. | IS-44, IS-68 | M |
| C-3 | **Review gate not enforced.** A required check that the ruleset does not require can be bypassed by merge. | IS-65 (go-enclave). Check every P1 ruleset the same way. | M |
| C-4 | **Rewritten or hidden history still served.** Old lineages, blobs included, are still fetchable by SHA from GitHub, and fold refs sit outside the branch view. Secrets removed by a rewrite remain public. | IS-16, IS-61, IS-19 | M |
| C-5 | **CI host trust.** Host-local caches and shared builders written by PR jobs and read by main, and build entitlements on the host. | IS-60, IS-24 | M |
| C-6 | **Agentic SDLC injection.** Lane briefs and self-check lists can quote text from fork PRs and review titles, so a crafted title becomes an instruction to a coding agent. | N-7 and its addendum (report.md, relayed to Software) | M |
| C-7 | **Dependency vulnerabilities and private modules.** Known-vulnerable modules, and builds that need private modules (reproducibility and exposure). | IS-56 (mcp-go SSRF), IS-26 | M |
| C-8 | **Duplicated security primitives.** Parallel transports, storage engines, locked memory and SPKI-pin copies outside their owning project mean a fix in the owner does not reach the copy. | V23, V27, V31, V33, V41 (handbook 18) | M |
| C-9 | **FIPS posture drift.** FIPS is activated at runtime (handbook 04 FIPS ruling 1), so a non-FIPS curve or KDF can be selected silently when activation is missing. | handbook 04 rulings 1–8 | L |
