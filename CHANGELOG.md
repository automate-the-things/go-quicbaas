# Changelog

All notable changes to QuicBaaS will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **`secrets get` reads a raw-byte secret back verbatim (#143).** A value
  stored with `secrets put --from-stdin` or `--from-file` is not a JSON
  object; `secrets get` now writes its bytes unchanged instead of failing to
  unmarshal it (`-o json` carries it as `data`, or `data_base64` when it is
  not UTF-8). An integration case stores and reads one on every transport.
  Without `-o`, `secrets get` now prints the stored bytes for key-value
  secrets too; use `-o table` or `-o json` for the previous output.
- **Secrets rotation policies are performed, not only stored (#726).** The
  `secrets.rotation` scheduler system job (every 5 minutes by default,
  `Config.SecretsRotationScanInterval`) writes each secret whose policy's
  `next_rotation` has passed as a new version (`rotation_reason=scheduled`)
  and advances `next_rotation` by the interval. Before, `SetRotationPolicy`
  wrote the policy into metadata and nothing acted on it.

### Changed

- **A binding must set its open-PR cap.** `ProjectBinding` gains the required
  `open_pr_cap`: the most non-draft open pull requests the repository may hold
  (SF-TR-01). It has no default. A bind without a positive value is refused on
  `open_pr_cap` on every transport, and a binding stored before the field
  existed is refused on its next write until its owner sets the cap. The
  proto (field 23), the MCP bind schema, the Go and TypeScript SDKs, the CLI
  binding view carry it (#2362).

- **The retired `merge_train` binding setting is removed.** The merge train
  is gone (SF-TR-01), and with it the binding's `merge_train` block, the
  `MergeTrainPolicy` type in the module and the Go and TypeScript SDKs,
  protobuf field 17 of `ProjectBinding` (now reserved), its MCP schema entry,
  the CLI's "Merge train" row and the `train_ejected` label key. A client or
  stored binding that still carries `merge_train` is read without error; the
  field is dropped on the next write. The train's end-to-end tests go with
  it, including the live GitHub one, its `integration-test-train-github`
  target and the `github_live` build tag (#2362).

- **The worker image ships without npm.** npm, npx and corepack are
  removed after the agent CLIs and language servers are installed; node
  stays. The image scan no longer reports npm's bundled tar. A project
  build that runs npm cannot run in the worker image.

- **One embedded go-qrdb node per process.** A second Server that tries to
  build an embedded go-qrdb node while another one runs in the process is
  refused with `EmbeddedNodeRunningError`, before it opens a seal or TPM
  session. The CLI's concurrent first callers share one embedded server
  (#1648).

- **Module-credential and live-forge variables use forge-neutral names.**
  `make stage-gomodauth` reads the read token from `FORGE_READ_TOKEN`, and the
  key it looks up in the agent tokens file now defaults to `FORGE_READ_TOKEN`;
  a tokens file that keeps the token under another name sets
  `GOMODAUTH_TOKEN_KEY`. The live forge suite (`make
  integration-test-forge-gitea`) reads `FORGE_ITEST_BASE_URL`,
  `FORGE_ITEST_TOKEN`, `FORGE_ITEST_OWNER` and `FORGE_ITEST_REPO`.

- **The default ruler login is `company-agent`.** When `sdlc.rulers.default`
  is unset, comments from the `company-agent` forge login count as owner
  rulings. A deployment whose administrative agent uses another login names
  it in `sdlc.rulers.default`.

### Fixed

- CLI and SDK vector commands over MCP accept string vector ids and report namespace details, as on the other transports.
- PIV invite activation reports the activated user's ID on every transport.
- Self-registration that requires approval or email verification no longer leaves the new account usable before it is approved.
- An ABAC allow decision names the policy and rule the evaluator applied.
- An MCP vector batch that mixes namespaces is rejected.
- The MCP vector list returns the stored vectors, with paging.
- The Go SDK's MCP transport decodes flat vector search results.

## [0.16.0-alpha] - 2026-10-18

### Fixed

- **A refresh request can no longer widen scope beyond the original grant (go-quicbaas#1436).**

### Added

- **An MCP interop leg driven by an independent client (go-quicbaas#203).**
  `pkg/api/mcp/interop_official_client_test.go` serves the module tool
  surface over streamable HTTP on a loopback listener and drives it with the
  official MCP Go SDK (`github.com/modelcontextprotocol/go-sdk`, test-only).
  It asserts the initialize handshake (negotiated protocol version, server
  info, tools capability), `tools/list` against the server's tool registry,
  a `tools/call` result, and a JSON-RPC error for an unknown tool. Until now
  every MCP test was mark3labs/mcp-go talking to itself. The interop claims
  audit and the MCP claim sentences in `README.md` and
  `docs/mcp-server/api.md` now say what this leg proves.

- **gRPC interop leg (go-quicbaas#203).** `pkg/api/grpc/interop_connect_test.go`
  serves the gRPC facade behind the production interceptor chain, authorization
  included, over TLS on loopback, and drives it with `connectrpc.com/connect`
  in gRPC mode, a wire implementation that shares no code with grpc-go. It
  asserts TLS 1.3 with `h2`, an authenticated call, Unauthenticated and
  PermissionDenied refusals, Unimplemented for unknown methods, and an OK
  trailer at the end of a server stream. The gRPC row of the interop claims
  audit now names these tests.

- **`iam.NewSigningKeyManagerFromSigner(signer, alg)`** wraps an in-process
  `crypto.Signer` in a `SigningKeyManager`, deriving the `kid` from the public
  key as for xkms-backed keys. It cannot rotate: `Rotate` returns
  `SigningKeyRotationUnsupportedError`.

- **An x/oauth2 + go-jose interop leg tests the OIDC/OAuth2 provider.**
  `pkg/api/rest/oauth2_interop_test.go` drives discovery, the authorization
  code grant with PKCE and refresh, the client credentials grant,
  introspection (RFC 7662) and revocation (RFC 7009) through
  `golang.org/x/oauth2` and `go-jose`. A revocation authenticated with HTTP
  Basic answers 200 and the token then introspects as inactive.

- **An HTTP/3 interop leg driven by quic-go's own client (go-quicbaas#203).**
  `pkg/api/rest/http3_interop_test.go` serves the full REST router over
  HTTP/3 on a loopback UDP socket (TLS 1.3, ALPN `h3`) and drives it with
  quic-go's `http3.Transport`, not our SDK or `RESTClient`. It asserts that
  the discovery document is answered over HTTP/3, that a client-credentials
  token obtained through x/oauth2 over HTTP/3 introspects as active (and a
  tampered one as inactive), and that a raw QUIC client offering only `h2` or
  `http/1.1` is refused in the handshake with `no_application_protocol`. In
  production the router is mounted on go-qrdb's unified REST server, which
  owns the QUIC listener and its Alt-Svc advertisement; that listener is
  tested in go-qrdb.

- **`quicbaas iam invite show` and `quicbaas iam invite activate-piv`
  (go-quicbaas#358).** `show` prints a pending invite's user, permitted auth
  methods and expiry without consuming it. `activate-piv` binds a PEM PIV
  certificate to the pending user and activates them. It refuses a file that
  is not an X.509 certificate before any call. Both use the root `--tenant`
  and a `--token` flag, and go through the SDK `InviteClient` on REST, gRPC,
  QUIC, Unix and embedded. MCP serves no invite tools pending an owner ruling,
  so on `--transport mcp` both verbs fail with the SDK's error. New CLI
  integration tests cover `iam tenant provision` in cert and invite mode,
  then show and redeem the invite.

- **SDLC projects can bind to GitHub (go-quicbaas#617).** A binding with
  `forge.type: github` is now accepted: the GitHub adapter implements the
  whole forge surface (issues, labels, pull requests, reviews, check runs and
  commit statuses, Actions rerun, cancel and logs, webhooks, onboarding and
  collaborators) against the GitHub REST API, on github.com or a GitHub
  Enterprise Server API root. A merge names the head it was reviewed at and
  is refused, never retried, when the head moved. Deliveries are verified by
  `X-Hub-Signature-256`. GitHub's native merge queue is not used; its REST API
  has no route for it.

- **SDLC projects can bind to GitLab (go-quicbaas#618).** A binding with
  `forge.type: gitlab` is now accepted: the GitLab adapter implements the
  whole forge surface (issues, labels, merge requests, approvals, pipeline
  jobs and commit statuses, job rerun, cancel and logs, webhooks, onboarding
  and collaborators) against the GitLab REST API v4, on GitLab.com or a
  self-managed instance's API root. A merge names the head it was reviewed at
  and is refused, never retried, when the head moved. Deliveries are verified
  by comparing `X-Gitlab-Token` with the webhook secret in constant time.
  GitLab cannot record a request-changes verdict, so the module does not
  submit reviews there, and a protected branch names no required status
  context, so branch protection is reported as unsupported.

- **Design note for fleet placement, drift and actuation** (go-quicbaas#761).
  `docs/agent-fleet/placement.md` maps the archived wp13 placement and wp14 actuation commits
  onto today's fleet registry, host affinity and capacity admission. It covers
  the desired-state model, the drift report's refusal rules, actuation that is
  automatic for fungible work and needs per-move consent for everything else,
  the salvage slices, and the open questions. Documentation only. No code
  changes.

- **Prompt sets are served over REST, gRPC and MCP (go-quicbaas#805).**
  `service.PromptService` carries eight verbs over a tenant's prompt
  overrides: List, Get (by version too), Effective (with the resolution
  chain and its origin), Diff against the parent scope, History, Put
  (compare-and-swap on `expected_version`, `note` required), Rollback and
  Reset. Each verb is addressed by tenant, `scope` (`tenant`, `project` or
  `system`, which is read-only) and project.
- REST serves them under `/api/v1/prompts/{set}[/{name}]`. gRPC serves them as
  `quicbaas.prompt.v1.PromptService`, which Unix also serves. MCP serves them
  as the `prompt_*` tools. Reads need `prompts:read`, History needs
  `prompts:history`, and changes need `prompts:write`.
- Refusals map the same on every transport. A missing marker (named in
  the body), an unknown set or name, or a write at `system` is 400 /
  InvalidArgument. Not found is 404 / NotFound. A stale version is 409 /
  Aborted. No prompt store is 503 / Unavailable. Naming another tenant is
  403 / PermissionDenied.
- **The Go SDK and the CLI carry the prompt verbs (go-quicbaas#805).**
  `Client.Prompts()` returns `quicbaas.PromptsClient` with the same eight
  verbs, served by every transport: REST, gRPC, MCP and embedded have their
  own handlers, QUIC sends the REST routes over HTTP/3 and Unix delegates to
  gRPC. Each refusal keeps its class in the SDK (`IsInvalidInput`,
  `IsNotFound`, `IsConflict`, `IsUnavailable`); a transport without the
  service is refused with `PromptTransportUnsupportedError`.
- `quicbaas prompts list|get|effective|diff|history|put|rollback|reset` edits
  them from the command line, with `--project`, `--scope`,
  `--output table|json|yaml`, `--raw`, `-f FILE|-`, `--note`,
  `--expected-version`, `--version` and `--yes`. `rollback` and `reset` ask
  before they write unless `--yes` is given.
- Every gRPC service on the unified listener now reads the caller qrdb
  authenticated as its Subject, as REST and MCP already did, so prompt
  writes there name their author instead of being refused.

- **NPU sidecar device tier exercises the real tokenizer and startup (go-quicbaas#875).**
  `make test-npu-sidecar-device` now loads `HuggingFaceTokenizer` from a tiny
  WordPiece tokenizer built on disk at test time (no network, no download)
  and pins its load errors, special-token ids, untruncated body encoding,
  windowing at the model maximum and the padded attention mask. It also runs
  `python -m npu_embedding`'s `main` end to end over the tiny IR plus that
  tokenizer: warmup compiles every default bucket, and the served app embeds,
  enforces its token, and reports a missing NPU driver. With both tiers
  together `tokenizer.py` and `__main__.py` are above 90% coverage.

- **TypeScript SDK `barrier.enableEncryption()` (go-quicbaas#946).** The REST
  client posts go-qrdb's `BarrierEnableEncryptionRequest` (`strategy`,
  `mechanism`, `availability`, base64 `passphrase`, `shamir_threshold`,
  `shamir_total`, and `tenant_id` for a tenant barrier) to
  `POST /v1/barrier/enable-encryption` and resolves to
  `BarrierEnableEncryptionResponse` (`status`, `scope`). A refusal rejects with
  `APIError`. `make verify-api-shapes` no longer exempts the two types.

- **A truncated changed-file listing is an error, not a short list.** GitHub's
  3,000-file cap and GitLab's partial diff (`changes_count` `"N+"`) return
  `ChangedFilesTruncatedError` (`ErrChangedFilesTruncated`) from
  `ListPullRequestFiles`. See `docs/sdlc/review.md#listpullrequestfiles`.

- **The worker image installs the Gemini CLI** (`@google/gemini-cli`, pinned
  by the Makefile's `GEMINI_CLI_VERSION`, 0.64.0) beside Claude Code and
  Codex, for operators to use inside the container; nothing in the factory
  drives it. The image carries `io.quicbaas.worker.gemini.version`, the
  worker image probe checks `gemini --version` against `-gemini`, and the
  refresh installs npm's latest Gemini and refuses a rebuild that would
  downgrade it. Gemini is not in the content tag, so it never makes an image
  stale by itself (#1391).

- **The worker image declares its serena languages** in the
  `io.quicbaas.worker.languages` label (`go python typescript bash yaml
  markdown cpp rust ruby`), written once as the Dockerfile's
  `WORKER_LANGUAGES` default. The build fails when a listed language's
  server is not on the PATH, and the worker image refresh refuses a
  candidate whose label is missing, empty or names an unknown language, so
  the factory, which refuses an image without the label, is never handed
  one (#1394).

- **`Policy.Validate` checks the policy name against `metadata.name`
  (go-quicbaas#1401).** `ValidatePolicyRequest` carries `name = 3`. The
  server compares it with the document's `metadata.name` on gRPC, REST
  (`?name=` on `POST /api/v1/tenants/{tenant_id}/policies/validate`) and
  MCP (a top-level `name` argument); a mismatch returns `valid: false`
  with `*iam.PolicyNameMismatchError`'s text. An empty name is not
  checked. The SDK sends `policy.Name` on gRPC and Unix, REST and QUIC,
  and MCP, and omits it when empty. The embedded transport does not serve
  `Policy.Validate`.

- **Flagged policy records carry `load_error` on every transport
  (go-quicbaas#1411).** A policy whose stored record does not decode
  strictly is flagged and is not applied. Its get and list entries now carry
  `load_error`: the `reason` and the `unknown_keys` (key paths only, never
  values). This holds on REST, gRPC (new `Policy.load_error` proto field,
  message `PolicyLoadError`), MCP, and the embedded transport. The Go SDK's
  `iam.Policy` gains `LoadError` (`*iam.PolicyLoadError`), and the SDK
  REST, gRPC, MCP and embedded transports all fill it in.
- An operator repairs a flagged record with a policy update carrying a
  corrected document, or with a batch import of the same name and
  `UpdateExisting`. Either one replaces the record, which then loads clean.
  A delete removes it. Service-layer, REST and gRPC delete tests pin this. A
  malformed corrected document is refused, and the flagged record is left
  as it was.

- **JavaScript `IAMClient.assignRole` / `revokeRole` (#1423).** The JS SDK's
  only role-assignment verbs lived on `RBACClient`, whose `/api/v1/rbac/*`
  routes quicbaasd never served. `db.iam().assignRole(tenantId, userId,
  roleId)` now sends `POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles`
  with `{"role_id": roleId}`, and `db.iam().revokeRole(tenantId, userId,
  roleId)` sends `DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role}`,
  the routes the server serves and the TypeScript SDK already uses. Missing
  arguments are refused with `ValidationError` before any request is sent.

- **`make test-sdk-js` runs the JavaScript SDK's tests and lint
  (go-quicbaas#1424).** It installs `sdk/javascript` from its tracked lockfile
  with `npm ci`, then runs `npm test` and `npm run lint`. Lint now fails on
  warnings (`--max-warnings 0`), so the gate holds the clean baseline.

- **`iam.ErrRedirectURIRequired` (go-quicbaas#1439).** An authorization
  request that omits `redirect_uri` for a client with several (or no)
  registered redirect URIs is refused with this typed `invalid_request`
  error, reachable with `errors.Is` through the `AuthorizeDirectError`.
  The sole-URI default itself is described under go-quicbaas#1439 in
  `1434a-redirect-uri-rules.md`.

- **`authorization_response_iss_parameter_supported` (go-quicbaas#1444).** The
  OpenID configuration and OAuth authorization server metadata documents (and
  `iam.OAuthASMetadata`) advertise RFC 9207 §3 support; authorization success
  and error redirects carry `iss` equal to the advertised `issuer`.

- **Every KMS transport is tested for tenant scope (#1476).** On the
  embedded, gRPC and REST transports, a table covers each key and DEK verb:
  tenant B naming tenant A's key or DEK gets the same not-found a missing id
  gets and leaves tenant A's keys, policies and DEK unchanged, and tenant A
  still reaches its own. The tests run the real KMS service over
  `pkg/testutil/kmstenant`, an in-memory key manager shared by the transport
  tests.

- **`sdk/go/xkms/backend` re-exports `ErrKeyNotFound` and `ErrKeyAlreadyExists`.**
  They are the go-xkms key backends' own sentinels, so a consumer can match
  a missing key or a taken key ID with `errors.Is` without importing go-xkms
  (#1507).

- **Real-producer tests for Tier 1 and Tier 2 (build tag `tpm_simulator`).**
  They drive a provisioned go-xkms TPM on the simulator through
  `TPMAttestingRuntime` and the Verifier. They cover a matching baseline, a
  changed PCR, a quote over another nonce, and an AK certificate that does
  not chain to the tenant root. `pkg/testutil/tpmsim` holds the shared
  simulator provisioning. `attestationtest.CertifyAttestationKey` certifies a
  key the caller already holds, such as a TPM's IAK.

- **In-process container runtime core** (go-quicbaas#1349). `pkg/containerruntime`
  now runs containers with runc libcontainer v1.5.2 in-process, pulls images
  with go.podman.io/image/v5 (honouring the signature policy and digest pins)
  and unpacks root filesystems with go.podman.io/storage under the runtime's
  work directory. No external binaries or sockets are used.
- **Container init entry point** (go-quicbaas#1349). The agent's `main` calls
  `containerruntime.RunContainerInit` first on `linux && cgo` builds, so
  libcontainer can re-execute the agent as the container init through nsenter.
- **Make targets** (go-quicbaas#1349): `test-containerruntime`,
  `coverage-containerruntime` and `bench-containerruntime`.
- **Container runtime integration test** (go-quicbaas#1349).
  `make integration-test-containerruntime` runs `test/integration/containerruntime`
  in a privileged container against a local registry: containers that exit 0
  and 5, logs, stop, forced delete, digest pins, and that delete removes the
  root filesystem.

- **`quicbaas fleet deploy --local` installs a node on this host with no
  sshd.** The install primitives take `deploy.Target`; `*SSHClient` and the
  new `LocalTarget` (os/exec, atomic rename) implement it. A local deploy runs
  the same preflight minus the ssh, host-key and deploy-key checks, the same
  rendered unit or nohup launcher, and the same `--systemd auto|yes|no`.
  `--local` with `--ssh`, a spec `host`, or any ssh setting fails with
  `LocalSSHConflictError`. See `docs/agent-fleet/cli.md#local-install`.
- **`fleet stop`, `fleet start` and `fleet undeploy` take `--local`** and manage a `deploy --local` install with no ssh (`docs/agent-fleet/cli.md#lifecycle`).

### Changed

- **The service registry refuses a standalone qrdb node with a typed error.**
  `registry.NewFromClient` now takes a context and checks the node's
  capabilities first: a node without the raft Lease, MVCC and Watch planes
  fails with `RegistryRequiresRaftError` naming its mode, reported as a failed
  precondition on every transport, instead of the transport's raw
  not-configured error from the first lease call. A standalone boot logs one
  startup line saying so. See `docs/service-registry/architecture.md#run-mode-raft-only`.

- **The interop claims audit names the HTTP/3 leg and says where HTTP/3 is served (go-quicbaas#203).**

- **Admin, impersonation, GDPR and token-claim user ids are uint64
  (go-quicbaas#389).** `AdminAssignment.UserID`, `AdminCheckRequest.UserID`,
  `ImpersonationSession.AdminUserID` / `TargetUserID`, the admin and
  impersonation option structs, GDPR `RequestedBy`, `interfaces.Subject.UserID`
  and the platform token `uid` claim (`platformtoken.Claims.UserID`,
  `AuthorizedContext.UserID`) now hold qrdb's uint64 Snowflake. In JSON each
  is a decimal string, so an id above 2^53 keeps its precision.
- `IAMServiceAdapter` and the `pkg/service` admin and GDPR requests take the
  uint64 id. gRPC parses the proto string once in its handler; the embedded
  transport parses once at the request edge.
- REST parses `target_user_id`, `requested_by` and the `user_id` /
  `admin_user_id` query filters once, answering `400` for a value that is
  not a non-zero decimal uint64. The user-assignment and impersonation list
  responses carry `user_id` as a decimal string. MCP parses `user_id`,
  `target_user_id`, `admin_user_id` and `requested_by`, and its
  `UserIDArgError` now names the argument it refused.
- Still strings: OIDC subjects and the refresh token's `Subject`, which
  name a user or a service; audit actor ids, since an actor may be a
  service; and `BatchError.ID` and `UserImportItem.ID`, which are not
  Snowflakes.

- **Production `//nolint` directives drop from 39 to 13, each a proven
  false positive with its linter and reason named (go-quicbaas#559).**
  Stale directives are gone. Unchecked `sync.Map` type assertions in the
  policy cache and the sharded client are now checked, helpers that only
  tests called are deleted, and constants that tripped gosec's credential
  heuristic by name alone are renamed.

- **The Go SDK's test files carry no `//nolint` directives
  (go-quicbaas#559).** Nil-context guard tests pass a nil `context.Context`
  variable rather than the `nil` literal staticcheck flags, the QUIC
  transport tests verify the loopback server certificate instead of
  skipping verification, and the gRPC cost-settings test checks its type
  assertion.

- **Webhook deliveries are read by the bound forge's header names.** The event,
  delivery id and signature are taken from the headers of the forge the
  project is bound to. A delivery carrying another forge's headers is refused
  as unsigned.

- **`quicbaas_factory_spend_deferrals_total` gains a `reason` label
  (go-quicbaas#1058).** The label set is now `{tenant, project, axis, reason}`.
  `reason` is the quota refusal that deferred the project: `token_limit`,
  `cost_limit` or `provider_hold`. Any other value, including an empty reason
  and `within_limits`, is recorded as `other`, so the set is closed.
  `Metrics.RecordFactorySpendDeferral` takes the reason and normalizes it
  through `metrics.SpendDeferralReasonLabel`. Queries that aggregate the
  counter by its old three labels still sum correctly.

- **KMS documentation points at go-xkms (go-quicbaas#1258).**
  `docs/kms/` no longer restates go-xkms's key management, backends, AEAD
  safety limits and API schemas; each page links the go-xkms page and keeps
  only QuicBaaS's surface: the `Security().KMS()` / `Security().Crypto()`
  accessors, the transport and permission matrix, the CLI verbs and flags as
  the code defines them, the `kms:` configuration keys and the build tags.
  QuicBaaS's own key store, router and rotation are marked as being removed
  (SPEC row `kms`). Configuration keys and CLI verbs that do not exist
  (`kms.backends`, `kms.dek`, `kms.cluster_dek`, `kms policy`) are gone.
- **IAM authentication-factor documentation points at go-xkms and go-qrdb
  (go-quicbaas#1258).** `docs/iam/` no longer restates the go-xkms WebAuthn
  ceremonies, PIV slot attestation and error mapping, or go-qrdb's factor
  model and admin credential paths; it links them and keeps QuicBaaS's own
  surface: the per-tenant WebAuthn mount and its permissions, the enrollment
  assurance and AAGUID gates, the PIV attestation login rule, the invite and
  PIV activation flow, TOTP MFA, and the `quicbaas auth` / `iam mfa` /
  `iam webauthn` flags as the code defines them. Keys, routes and flags that
  do not exist are gone: `iam.enabled`, `iam.auth.*`, the `/api/v1/iam/mfa/*`
  routes, and the `auth factor rotate --new-*` flags.
- **Authorization and composition documentation points at go-qrdb and go-xkms
  (go-quicbaas#1258).** `docs/iam/` states that authorization decisions are
  go-qrdb's RBAC + ABAC authorizer and names what QuicBaaS still owns: its own
  policy store (being removed, SPEC row `iam`) and PEP policy distribution.
  The fictional policy compiler, bytecode evaluator, bloom filters,
  `pkg/abac`, `/api/v1/iam/pep/*` routes, and the dedicated-IAM-cluster and
  remote-PEP deployment models (`iam.mode`, `iam.remote`, `iam.pep`,
  `iam.oidc`) are gone. `docs/composition/api.md` links go-xkms for PIV,
  FIDO2, the CA and PIN management and keeps QuicBaaS's transports,
  permissions and per-tenant FIDO2 layer.

- **Authorization docs now cover only what go-quicbaas adds (go-quicbaas#1258).**
  `docs/authorization/architecture.md`, `engineering.md` and `user.md` link to
  go-qrdb for the RBAC authorizer, the ABAC decorator and the policy schema.
  They document only the per-tenant ABAC policy store, its sync into go-qrdb
  and the CLI tasks. Content describing code that does not exist is removed.
- **The KMS backend-selection section is reduced to the resolver as built
  (go-quicbaas#1258).** `docs/kms/engineering.md` now describes the
  `BackendResolver` surface, the hardware probe, the build tags, its callers
  and the known gaps, instead of the implementation plan.
- **A broken SDLC anchor in `docs/software-factory/requirements.md` is fixed
  (go-quicbaas#1258).**

- **Design and plan records moved out of `docs/` (go-quicbaas#1377).** The
  built and committed content of `docs/design/` and
  `docs/identity-refactor/PLAN.md` now lives in the owning feature folders.
  Plan-only material is dropped:
  - `docs/design/prompt-sets.md` → `docs/software-factory/prompt-sets.md`;
  - `docs/design/autonomous-control-loop.md` → `docs/orchestration/autonomy-and-dispatch.md`;
  - `docs/design/per-tenant-barrier-broker-api.md` → `docs/barrier/architecture.md`;
  - `docs/design/messaging-roadmap.md` → `docs/messaging/architecture.md`;
  - `docs/design/trusted-service-plane.md` → `docs/service-plane/architecture.md`;
  - `docs/identity-refactor/PLAN.md` → `docs/identity-refactor/architecture.md`;
  - `docs/design/orchestration-remaining-work.md` and
    `docs/design/shard-consolidation.md` are removed: the first was plan-only
    and the second is superseded by the multi-tenancy shard allocation.
- **Docs carry no fleet host names, dated rulings or waivers.** The
  embeddings NPU page names its measurement workstation by hardware class.
  The public-releasability page states the host and path classes by role. The
  SDLC and admission pages state owner rulings as rules.

- **GitLab refuses a merge or rebase on a project whose `squash_option` is
  `always`** with `ForgeUnsupportedError`, before the merge request is
  written (`docs/sdlc/architecture.md#the-forge-seam`).
- **A GitHub binding with no URL defaults to `https://api.github.com`.**
- **`DefaultWebhookEvents` includes `pull_request_review`.**
- **GitHub and Gitea redact the webhook secret from a refused create or update**
  the same way GitLab does.

- **`spec_yaml` is read as a full policy document only when it sets both
  `apiVersion` and `kind`.** Otherwise it is read as the `spec`. REST,
  gRPC, MCP and embedded now share one parser, `iam.ParsePolicyYAML`.
  Before this change MCP took any YAML with an `apiVersion` as a full
  document. The tenant and name always come from the request. YAML that
  does not parse is refused with `ErrPolicyInvalid`.

- **Stored policy records load strictly and fail closed
  (go-quicbaas#1401).** A policy record read back from storage is decoded
  with known keys only. A record with unknown keys, or one that does not
  decode, is not applied, so it denies: the ABAC sync does not load it and a
  simulate on it denies. `GetPolicy` returns `*iam.StoredPolicyDecodeError`
  (`ErrPolicyRecordInvalid`), and an export of the tenant is refused with
  that error.
- Each load of such a record is logged at WARN with the tenant, the policy
  name and the unknown keys.
- `ListPolicies` returns the record as a flagged entry in its place. Clients
  see its policy name and that it has no rules. The reason and the keys are
  not on the entry; they are in the WARN log.
- A flagged record is never skipped by the ABAC sync: until it is repaired or
  deleted, every request in its tenant is denied (a record whose tenant is
  unknown denies in every tenant), and the WARN log names the policy.
- A repair or delete of a flagged record that is rolled back after a failed
  ABAC sync restores the record's original stored bytes, so it stays flagged.
- Policy validation with a name and no policy reports the policy as invalid
  instead of panicking.
- MCP policy validate accepts the record metadata an SDK policy carries
  (`tenant_id`, `created_at`, `updated_at`) and still refuses unknown keys
  by name.
- REST policy validate of an SDK-format body checks the `spec_yaml`
  document's own `metadata.name` against `?name=`.
- Update and delete still reach the record, so an operator can repair it
  with an update or remove it with a delete.
- A well-formed stored record (with `when` and `unless` conditions,
  metadata and variables) loads whole and makes the same decisions as the
  same policy built in Go.

- **Each vector REST route and MCP tool now requires the action go-qrdb
  declares for that operation** (`qrdb.v1.permission` on its `Vector*`
  RPCs), so all transports agree with the gRPC table. A role granted only
  the old action loses access to these routes and tools. Parity tests on
  REST, MCP and gRPC fail when a vector route, tool or RPC has no pinned
  action. See `docs/authorization/engineering.md#vector-actions-reference`.

  REST:

  | Route | Was | Now |
  |-------|-----|-----|
  | `DELETE /api/v1/vector/namespaces/{namespace}/vectors/{id}` | `vector:namespace_delete` | `vector:delete` |
  | `GET /api/v1/vector/namespaces/{namespace}/vectors/{id}` | `vector:namespace_list` | `vector:get` |
  | `GET /api/v1/vector/namespaces/{namespace}` | `vector:namespace_list` | `vector:namespace_info` |
  | `PUT /api/v1/vector/namespaces/{namespace}` | `vector:upsert` | `vector:namespace_create` |
  | `PUT /api/v1/vector/namespaces/{namespace}/vectors/{id}/metadata` | `vector:upsert` | `vector:update_metadata` |
  | `GET /api/v1/vector/admin/compact/progress` | `vector:get` | `vector:get_compaction_progress` |
  | `POST /api/v1/vector/admin/export/{namespace}` | `vector:upsert` | `vector:list` |
  | `POST /api/v1/vector/admin/import/{namespace}` | `vector:upsert` | `vector:batch_upsert` |

  MCP:

  | Tool | Was | Now |
  |------|-----|-----|
  | `qrdb_vector_delete_namespace` | `vector:delete` | `vector:namespace_delete` |
  | `qrdb_vector_list_namespaces` | `vector:list` | `vector:namespace_list` |
  | `qrdb_vector_get_namespace_info` | `vector:get` | `vector:namespace_info` |
  | `qrdb_vector_search_by_id` | `vector:search_similar` | `vector:search_by_id` |

  gRPC is unchanged. Vector health (`GET /api/v1/vector/health` and
  `VectorDB/Health`) still requires `vector:namespace_list`, because
  go-qrdb declares no health action.

- **gRPC vector Export and Import refuse an unknown format or compression.**
  A format other than `json`, or a compression other than `none` or `gzip`,
  now returns `InvalidArgument` (on Import, the batch counts as failed).
  Before, it fell back to json with no compression without saying so.

- **SDK API change: a policy `version` is refused, not ignored (go-quicbaas#1409).**
  Policies are not versioned and nothing compares and sets on a version.
  Before, every transport accepted a `version` and dropped it silently.
  - SDK `client/iam` `PolicyClient.Update` refuses a non-zero
    `UpdatePolicyRequest.Version` with `PolicyVersionUnsupportedError`
    before sending, on every transport. The doc comments on
    `UpdatePolicyRequest.Version` and `Policy.Version` no longer promise
    optimistic concurrency.
  - REST `POST /policies/` and `PUT /policies/{policy_name}` answer 400
    when the body carries a non-zero `version`, at the top level or inside
    a `policy` object.
  - MCP `quicbaas_iam_policy_create` and `quicbaas_iam_policy_update`
    refuse a non-zero `version` argument or `policy.version` with
    `PolicyVersionUnsupportedError`, and nothing is written.
  - A zero or absent `version` creates and updates as before. gRPC has no
    version field on the wire.

- **Policy get returns the flagged entry (go-quicbaas#1411).** The policy
  engine's `GetPolicy` returns the flagged entry (name, no rules, `LoadError`
  set) instead of the decode error, the same entry the list returns. A REST
  get of a flagged record now answers 200 with `load_error`.
- **Update refuses a flagged entry (go-quicbaas#1411).** `UpdatePolicy`
  refuses a policy whose `LoadError` is set, so a get-then-patch writer
  cannot write a flagged entry back over the stored record. A batch import
  now sees a flagged record as existing, so without `UpdateExisting` it
  reports the policy as already present and leaves the record untouched.

- **One object store resolver builder.** The reencrypt worker and the object
  storage service now share `Server.newObjectStoreResolver`. In both, the node
  `EnabledBackends` lists the configured storage backend names. The reencrypt
  worker's copy used to list KMS backend types, which nothing read.

- **`sdk/go/transport/grpc.StatusErrorCode`** exports the gRPC-status to SDK
  error-code table. Both the gRPC client and the embedded transport use it,
  so the two transports cannot drift apart.

- **`make lint` is split into `make lint-pre` and `make lint-go` (#1416).**
  `lint-pre` runs the prerequisites (`vet-integration`, `verify-naming`,
  `check-nolint`, `secure-analyzer`, `secure-analyzer-self-test`); `lint-go`
  runs golangci-lint alone with its `--timeout=20m` and signal-kill triage.
  `make lint` is still their composition, with the same output and exit
  codes, so CI is unchanged. Both share one canned recipe. The Makefile
  comments record the wall times measured on a loaded lane node.
- **`make secure-analyzer` is split per tag set (#1416).** It took 616 s on
  a loaded lane node, past one 600 s call, so each unit tag set has its own
  target (`secure-analyzer-maximal`, `-standard`, `-lean`, `-minimal`,
  `-desktop`) and the integration, hardware and Go SDK integration passes
  run as `secure-analyzer-integration`. `secure-analyzer` is their
  composition, so `make lint-pre` and `make lint` run the same checks with
  the same exit codes. The other prerequisites already fit on their own:
  `vet-integration` 153 s, `secure-analyzer-self-test` 89 s, `verify-naming`
  and `check-nolint` about 1 s.

- **The JavaScript scheduler client speaks the server's REST contract.**
  - `createJob` requires `handler`, validated client-side. A delayed job
    requires `delaySeconds`.
  - New request options: `handler`, `executeAt` (Date or RFC 3339 string),
    `delaySeconds`, `priority`, `timeoutSeconds`, `labels` (string map),
    `nodeAffinity`, `targetTenantId`. `listJobs` adds `cursor`, `handler`
    and `targetTenantId`. `getJobHistory` adds `cursor`.
  - `updateJob` sends `PUT` (the server has no `PATCH` route).
  - `createJob` returns the full job. `deleteJob` returns `{ jobId, deleted }`.
    Pause, resume and cancel return `{ jobId, previousStatus, newStatus }`.
    `triggerJob` returns `{ jobId, status, triggeredAt }`. `listJobs` and
    `getJobHistory` return `nextCursor` and `hasMore`. `getStatus` nests its
    counters under `stats`. Execution records carry `endedAt` and `output`.
    Job durations (`delayMs`, `timeoutMs`) are converted from nanoseconds.

- **The legacy `/api/v1/seal` endpoints send `Deprecation` as an RFC 9745
  Structured Field Date.** The value changes from the HTTP-date
  `Sun, 01 May 2026 00:00:00 GMT` (an early draft's format) to
  `@1777593600`, the same instant as RFC 9651 Date. A client that parsed the
  old HTTP-date must parse the new form. `Sunset` stays an RFC 8594
  HTTP-date and `Link` still names `/api/v1/barrier` as `successor-version`.

- **The software-factory worker image carries jq (go-quicbaas#1431).** Release
  scripts run in a worker need it, starting with go-enclave's `release.sh`.
  The build asserts `jq --version` as the spawn's uid after the sudo proof, and
  both install proofs (the Dockerfile's sudo proof and the runtime
  `fullControlProbe`) now install Debian's `hello`, a package the image does
  not carry, so they still prove an install happened.

- **`code_challenge_method` is required (go-quicbaas#1435).** Per
  draft-ietf-oauth-v2-1-16 §4.1.1, an authorization request that sends
  `code_challenge` without `code_challenge_method` is now refused with
  `invalid_request` (`iam.ErrPKCEMethodRequired`) instead of defaulting to
  S256. Clients must send `code_challenge_method=S256`; `plain` stays refused.

- **The JavaScript scheduler integration test fails when no server is
  reachable.** `skipIfNoServer` is gone: `beforeAll` throws
  `ServerUnreachableError` naming `QUICBAAS_URL`. The suite now runs in the
  jest `node` environment. Under jsdom the old probe could never succeed
  (`AbortSignal.timeout` is missing), so not a single case ever ran.
- **`make integration-test-sdk-js[-<pkg>]` runs in Docker against a
  standalone server.** It builds the image unless `QUICBAAS_IMAGE` is
  supplied, starts `central` from
  `sdk/javascript/test/integration/docker-compose.yml`, and runs jest in a
  `node:22-bookworm-slim` container with `QUICBAAS_URL=https://central:8080`.
  Nothing runs on the host.
- **The JS integration compose starts a configured server.** `central` runs
  `quicbaasd start` on `sdk/javascript/test/integration/quicbaas.yaml`
  (REST only, scheduler on, anonymous dev posture), mounted read-only. The
  `QUICBAAS_MODE` / `QUICBAAS_BIND` variables configured nothing and are
  gone. The health check uses busybox `wget`, because the runtime image has
  no `curl`. Jest trusts the daemon's CA chain from its data volume.

- **IAM App Update applies every field it carries (go-quicbaas#1466).**
  `AppManager.UpdateAppInTenant` now applies `Scopes`,
  `TokenEndpointAuthMethod` and `MTLSCertThumbprint`; a new thumbprint
  replaces the old pin in the same write, so the old certificate stops
  binding at once, and clearing the pin of a `self_signed_tls_client_auth`
  client is refused. Redirect URIs and grant types are validated as on
  create. Fields `Application` does not store (description, contacts,
  TTLs, JWKS, metadata, enabled, PKCE and the rest) are refused with
  `AppFieldNotStoredError` instead of being silently dropped.

- **App Update carries every field over REST, gRPC and MCP (go-quicbaas#1466).**
  The REST handler and the MCP `quicbaas_iam_app_update` tool decode into
  `service.UpdateAppRequest`, whose `Options()` maps every field to the app
  manager. The gRPC `UpdateAppRequest` gains fields 8–23 (description,
  post-logout redirect URIs, scopes, token endpoint auth method, contacts,
  logo/policy/ToS/JWKS URIs, JWKS, the three token TTLs, metadata, enabled and
  the mTLS certificate thumbprint), and the Go SDK gRPC client sends them. A
  field the app cannot store comes back as invalid input on every transport:
  HTTP 400, gRPC `InvalidArgument`, MCP invalid input.

- **App Update over the embedded transport carries every field (go-quicbaas#1466).**
  The embedded handler decodes the SDK request the way the MCP tool does,
  so scopes, the auth method, a thumbprint re-bind and every other field
  take effect, and a field the app cannot store is refused. An embedded Get
  now returns the app's resource prefix, grant types and scopes.

- **Breaking (Go SDK): `iam.UpdateAppRequest.TokenEndpointAuthMethod` is now
  `*TokenEndpointAuthMethod` (go-quicbaas#1466).** Nil leaves the method
  unchanged; a pointer to `TokenEndpointAuthClientSecretBasic` selects
  `client_secret_basic`, which the zero-valued field could not express.

- **The TypeScript SDK claims a Shamir share in two steps.** `ceremony.claimShare`
  is gone; `claimShareBegin({username})` returns `{nonce_hex, expires_at}` and
  `claimShareComplete({username, nonce_hex, signature})` (base64 signature)
  returns `{share_index, share_json}`. REST calls
  `POST /api/v1/init/officer-share/begin` and `/complete`; MCP calls
  `qrdb_ceremony_begin_claim_share` and `qrdb_ceremony_complete_claim_share`,
  decoding the tool's base64 share. The server binds both calls to the caller's
  mTLS certificate thumbprint. QUIC and gRPC-Web refuse both verbs with their
  typed not-implemented errors. The svelte-security `ClaimShareRequest` is now
  `{username, challenge, signature_b64}`, and the frontend's Claim Share form
  takes a challenge and a signature as the Claim Certificate form does.

- **The full-tier CI legs wait on lint and test (#1517).** `test-full`, `race` and `web` now need `[merge, lint, test]` (`merge` stays for its `base_sha` output) and `docker` needs `[lint, test]`, so a red lint or test skips them instead of spending runner time on a head that cannot merge.

- **Tier 1 host attestation is appraised by the Verifier (go-quicbaas#1346,
  `measured-launch`).** `TPMAttestingRuntime` no longer compares PCRs itself.
  It quotes the registers the named reference values cover, binds the PCR
  read to the signed quote and hands the evidence to the Verifier's
  `AppraiseQuote`. The Verifier checks the AK certificate against the tenant's
  `ak-root`, the quote signature and the PCRs against the signed reference
  values. The operator must store the `ak-root` and `reference-signer`
  endorsements and the reference values before an `attested` launch. Reference
  values for a `measured` launch must include the measurement PCR (16 by
  default), because the comparison is an equal set.
- **`NewTPMAttestingRuntime(base, tpm, appraiser, logger)` takes a
  `HostAppraiser`** (`service.NewHostAppraiser(store)`); a nil appraiser is an
  `InputValidationError`. `HostTPM` gains `IAKCertificate()`, which returns
  the certificate of the key that signs the quote.

- **A `sha1` measurement bank is refused at spec validation (go-quicbaas#1346,
  `measured-launch`).** The Verifier does not parse a SHA-1 PCR selection, so
  a launch measured into that bank could never be appraised.
  `measurement_bank` now accepts `sha256`, `sha384` or `sha512`, and `sha1` is
  an `InputValidationError`.
- **The Verifier computes the reference baseline in the quoted bank's hash.**
  It no longer uses the quote's signing hash, which can differ: a SHA-256 AK
  can sign a quote over the SHA-384 bank.
- **go-xkms `*tpm2.TPM2` is asserted to satisfy `HostTPM` at compile time.**
  Its IAK needs an enrolled certificate in `tpm2.Params.CertStore` before
  `IAKCertificate()` works, because go-xkms provisioning issues none.
- **Host appraisal replays the boot event log over every quoted register except
  the measurement PCR.** A measured launch on a host that supplied its event
  log was refused, because the runtime's extension is never in that log. The
  signed reference values judge the measurement PCR, and log events for it are
  ignored.
- **The runtime quotes only the reference PCRs in its IAK's bank.**
  `HostAppraiser.ReferencePCRs` takes the bank hash and returns the registers
  the signed reference values cover in that bank, not the union of banks.
  Reference values with none in the bank are a `ReferenceBankUncoveredError`
  before any quote. `HostTPM` gains `IAKAttributes`, which go-xkms
  `*tpm2.TPM2` already provides.

- **The TPM simulator tests run in every unit pass (go-quicbaas#1346,
  `measured-launch`).** `tpm_simulator` moved from `TAG_GATE_EXEMPT` into
  `TEST_EXTRA_TAGS`, so `make test`, the per-package targets and the CI unit
  job compile and run the go-xkms quote-to-Verifier proof and the TPM2 seal
  tests. The simulator is C built through cgo; the unit pass needs a C
  compiler. `swtpm` and `pkcs11` stay exempt.

- **No shell-outs from the container runtime** (go-quicbaas#1349). The crun,
  podman and skopeo exec paths are gone, and `RuntimeConfig.OCIRuntime` is
  removed. A test fails if a non-test file in the package imports `os/exec`.
  Builds without linux and cgo return `ErrRuntimeRequiresLinuxCgo`.
- **Container runtime fixes** (go-quicbaas#1349). Exit codes are the
  process's real ones (128 plus the signal for a killed process); Stop and
  Wait no longer poll with sleeps; `ContainerConfig.User` is applied; a
  digest-pinned image must resolve to its pin at pull and at create.

- **A deployed node's runtime binds its advertised host, not a wildcard.**
  `--bind` and a spec's `node_bind` default to the ssh host on port 9091, or
  under `--local` to the host of `raft.raft_address` (a wildcard there fails
  with `RaftAdvertisedHostError`). `--bind 0.0.0.0:9091` is the explicit
  opt-in. See `docs/agent-fleet/cli.md#bind-address`.

### Changed — BREAKING: workflow roles start from a prompts-store charter; `system_prompt` is retired

- **Workflow roles start with a charter from the prompts store; `system_prompt`
  is retired (go-quicbaas#807, pre-release).** The lead, worker and reviewer
  sessions and the `agent` validator's prompt now carry `charter_lead`,
  `charter_worker`, `charter_reviewer` and `charter_validator`, rendered from
  the job's resolved `workflow` prompt set, so a tenant or project overrides
  them with `quicbaas prompts`. A charter that cannot be rendered is a
  `CharterRenderError` (`ErrCharterRender`) and the session is not spawned.
  `system_prompt` is removed from workflow role definitions on every
  transport (proto field 6 is reserved), and the workflow loader refuses a
  file that sets it with a `RetiredFieldError` (`ErrWorkflowRetiredField`).
  Use `agents[].prompt_append` to add to a role's charter.

### Removed

- **`OIDCConfig.SigningKey` and `OIDCConfig.SigningKeyFile`.**
  `SigningKeyManager` is the only OIDC signing source, and `NewOIDCProvider`
  returns `OIDCConfigRequiredError` without one. `JWKSGenerationError` went
  with the single-key JWKS path.

- **`iam.NewTokenService`.** It built a token service with no signing key
  manager, so its tokens carried no `kid` and failed an external relying
  party's JWKS lookup. `NewOIDCProvider` is now the only constructor: every
  token it issues carries a `kid` that `GetJWKS` publishes. See
  `docs/iam/engineering.md#jwt-signing`.

- **`quicbaas_orch_job_budget_utilization` is gone (go-quicbaas#1058).**
  Nothing set the gauge, so it never emitted a value, and its `job_id` label
  gave it unbounded cardinality. The `Metrics.OrchJobBudgetUtilization` field
  and `Metrics.SetOrchJobBudgetUtilization` are removed, as is its row in the
  orchestration metrics table.

- **The JavaScript SDK's `RBACClient` and `db.rbac()` are gone** (pre-v1
  removal, go-quicbaas#1400). They called `/api/v1/rbac/*`, which quicbaasd
  does not serve. Role definitions (`createRole`, `listRoles`, `updateRole`)
  remain on `IAMClient`.

- Scheduler request options the server has no field for:
  - `createJob`: `runAt` (use `executeAt`), `delayMs` (use `delaySeconds`),
    `timeoutMs` (use `timeoutSeconds`), `tags` (use `labels`), `metadata`,
    `retryDelayMs`.
  - `updateJob`: `timeoutMs` (use `timeoutSeconds`), `tags` (use `labels`),
    `metadata`, `retryDelayMs`.
  - `listJobs`: `offset` (use `cursor`), `type`, `tags`.
  - `getJobHistory`: `offset` (use `cursor`), `status`, `startTime`,
    `endTime`.
- Response fields the server never sends: `success` and `message` on delete
  and on job actions, `executionId` on trigger, `totalCount` on history,
  and `completedAt`, `result` and `attemptNumber` on executions.

- **`IAMClient` group methods** (`createGroup`, `getGroup`, `updateGroup`,
  `deleteGroup`, `listGroups`) and the `Group` typedef. The server serves no
  group routes.

- **The never-served Shamir share verbs.** `BarrierShamirListShares`,
  `BarrierShamirDeleteShare`, `BarrierShamirDeleteAllShares` and
  `BarrierShamirVerify` are gone from `quicbaas.barrier.v1`, along with their
  messages, their authz rows and the `shamir-verify` sealed-window verb. The
  TypeScript SDK drops `shamirListShares`, `shamirDeleteShare`,
  `shamirDeleteAllShares` and `shamirVerify` from every transport. No
  transport served them and they back no go-qrdb operation. Barrier share
  management belongs to go-qrdb.
- **The non-REST bootstrap stubs in the TypeScript SDK.** Trust bootstrap is
  a client-side pre-trust fetch served over REST only
  (`POST /api/v1/bootstrap/{auto,dane,noise,spki}`). `bootstrap` is now a
  `RestClient` member, not part of the shared `Client` interface, and the MCP,
  QUIC and grpc-web stub clients are deleted. `createBootstrapClient(config)`
  always builds the REST client and takes no transport argument.

- **`ExpectedPCRs` / `expected_pcrs` is replaced by `ReferenceValues` /
  `reference_values`**, the name of the stored reference values, on
  `ContainerSpec`, the session spec, `AttestContainer` (REST, gRPC, MCP, SDK)
  and `SpawnSession`. There is no fallback. Proto fields
  `AttestContainerRequest` 7 and `SpawnSessionRequest` 25 are reserved.
- **`PCRMismatchError` is removed.** A host the Verifier does not verify
  fails with `HostAppraisalError`. It carries the failed checks and the PCR
  divergences, unwraps to `ErrHostNotVerified`, and also unwraps to
  `ErrPCRMismatch` when a PCR diverged.

### Fixed

- **The data-plane principal's tenant is deleted when the test process ends
  (#164).** `AuthDataPlane` provisions one tenant per cluster for the whole
  test process, so no `t.Cleanup` could delete it and every run left it
  behind. `helpers.ReleaseDataPlaneTenants` now deletes each such tenant as
  the system admin, and the `batch`, `api/rest` and `api/grpc` integration
  packages call it from `TestMain` after `m.Run`, keeping the exit code and
  reporting a failed delete on stderr.

- **The integration suites bind a tenant like a production caller; the soak
  runs again (#164).** The system admin provisions each fixture tenant through
  `POST /api/v1/tenants/{id}/provision` (cert mode) and the tenant's own admin,
  logged in with the signed certificate, creates the data-plane role and user
  and registers the auth suite's OAuth app. The fixtures no longer act for a
  tenant with the system admin's bearer or with no credential, which the
  tenant check refuses. `TestRegisterAppRequiresBoundTenant` keeps both
  refusals covered.
- **A soak keeps its tenant-admin access and leaves no fixture tenants behind
  (#164).** The tenant admin's bearer lives about 15 minutes; the helpers'
  `TenantAdminSession` and the CLI runner now log the admin in again with its
  certificate when the bearer nears expiry. Every tenant a fixture provisions
  is deleted by the system admin when its test ends, and the CLI runner
  provisions only once a command actually runs, so a transport that skips
  the test creates no tenant.

- **Every OIDC token carries a `kid`.** Tokens signed through the removed
  `SigningKey` path had no `kid` header, so a verifier that selects keys from
  the JWKS by `kid` rejected them. See `docs/iam/engineering.md#jwt-signing`.

- **A GDPR export or immediate deletion whose final status write fails is
  marked failed (go-quicbaas#559).** The background worker used to drop the
  error from `GenerateExport` and `ProcessDeletion`, which left the request
  pending or processing with nothing to pick it up again. A request that
  already reached a final status, a cancelled deletion included, keeps it.

- **Tests outside `sdk/go` carry no `//nolint` directives (#559).** Each
  finding is fixed in place: ignored errors from cleanup requests, flag
  setters, gRPC `Serve`, `Close`, `Stop` and directory walks now fail the test,
  type assertions are checked, cleanup response bodies are closed, and
  nil-context guards take a typed nil `context.Context`. Two gRPC shutdown
  tests wait for a READY client connection instead of sleeping, and the audit
  compression test asserts its synchronous result instead of sleep-polling.

- **GitLab approvals count again.** GitLab's approvals answer names who
  approved but not when, so no approval could be bound to a head and every
  merge request waited forever for approvals. An approval is now bound
  through the system note GitLab writes when it is given, to the head that
  was current just before; one that cannot be bound still does not count.
- **Merge-train comments on GitLab reach the merge request.** GitLab numbers
  merge requests apart from issues, so the train's landing, refusal and
  ejection comments, posted through the issue discussion, landed on an
  unrelated issue sharing the number or failed. The forge seam now has
  `CommentOnPullRequest` and `ListPullRequestComments`; GitLab serves them
  from the merge request's notes, and Gitea and GitHub, which share one
  numbering, from the issue discussion as before.
- **GitHub Actions cancel, rerun and logs reach the right job.** The adapter
  sent a check run's id to the Actions job routes, but GitHub does not give
  a job the id of its check run, so those calls hit another job or none. The
  job is now resolved through GitHub's own data — the check run's suite, the
  workflow run that owns it, and the job whose `check_run_url` names the check
  run — and the job routes get the job's own id.
- **Pull-request labels on GitLab reach the merge request.** The park and
  unpark labels on a reviewed pull request and the train's ejection label
  went through the issue label routes, so on GitLab they landed on an
  unrelated issue sharing the number or failed. The forge seam now has
  `AddPullRequestLabels` and `RemovePullRequestLabel`; GitLab edits the merge
  request's labels and reads them back, and Gitea and GitHub use the issue
  labels as before. A pull request now reads back with its labels, so
  unparking removes them in the forge's own spelling.

- **"N online" counts only nodes that are online (go-quicbaas#851).** The
  dashboard's fleet tile counted nodes that were registered but had never
  started, and nodes that had stopped heartbeating. `fleetStore.onlineNodes` now
  counts a node only when it is `running` or `idle` and its `last_seen` is
  within the server's 90-second heartbeat timeout (`DefaultFleetHeartbeatTimeout`).
  A node with no `last_seen` is not counted. The spawn dialog uses the new
  `fleetStore.spawnableNodes`, so it still offers registered nodes.

- **CA issuance fails when the CA bundle cannot be read (go-quicbaas#1308).**
  IssueCertificate, SignCSR, SignCSRPEM (the ACME issue path) and device
  identity issuance discarded the go-xkms CA-bundle read error and returned
  a certificate with an empty chain. They now return a
  `CAServiceAdapterBundleError`, matching `ErrCAServiceAdapterBundle` and
  wrapping the cause, and no certificate.

- **Consensus-arbitration tests no longer time out on runners with busy
  disks (#1340).** The in-process qrdb node from `pkg/testutil/qrdbnode`
  fsynced every proposal into its throwaway temp directory. On a runner
  sharing its disk with other jobs, one fsync could outlast the 5s per-record
  deadline, so `pkg/orchestration`'s concurrent job-status tests failed with
  `propose failed: quicraft: timeout`. The node now boots with
  `WithNoSyncWrites`, which leaves the Raft commit order those tests assert
  unchanged. This applies to every package that uses `qrdbnode.Shared`.

- **A tenant admin can manage its own tenant's agent-account pool.** The
  account writes no longer borrow go-qrdb's cross-tenant `credentials:*`
  family, which no tenant principal could satisfy. They take QuicBaaS's own
  tenant-scoped verbs, held only by the tenant-admin role:
  `agent_accounts:write` (create, update, set-default, revoke),
  `agent_accounts:rotate` (rotate) and `agent_accounts:delete` (delete).
  REST, gRPC and MCP all map to them. Revoke is a write, because it keeps the
  record and its usage history. Operator and User are refused, and a tenant
  admin still cannot write another tenant's pool (go-quicbaas#1355).

- **The fleet enrollment E2E reads the fleet listing the handler answers
  with (go-quicbaas#1355).** The listing helpers decoded an `agents` key that
  `GET /api/v1/fleet` stopped emitting when the endpoint moved to the paged
  `nodes` envelope, so every listing read as empty. The enrollment flow
  failed on its first positive check, and the "not listed under `system`"
  check passed whatever the registry held. Both now read `nodes`.
- **The pooled-account E2E seeds, revokes and rotates accounts the way an
  operator does (go-quicbaas#1355).** It used to call the account service
  with no caller bound, which the service has refused since go-quicbaas#1150.
  It now sends each write as a tenant operator over the production routes,
  behind the same mTLS and RBAC middleware the daemon's reads go through.
  These tests still fail, with a 403: the write routes require go-qrdb's
  `credentials:*` grants, which only a system-tenant principal can hold. The
  service refuses a system caller acting for another tenant, so today no
  principal can write a tenant's pool.

- **`TestRuntimeStats_CPUPercent` no longer races the clock** (#1375). The
  container runtime's `Stats` waits between its two `cpu.stat` samples
  through an unexported seam, `cpuSampleWait`, which the test replaces to
  rewrite `cpu.stat` before the second sample. It now asserts an exact
  percentage, and a new test checks that a ctx cancelled during the window
  returns its error. Production behaviour is unchanged.

- **The Go SDK's RBAC verbs work over REST** (#1400). The REST transport sent
  `CreateRole`, `ListRoles`, `DeleteRole`, `AssignRole` and `RevokeRole` to
  `/api/v1/rbac/*`, which the server does not serve, so every call returned
  404. They now reach the tenant-scoped IAM routes under
  `/api/v1/tenants/{tenant_id}/`. The tenant comes from the request context,
  then from `rest.WithDefaultTenant`. `CreateRole` uses the role name as the
  role ID, and `AssignRole` / `RevokeRole` need the numeric user ID as
  `Username`; a missing tenant or a non-numeric username is `INVALID_INPUT`.
  Known gap: the JavaScript SDK's `RBACClient` (`sdk/javascript/src/clients/rbac.js`)
  still calls `/api/v1/rbac/*` and is unchanged here; moving it onto the
  tenant routes changes its method signatures and waits on an architecture
  decision.

- **Policies with nested ABAC conditions are refused, not stored in part
  (go-quicbaas#1401).** go-qrdb's ABAC engine evaluates flat expressions
  only. The `and`, `or` and `not` sub-conditions of a `when` or `unless`
  entry used to be dropped when a policy was synced to qrdb or simulated,
  so the policy granted more than it said. Create, update and import now
  refuse them on every transport with `ErrConditionNested`
  (`ErrValidation`; `*iam.NestedConditionError` names the field and
  index), and nothing is stored. REST returns 400, gRPC `InvalidArgument`,
  and MCP and embedded return invalid input. The sync and the simulator
  return an error instead of dropping a condition.
- **The embedded transport honours `spec_yaml` and refuses fields it
  cannot translate.** Embedded `CreatePolicy` used to ignore `spec_yaml`,
  structured `Conditions`, rule `Subjects` and `Targets`, and stored a
  broader policy. It now parses `spec_yaml` the way REST and gRPC do. It
  refuses any of those structured fields with `UnsupportedPolicyFieldError`
  (invalid input).
- **The SDK gRPC, Unix and MCP transports refuse structured policy
  fields.** They used to drop `Rules`, `Targets` and `Conditions` and send
  only `spec_yaml`. A create or update that sets any of them now fails
  with invalid input naming the field, before any request is sent.
- **Policy-level `effect: allow` and `enabled: false` are refused.** Stored
  policies are enabled and deny by default; the SDK gRPC, Unix, MCP and
  embedded transports used to drop these values. They now fail with
  invalid input.
- **Policy YAML refuses unknown keys.** A misspelt or unsupported key in
  `spec_yaml` used to be ignored; it now fails with `ErrPolicyInvalid`.
- **The MCP policy tools refuse SDK keys they cannot translate**, and
  create and validate require `spec_yaml` instead of storing a policy with
  no rules.
- **SDK policy updates carry `spec_yaml`.** REST sends it and MCP now
  delivers updates in the shape the server tool reads (they used to fail
  with "policy must be an object"). gRPC and Unix refuse a `spec_yaml`
  update, which the server would ignore.

- **gRPC `ValidatePolicy` decodes with the same strict parser as
  `CreatePolicy` (go-quicbaas#1401).** It used to decode `spec_yaml` with
  a loose YAML unmarshal that dropped unknown keys without a word, so it
  could report a document as valid even though `CreatePolicy` refused it.
  It now uses `iam.ParsePolicyYAML`. A document that the parser refuses
  (an unknown key, `none` next to an expression, a rule-level `subjects`)
  is reported invalid, and the reason names the key.

- **The MCP `quicbaas_iam_policy_validate` tool is registered.** The SDK
  mapped `Policy.Validate` onto it, but the server registry never
  declared it. It is now declared with `tenant_id`, `name` and `policy` in
  its schema, and is default-denied like the other policy tools until
  go-qrdb registers a policy write permission family.

- **The embedded transport serves vector (go-quicbaas#1404).** Twenty
  `quicbaas.Vector` RPCs (namespaces, vectors, search, index and compaction
  admin, stats) now go to the embedded node's `VectorService` and stop
  returning `UnknownMethodError`. Vector ids have to be decimal uint64, and
  metadata filters accept only `eq`. Anything else gets a typed
  `INVALID_INPUT` error. Export and Import are still not served on embedded.

- **The embedded transport serves vector Export and Import (go-quicbaas#1404).**
  `quicbaas.Vector/Export` and `quicbaas.Vector/Import` now work in process.
  The batch codec (JSON batches, optional gzip, CRC32 checksum) moved from
  the gRPC server into `pkg/service` (`ExportVectors`, `ImportVectors`), and
  gRPC and embedded both call it. There is one wire format and it has not
  changed. Import used to skip every vector whenever the lookup returned no
  error. It now skips only vectors that already exist.

- **Policy writes answer with the stored policy (go-quicbaas#1406).**
  - gRPC `IAMService/UpdatePolicy` parses `spec_yaml` and keeps the stored
    spec when it is absent. Before, a metadata-only update failed
    validation and no update could land. A bad `spec_yaml` is
    `InvalidArgument`, and an unknown policy is `NotFound`.
  - gRPC `CreatePolicy` and `UpdatePolicy`, REST `POST /policies/` and
    `PUT /policies/{policy_name}`, and MCP `quicbaas_iam_policy_update` now
    answer with the policy read back from the store, not the request. The
    response carries the stored timestamps and drops anything the store
    did not keep.
  - MCP `quicbaas_iam_policy_update` targets the policy the request's
    `name` names. Before, it updated whichever policy the document named.
    A document that names a different policy is refused with
    `PolicyNameMismatchError`, and nothing is written.

- **`pkg/apimodule` compiles with only the `mcp` tag (go-quicbaas#1412).**
  `SurfaceComposingError` was declared in the `rest`-tagged
  `module_http.go` but also returned by the `mcp`-tagged `module_mcp.go`, so
  an MCP-only build failed with `undefined: SurfaceComposingError`. The type
  now lives in the untagged `pkg/apimodule/errors.go`; its fields, message
  and `ErrUnavailable` classification are unchanged.

- **Object storage put and copy without `target_backend` reach a backend
  (go-quicbaas#1413).** The server built its object store resolver with no
  primary backend, so these requests failed with `ErrBackendNameEmpty`. The new
  `object_storage.primary_backend` setting names the primary. When it is unset
  and exactly one backend is configured (including the automatic in-memory
  `default`), that backend is primary. Startup refuses an unknown name
  (`UnknownPrimaryBackendError`) and several backends without a primary
  (`PrimaryBackendUnresolvedError`, which names them).

- **Embedded-transport errors carry the same SDK code as on the network
  transports.** Every unary and stream handler error now crosses one boundary
  (`classifyServiceError`) that turns a `pkg/errors` (go-qrdb) error into an
  `sdk/go/errors.QBError` with the code a gRPC caller reads, plus the same Op
  and message. `Unwrap` still returns the original error. An SDK error passes
  through unchanged, the transport's own typed errors and context
  cancellation keep their codes, and any other error is `CodeInternal` with
  the original as its cause. Before this fix, `errors.As(err,
  *sdkerrors.QBError)` found nothing on an embedded call, and the caller read
  INTERNAL for a NOT_FOUND (#1414).

- **REST policy create answers 409 for a duplicate name (go-quicbaas#1417).**
  Creating a policy whose name already exists in the tenant returned HTTP 500.
  The REST error mapping now answers `iam.PolicyExistsError`, wrapped or
  not, with 409 Conflict and the `conflict` error body.

- IAM: creating a policy whose name is already taken now answers
  `AlreadyExists` on gRPC and the already-exists tool error on MCP, instead of
  an internal error (#1421).

- **The `test/quicbaas.test.js` suite loads again.** The ClusterDEK client was
  deleted, but `src/quicbaas.js` and `src/index.js` still re-exported
  `NodeDEKSyncStatus`, `ReencryptionState` and `RecoveryMethod`. Exporting an
  undeclared binding is an ES module syntax error, so Babel refused the file
  and Jest reported a parse error. The stale exports, the README entry and
  the test of the removed `clusterDEK()` accessor are gone.
- **`eslint src test` reports no problems.** `eslint --fix` cleared the
  formatting rules; the rest were unused imports and parameters, a useless
  regex escape, a duplicate `onmessage` key in a test double, and calls to
  `fail()`, which Jest's default runner does not define.

- **The JS integration server binds the compose network.**
  `sdk/javascript/test/integration/quicbaas.yaml` sets `server.host: 0.0.0.0`
  so the test-runner container can reach `central:8080`. The default
  `127.0.0.1` accepted loopback only. The bind is for the isolated compose
  network only.

- **Authorization endpoint redirects errors to the client (go-quicbaas#1432).**
  Per draft-ietf-oauth-v2-1-16 §4.1.2.1, once `client_id` and `redirect_uri`
  are validated, `GET /oauth2/authorize` now reports errors as a `302` to the
  redirect URI with `error`, `error_description`, `state` and `iss`, keeping
  the registered URI's query, instead of a JSON `400`. An unknown client or a
  missing or unregistered redirect URI still gets a direct `400` and is never
  redirected; `pkg/iam` marks these with `*iam.AuthorizeDirectError`.
  Successful authorization responses now carry `iss` as well.

- **`WWW-Authenticate: Basic` on 401 `invalid_client` (go-quicbaas#1433).** Per draft-ietf-oauth-v2-1-16 §3.2.4, the token and introspection endpoints add a Basic challenge to their `401 invalid_client` when the client authenticated with HTTP Basic.

- **Omitted `redirect_uri` resolves to the client's only one (go-quicbaas#1439).**
  Per draft-ietf-oauth-v2-1-16 §4.1.1, a missing `redirect_uri` is now
  resolved by the OIDC provider, not refused by the REST handler: when the
  client registered exactly one redirect URI, `GET /oauth2/authorize` uses it
  and stores it with the code. A client with several (or none) still gets a
  direct `400 invalid_request` that is never redirected.
- **Loopback redirect URIs match any port (go-quicbaas#1438).** Per
  draft-ietf-oauth-v2-1-16 §2.3.1 and §8.4.2, a registered
  `http://127.0.0.1` or `http://[::1]` redirect URI matches a request that
  differs only in the port. `localhost` and every other host still match
  exactly.
- **Token endpoint compares `redirect_uri` only when sent (go-quicbaas#1434).**
  Per draft-ietf-oauth-v2-1-16 §4.1.3, an authorization code exchange without
  `redirect_uri` succeeds; one that sends it must equal the value the
  authorize step resolved, or it gets `invalid_grant`.

- **Redirect URIs with a fragment are refused (go-quicbaas#1440).**
  draft-ietf-oauth-v2-1 §2.3 forbids a fragment component in a redirect URI.
  App registration now refuses one with `RedirectURIFragmentError`, and
  RFC 7591 dynamic client registration answers `invalid_redirect_uri`. A
  trailing bare `#` counts as a fragment on both paths.
- **The `crypto:` block link in `docs/kms/engineering.md` carries its anchor
  (go-quicbaas#1258).**

- **The JavaScript SDK's `IAMClient` calls routes the server serves
  (go-quicbaas#1441).** Every method built its path from `/api/v1/iam/tenants/...`,
  which no server route matches. Tenant, user, role, policy, app, session and
  GDPR methods now call `/api/v1/tenants/{tenant_id}/...`, and `getAuditLog`
  calls `/api/v1/iam/audit`. Request bodies now carry the fields the REST
  handlers read, and list methods page with `limit`/`offset`. Signatures that
  changed to take a field the handler requires: `createTenant(tenantId, name,
  options)`, `createUser(tenantId, email, options)`, `createApp(tenantId, name,
  redirectUris, options)`, `createSession(tenantId, userId, tokenHash,
  options)` and `listSessions(tenantId, userId, options)`.

- **`/oauth2/revoke` authenticates the client (go-quicbaas#1447).** The REST
  handler never passed the client credentials to the provider, so every
  revocation answered `400 invalid_client`. The endpoint now reads them as the
  token endpoint does (HTTP Basic, else `client_id`/`client_secret` from the
  form body, never the query string) and answers `401 invalid_client` on a
  failed authentication, with the Basic challenge when Basic was used.
- **A client may revoke only its own tokens (RFC 7009 §2.1).** A token issued
  to another client is refused with `400 unauthorized_client`
  (`iam.ErrRevokeTokenNotOwned`) and stays active. The owner is the `client_id`
  claim of the verified access token, or the client recorded with a refresh
  token.
- **Revocation answers `200` (RFC 7009 §2.2)**, not `204`, including for a
  token that is unknown, expired or already revoked.

- **The embedded transport serves IAM policy Update, Validate and Test
  (#1449).** `quicbaas.IAM.Policy/Update` merges the set fields into the
  stored policy through `PolicyEngine.UpdatePolicy` (`spec_yaml` replaces the
  rules) and refuses fields the engine cannot store with
  `UnsupportedPolicyFieldError`. `Validate` parses the document with Create's
  strict decoder, checks its name and reports failures as `Valid=false` with
  the reasons in `Errors`, as gRPC does. A missing `spec_yaml` is an
  `INVALID_INPUT` error. `Test` evaluates each case against the tenant's
  stored policies, as gRPC does, and reports pass or fail per case.

- **An app update now checks its redirect URIs as registration does
  (go-quicbaas#1440).** `AppManager.UpdateAppInTenant` stored new redirect URIs
  unchecked, so updating an app could store a URI with a fragment, or one with
  a scheme registration refuses. Registration and update now share
  `validateRedirectURIs`, which runs before any field is applied, so a refused
  update returns the registration error and leaves the app unchanged.
- **A refused redirect URI is a request error on every transport
  (go-quicbaas#1463).** Registering or updating an app with a redirect URI that
  `validateRedirectURIs` refuses was answered as a server fault. The refusal is
  now the typed `iam.InvalidRedirectURIError`, carrying the URI and the reason;
  REST (and QUIC) answer it 400, gRPC (and Unix) `codes.InvalidArgument`, and
  MCP the invalid-input class, each naming the reason. A fragment refusal
  still carries `RedirectURIFragmentError` as its cause.

- **The embedded transport serves IAM App `Update` and `RotateSecret`
  (go-quicbaas#1465).** The Go SDK sent both verbs, but the embedded dispatch
  table registered only `Register`, `Get`, `List` and `Delete`. Both now call
  the tenant-scoped `AppManager` methods, with the same tenant targeting as
  the other App verbs.

- **An unsupported grant type is invalid input (go-quicbaas#1466).** App
  create and update now return a coded `INVALID_INPUT` error for a grant
  such as `password`, so REST answers 400 and gRPC `InvalidArgument`
  instead of 500 / `Internal`.

- **Embedded handlers reject a nil request with a typed error** (#1467). A
  handler given a nil request built its `InvalidRequestTypeError` from
  `reflect.TypeOf(req).String()`, which panics on nil. It now names the type
  through the nil-safe `typeNameOf`, so the caller gets the typed error.

- **`make secure-analyzer-self-test` never writes a tracked file.** The
  hardware-unit proof used to plant a memguard import into
  `cmd/quicbaas/piv_local_pkcs11.go` and restore it from a trap, so a SIGKILL
  left the plant in the working tree. Both planted sources now live in a temp
  dir outside the clone and reach `go vet` through `GOFLAGS=-overlay`; a run
  killed at any point leaves `git status` clean (#1471).

- **The SDK can register and update an app with `client_secret_basic`
  (go-quicbaas#1473).** `RegisterAppRequest` and `Application` now always
  serialise `token_endpoint_auth_method`, so `client_secret_basic`, the
  enum's zero value, is no longer dropped from a register body or from a
  decoded app. `UpdateAppRequest.TokenEndpointAuthMethod` is a pointer: an
  update that names `client_secret_basic` moves the app back to it, and an
  update that omits the field leaves the method unchanged.
- **Register stores `token_endpoint_auth_method` on every transport
  (go-quicbaas#1473).** REST, gRPC, Unix, QUIC, MCP and the embedded
  transport now carry the method into the stored app, and Get reads it back.
  Register checks the method with the same validator as update: an
  unsupported method is refused with `ErrInvalidTokenEndpointAuthMethod`
  (400 on REST, `InvalidArgument` on gRPC). When the method is omitted the
  app is stored as `client_secret_basic` (RFC 7591 §2). Register has no
  certificate thumbprint field, so `self_signed_tls_client_auth` is refused
  with `ErrMTLSThumbprintRequired`; register with another method, then
  switch to it through update with the thumbprint.
- **Dynamic client registration stores the method it answers with
  (go-quicbaas#1473).** `POST /oauth2/register` passes `token_endpoint_auth_method` to register and reports the stored method, as RFC 7592 reads do; a method register refuses (including `none` and `private_key_jwt`, which it never supported) is `invalid_client_metadata` (400).

- **A spawned child job no longer goes missing from its parent's status
  (go-quicbaas#1474).** A JobRun status publish that raced `AddChildJob` (or
  `RecordParent`) could store a snapshot built before the change, overwriting
  the republish that carried it, so `Status().ChildJobIDs` lacked the child
  until the next publish. The publish now copies the lineage and stores the
  status under the same lock that the lineage writers hold.

- **KMS verbs on gRPC and REST resolve keys in the caller's tenant (#1476).**
  gRPC `RevokeKey`, `DeleteKey`, `GetKeyMetadata`, `UpdateKeyMetadata` and
  `UpdateKeyStatus`, and REST `UpdateKeyStatus` and `ListKeyVersions`, called
  the key manager with the raw key name and skipped the KMS service's tenant
  scoping. They now go through the KMS service, the same as the other verbs;
  the manager stays only as the fallback when no service is wired. gRPC
  `RevokeKey` now reports the service's `COMPROMISED` status, where the
  manager path reported `DISABLED`.

- **A job's workspace pin and surfaced park no longer go missing from its
  status (go-quicbaas#1477).** A JobRun status publish that raced a workspace
  pin being recorded, or a park being surfaced, could store a snapshot built
  before the change, overwriting the republish that carried it, so `Status()`
  lacked the pin or showed the park unannounced until the next publish. The
  publish now copies the pin and park under the lock the fan-out fix
  (#1474) introduced, and the pin and park writers hold that same lock from
  the change to the republish. The park is no longer read by a publish while
  it is being written. `JobRun.Parked()` now returns a copy taken under that
  lock, so the conclusion no longer reads the park while it is re-parked or
  surfaced.

- **`TestNewModule_RegistersRoleGrants` passes in any test order** (#1491).
  The module's Admin/Owner gap fill is computed by the pure `roleGrantGaps`
  and proved against qrdb's own placements, so a go-xkms module built earlier
  in the process no longer fails it. A new test composes both modules as the
  server does and pins the owner ruling of 2026-10-17: Admin holds `keys:sign`,
  Operator still holds it, and the Security Officer does not. No grant changed.

- **The TypeScript SDK's MCP transport serves barrier and ceremony.**
  `McpBarrierClient` and `McpCeremonyClient` call the server's
  `qrdb_barrier_*` and `qrdb_ceremony_*` MCP tools, with the tool names and
  argument keys of the Go SDK's MCP transport. A tenant `enableEncryption`
  calls `qrdb_tenant_barrier_enable_encryption`. Requests that carry an SO PIN
  refuse a plaintext `http://` endpoint with `SOPINRequiresTLSError`, and a
  tool error reply surfaces as `McpError`. The MCP tools return no share or
  recovery-key material, so `initializeShamir`, `rekey` and
  `generateRecoveryKeys` return empty `shares` / `keys` over MCP.
- `ceremony.claimShare` still throws `McpNotImplementedError`: its tools need
  an officer signature that its request cannot carry.

- **App registration through the IAM service keeps `response_types` and
  `resource_prefix`.** `iamServiceWrapper.RegisterApp` now passes the
  request's `ResponseTypes` and `ResourcePrefix` to the app manager, so the
  stored application carries them instead of the defaults (#1504).

- **The agent-address prober's dial-refusal test no longer races a freed
  port.** `TestAgentAddressProber_RefusesWhatItCannotReach` dialed a closed
  loopback listener's port, which a parallel test could take first. It now
  uses a dialer double that refuses the address, asserts the refusal cause,
  and checks that resolve and parse refusals never dial.

- **App register and update refuse bad metadata as invalid input on every transport.** REST answers 400, gRPC `InvalidArgument` and MCP invalid input for an `iam.AppMetadataError`; a storage failure answers a server error whose message carries no internal detail.

- **Dynamic client update carries `token_endpoint_auth_method`
  (go-quicbaas#1511).** `PUT /oauth2/register/{client_id}` (RFC 7592) now
  applies the requested method and reports the stored one. It is checked by
  the same validator register uses; a method it refuses is
  `invalid_client_metadata` (400) and leaves the client unchanged.
- **Dynamic client register and update answer 500 for server failures
  (go-quicbaas#1511).** Only a metadata refusal, now the typed
  `iam.AppMetadataError`, is `invalid_client_metadata` (400). Any other error,
  such as a storage failure, is `server_error` (500) with a generic
  description that carries no internal detail.

- **App register and update refuse response types the server does not
  serve** (#1512). A `response_types` value outside `response_types_supported`,
  or `code` without the `authorization_code` grant (RFC 7591 §2.1), fails with
  `iam.ErrInvalidResponseType` (invalid input) on every transport, and nothing
  is stored; Dynamic Client Registration answers 400 `invalid_client_metadata`.
  Discovery and validation read one list, `iam.SupportedResponseTypes()`.
  The DCR request check reads that same list; its own copy, which accepted
  `token` and `id_token`, is gone.

- **The HTTP/3 auth-method tests no longer race their fake server** (#1516): the handler and the tests read and write its state only under one lock.

- **A tenant update of DisplayName sets the display name, not the name.**
  Every transport sent `DisplayName` as the tenant's `Name` or dropped it,
  so the update renamed the tenant and a read back still showed the old
  display name. REST, QUIC, gRPC, Unix, MCP and the embedded transport now
  store it in `Settings.DisplayName`, starting from the stored settings so
  no other setting is lost, and the SDK reads `Tenant.DisplayName` back
  from `settings.display_name`. The REST server and the MCP
  `quicbaas_iam_tenant_update` tool accept `display_name`; the gRPC
  `TenantSettings` gains `display_name`, and its scalars are now optional,
  so `mfa_required=false` and `max_users=0` are applied rather than
  ignored.

- **A tenant update that sets Description, Metadata or Status is refused,
  not reported as stored.** None of the three is stored yet: Metadata and
  Description wait on go-qrdb's tenant seam row, and Status on the owner
  queue. `TenantClient.Update` now returns `TenantFieldNotStoredError`
  (matching `ErrTenantFieldNotStored`), naming the fields in the order
  description, metadata, status, before any transport call. The refusal is
  whole: a DisplayName in the same update is not applied either. The
  servers refuse the same fields: REST answers 400, the MCP
  `quicbaas_iam_tenant_update` tool answers invalid input, and the embedded
  handler returns the typed error. The gRPC `UpdateTenantRequest` cannot
  carry the fields, so the SDK gRPC handler, which Unix shares, refuses
  them before any call. A tenant read still returns no Metadata or Status.

- **`TestClusterBuilderDefaults` holds in any environment (go-quicbaas#1520).**
  The test pins the `QUICBAAS_NODE{n}_GRPC` and `QUICBAAS_NODE{n}` variables
  and asserts the `localhost:5005{1,2,3}` defaults; new cases cover the gRPC
  variables and the `QUICBAAS_NODE{n}` fallback.

- **KV List returns one page and honours `PageToken` on every transport**
  (#1534). `List` sorts entities by ID and returns at most `PageSize` of them
  (default 100) with `NextPageToken` and `TotalCount`; the next call resumes
  after the last ID of the previous page. A token that does not parse, or
  that points past the last entity, fails with `service.InvalidPageTokenError`
  (invalid input) instead of restarting at page 1. The service no longer
  streams every page in one call, and the embedded transport no longer joins
  pages; the MCP `list` tool now returns `nextPageToken` and `totalCount`.

- **The embedded transport serves `quicbaas.Ollama` and `quicbaas.Embedding`**
  (#1535). Every Ollama client verb (Embed, EmbedWithModel, EmbedBatch,
  ListModels, GetModelInfo, Health, IsAvailable) and every Embedding client
  verb (GenerateEmbedding, BatchGenerateEmbeddings, ListProviders,
  GetProviderInfo, SetDefaultProvider, GetCacheStats, ClearCache) now reaches
  the service facade in process instead of failing with `UnknownMethodError`.
  When the facade has no provider, the call fails with
  `ServiceNotConfiguredError` naming `Ollama` or `Embedding`.

- **The embedded transport routes Secrets Rotate, UpdateStatus,
  SetRotationPolicy and GetRotationPolicy** (#1540). The SDK secrets client
  sent all four, and the embedded transport answered each with
  `UnknownMethodError`. An unknown secret status is refused as invalid input
  before it reaches the service.
- **Embedded KMS UpdateKeyStatus accepts the request the SDK client sends**
  (#1541). `handleKMSUpdateKeyStatus` took only the service request type, so
  every `kms.Client.UpdateKeyStatus` call (disable, enable) failed with an
  invalid request type. It now converts the client request; an unknown status
  or a negative version is refused as invalid input.

- **The `pkg/server` TPM2 seal simulator tests pass again.** go-xkms parents
  every object its TPM key backend seals or creates under the Platform SRK
  (0x81000002), which `TPM2.Provision` does not create, so
  `NewBackendWithTPM` failed with `TPM_RC_HANDLE`. `tpmsim.Provision` now
  creates a platform-policy-bound Platform SRK, as go-xkms does for a fresh
  simulator. The round trip no longer returns early on that error.
- **`TestBuildTPM2Strategy_FactoryDispatch_Simulator` closes its backend.**
  It held the process-wide simulator open, so the next simulator test blocked
  until the package timeout.

### Security

- **A webhook secret GitLab echoes back is redacted.** When GitLab refuses a
  webhook write and quotes the request in its answer, the secret that
  request carried is scrubbed before the refusal reaches an error or a log.

- **The spend report takes its own permission, `spend_report:read`
  (go-quicbaas#885).** `GET /api/v1/orchestrator/cost`, gRPC/Unix
  `OrchestratorService/GetSpendReport` and MCP `quicbaas_orchestrator_cost`
  were gated on `orchestrator:status`, the verb for reading one session's
  status, so a role holding only that read the tenant's whole attribution
  tree and its pooled-account roster. They now require `spend_report:read`,
  registered tenant-scoped and granted to Admin and Operator, the holders of
  the account roster read `agent_accounts:list`. A custom role that holds
  `orchestrator:status` and should keep the report needs `spend_report:read`
  added.

- **Barrier seal verifies the Security Officer PIN when a PIN backend is
  configured.** `BarrierService.BarrierSeal` takes a `BarrierSealRequest` and
  refuses a missing or wrong SO PIN with a forbidden `QBError` (`403` on REST,
  `PermissionDenied` on gRPC); the barrier is left unchanged. With no PIN
  backend, seal behaves as before. REST (`so_pin` body), gRPC/Unix
  (`BarrierSealRequest.so_pin`) and MCP (`so_pin` argument) carry it; the
  Go SDK MCP transport sends a `WithSOPIN`-bound PIN over TLS only.
  `quicbaas barrier seal` reads it from `--so-pin-stdin` or
  `QUICBAAS_BARRIER_SO_PIN` (`--so-pin` stays accepted), and the TypeScript
  `barrier.seal({ so_pin })` sends it on REST and MCP. See
  `docs/barrier/api.md`.
- **The TypeScript SDK refuses to send an SO PIN over a non-`https://`
  endpoint.** `barrier.seal({ so_pin })` on REST and MCP throws
  `SOPINRequiresTLSError` before any request, loopback included, as the Go
  SDK does; a seal without a PIN still works over `http://`.

- **The Go SDK's gRPC and Unix seal route verifies the SO PIN too.**
  `/qrdb.v1.QRDBService/BarrierSeal` is now guarded by
  `UnaryBarrierSealSOPINInterceptor`, which reads `x-qrdb-so-pin` (else
  `so_pin`) and refuses a missing or wrong PIN with `PermissionDenied` through
  the same verifier REST and MCP use. See `docs/barrier/api.md`.
- **No QUIC route seals the barrier without the SO PIN.** quicbaasd serves
  QUIC as REST over HTTP/3 only (the facade gates seal); the embedded node
  never starts go-qrdb's native QUIC server, and a test now pins that.

- **Token-endpoint parameters come only from the form body (#1437).** The
  token, revocation, introspection and mTLS token endpoints read every OAuth
  parameter from the POST body; a `client_secret`, `grant_type` or any other
  parameter in the URL query is ignored (draft-ietf-oauth-v2-1-16 §3.2).
- **A narrowed refresh keeps the refresh token's full scope (#1436).** A
  `refresh_token` grant that asks for a subset of the original grant issues
  that subset as the access token's scope, while the rotated refresh token
  keeps the presented token's full scope, so a later refresh can ask for the
  dropped scopes again (-16 §4.3.3).

- **Token revocation acts only on a verified JWT (#1448).**
  `TokenService.RevokeToken` used to read a JWT's `jti` and `tenant_id`
  without checking its signature, so an unsigned or foreign-signed token could
  revoke any token by `jti` in any tenant. It now revokes by `jti`, and takes
  the tenant from `tenant_id`, only after the provider's verified parse
  (`parseVerifiedAccessTokenClaims`, the one `Introspect` uses) accepts the
  token. A token that fails verification, including an expired one, is not
  revoked by `jti`; a stored refresh token is still revoked by its value.
- **Logout with an expired or forged bearer now fails.**
  `RevokeSessionToken` returns an error for a token that does not verify, so
  `Logout` reports it as unauthorized instead of succeeding.

- **App Update scopes pass the grantor gate (go-quicbaas#1466).** App Update
  accepts permission scopes only when the caller holds every scope it
  submits, including scopes the app already has, as resolved from the
  caller's qrdb effective permissions in the app's tenant. Otherwise the
  update is refused (HTTP 403, gRPC `PermissionDenied`, MCP permission
  denied) and the app is unchanged. An unresolvable caller is refused the
  same way; an update without scopes is unaffected.

- **Every KMS verb carries the caller's tenant scope (#1476).**
  `GetKey`, `RotateKey` and `DeleteKey` scoped their key id to the caller's
  tenant, but the other verbs that address a key, policy, rotation policy,
  metadata, version or DEK used the raw id. One tenant could therefore read
  another tenant's public key (`GetPublicKey`), revoke its key, read or
  overwrite its metadata and policies, or use its DEKs. These
  verbs now refuse a context that has no tenant, and resolve every id inside
  the caller's tenant, so another tenant's id is not found. Key policies,
  rotation policies and version status are stored under the tenant-scoped id.
  The default key and the default DEK are kept per tenant.
- **`RotateKey` and `RevokeKey` report an absent key as not-found** (HTTP
  404) instead of an internal error, matching `GetKey` and `DeleteKey`.

- **KMS export, unwrap, re-encryption and gRPC key names are tenant scoped (go-quicbaas#1476).**
  ExportKey and UnwrapKey resolve the key and the wrapping key under the
  caller's tenant and bind the wrapped blob to the tenant-scoped key id, so
  another tenant's key is not found and a blob exported by one tenant does not
  unwrap for another. StartReencryption covers only the caller's tenant's keys,
  and GetReencryptionProgress and CancelReencryption return not-found to any
  other tenant. The gRPC KMS server no longer keeps a global key-name registry:
  key names are unique within a tenant, checked in the service layer. DeleteKey
  releases the name only in the caller's tenant.

- **Crypto service key lookups are tenant scoped (go-quicbaas#1476).**
  Encrypt, Decrypt, Rewrap, EncryptBatch, DecryptBatch, GenerateDataKey,
  GenerateWrappedDataKey, Sign, Verify, GenerateHMAC and VerifyHMAC resolve the
  key id under the caller's tenant, as the KMS verbs do. Another tenant's key
  is not found, and a request whose context carries no tenant is refused.
  Per-key policy checks and AEAD safety tracking use the tenant-scoped id.

- **Six crypto verbs gate on per-key authorization (go-quicbaas#1480).**
  Rewrap, EncryptBatch, DecryptBatch, GenerateWrappedDataKey, GenerateHMAC and
  VerifyHMAC scoped the key to the caller's tenant but skipped the per-key
  policy check that Encrypt and Decrypt make. A principal the key policy denies
  could therefore still use the key through these verbs. Each now checks the
  key policy before it records key usage or calls the crypto manager, and a
  denial returns forbidden and is counted and audited as Encrypt's is. Rewrap
  and EncryptBatch check the `encrypt` operation, DecryptBatch `decrypt`,
  GenerateWrappedDataKey `generate_data_key`, GenerateHMAC `sign` and
  VerifyHMAC `verify`.

- **HMAC verbs check the MAC operations; Rewrap checks decrypt and encrypt
  (go-quicbaas#1488).** A MAC key is not a signing key: GenerateHMAC now asks
  the key policy for `generate_mac` and VerifyHMAC for `verify_mac`, instead of
  `sign` and `verify`, so a key granted only signing operations can no longer
  produce or check MACs. Rewrap decrypts under the source key version and
  encrypts under the destination, so it now needs both `decrypt` and `encrypt`
  on the key; it checked `encrypt` only. A denial on either check returns
  forbidden before any key usage is recorded or the crypto manager is called.

- **The merge-result test image is built with `--pull --no-cache`.** Its
  `apk upgrade` layer was reused from the runner's cache, so the Trivy gate
  failed on CVE-2026-77214 (libexpat 2.8.5-r0) after Alpine had shipped the
  fix (2.9.0-r0). Every build now upgrades against the current Alpine index,
  as the integration compose build already does (#1501).

## [0.15.0-alpha] - 2026-10-15

### Added

- **Five more Go SDK orchestrator verbs now work over MCP (go-quicbaas#124).**
  `GetTask`, `ClaimTask`, `CompleteTask`, `SubmitTaskArtifacts` and
  `SpawnChildJob` had no MCP tool. The server now registers
  `quicbaas_orchestrator_task_get`, `quicbaas_orchestrator_task_claim`,
  `quicbaas_orchestrator_task_complete`, `quicbaas_task_submit_artifacts` and
  `quicbaas_orchestrator_spawn_child_job`. Each one requires the permission
  that the gRPC method already requires. The SDK's MCP transport calls them by
  name and decodes their results into the SDK responses. Inline artifact
  `content` is base64, as it is on REST.

- **The Go SDK's workflow CRUD verbs now work over MCP (go-quicbaas#124).**
  `CreateWorkflow`, `GetWorkflow`, `UpdateWorkflow` and `DeleteWorkflow` had
  no MCP tool. The server now registers `quicbaas_orchestrator_create_workflow`,
  `quicbaas_orchestrator_get_workflow`, `quicbaas_orchestrator_update_workflow`
  and `quicbaas_orchestrator_delete_workflow`. Get requires
  `orchestrator:workflow_read`; the other three require
  `orchestrator:workflow_write`, as the REST routes do. The tools return the
  definition as `workflow`, the same shape as REST, and the SDK's MCP
  transport decodes it into a `WorkflowDefinition`.

- **The Go SDK's `GetFleetNode` and `ListBackendModels` now work over MCP
  (go-quicbaas#124).** `GetFleetNode` takes the same arguments as the existing
  `quicbaas_fleet_status` tool, so the SDK's MCP transport now calls that tool
  and reads the `node` field of its result. `ListBackendModels` had no tool.
  The server now registers `quicbaas_orchestrator_list_backend_models`
  (`backend_name`, optional `node_id` and `tenant_id`), which requires
  `orchestrator:backend_list` as the REST route does and returns the same
  `backend` / `models` / `count` shape.

- **The Go SDK's `ListBackendModels` now works over gRPC, QUIC and Unix
  (go-quicbaas#124).** `OrchestratorService` gains a `ListBackendModels` RPC.
  It requires `orchestrator:backend_list`, as the REST route
  `GET /api/v1/fleet/{nodeID}/backends/{backendName}/models` does, and is
  served by the same service call. An unknown backend returns `NotFound`, and
  a missing name returns `InvalidArgument`. The SDK's gRPC
  transport, and the Unix transport built on it, now route the verb. QUIC
  already reached it through the REST route, and now has a test that proves it.

- **The Go SDK's workflow CRUD verbs now work on every transport
  (go-quicbaas#124).** `CreateWorkflow`, `GetWorkflow`, `UpdateWorkflow` and
  `DeleteWorkflow` used to be served only over MCP. The REST and QUIC
  transports now map them onto the existing `/api/v1/orchestrator/workflows`
  routes. `OrchestratorService` gains the four RPCs, and the gRPC and Unix
  transports call them. The embedded transport calls the agent service
  directly. Permissions match REST: `orchestrator:workflow_read` for Get and
  `orchestrator:workflow_write` for the rest.

- **Every address key is settable by file, env and flag (go-quicbaas#185).**
  `quicbaasd start`, `node` and `cluster` take `--host`,
  `--raft-enrollment-acme-challenge-port`,
  `--raft-enrollment-advertise-noise-port`, `--rag-embedding-api-url`,
  `--cache-l2-redis-addr` and `--discovery-multicast-group`. The matching
  `QUICBAAS_*` environment names (the config key with `.` as `_`) now apply
  on both the daemon and the `pkg/config` loader. Precedence is flag > env >
  file > defaults.

- **The SDK scheduler job types carry what the scheduler service returns
  (go-quicbaas#185).** `JobInfo` gains `Handler`, `Priority` and
  `LastError`. `CreateJobRequest` gains `Priority`. `ListJobsOptions` gains
  a `Handler` filter and a `Cursor`, and `ListJobsResponse` gains
  `NextCursor`. `TriggerJobResponse` gains `Status`, and the pause, resume
  and cancel responses gain `OldStatus` and `NewStatus`. The new
  `DeleteJobWithOptions` sends `Force` and returns the job ID, `Deleted` and
  the deletion time. Every transport fills these fields: REST, gRPC, QUIC,
  MCP, Unix and embedded. A parity test checks each one against the real
  server stack.

- **The SDK serves messaging on every transport (go-quicbaas#185).**
  `Async().Messaging()` previously reached the server only over REST and MCP.
  The gRPC transport (and Unix, which delegates to it) now maps every
  `quicbaas.Messaging/*` method onto `MessagingService`, and the embedded
  transport registers all twelve methods against `svc.Messaging()`, mapping
  messaging errors to SDK codes (NotFound, AlreadyExists, InvalidInput,
  Unavailable, ResourceExhausted). QUIC carries the REST routes over HTTP/3.
  Each transport has a round-trip test and a test that fails when a
  `messaging.Client` method is missing from its table. The matrix is in
  `docs/messaging/api.md`.

- **`messaging.Client.WatchChannel` is served on every transport
  (go-quicbaas#185).** REST serves it at `POST /api/v1/messaging/watch` and MCP
  as `quicbaas_msg_watch_channel`, both with permission `messaging:watch`. The
  SDK REST, QUIC and MCP transports map `WatchChannel` onto them, so it no
  longer fails outside gRPC, Unix and embedded. gRPC, REST and MCP share one
  request mapping, so they validate and build subscribe options the same way. An
  empty key prefix is refused with `InvalidInput`.

- **OIDC/OAuth2 interop leg (go-quicbaas#203).** A unit-tier test serves the IAM REST routes on a loopback listener and drives them with `golang.org/x/oauth2` and `lestrrat-go/jwx/v2`. It covers the discovery baseline, PKCE S256 code exchange, ID-token verification against the served JWKS, client credentials and RFC 7662 introspection. It also checks that a wrong PKCE verifier and a token signed by a foreign key are both refused. `lestrrat-go/jwx/v2` is now a direct dependency.

- **The sdlc turn record says which tool calls failed (go-quicbaas#234).**
  `AgentTurn` now has `tool_failures`, the count of `tool_result` blocks the
  backend marked as errors. It also has `failed_tools`, the names of those
  calls, matched to their `tool_use` blocks by tool-use id (`unknown` when the
  turn has no matching call) and capped at eight. `failed_tools_cut` counts
  the names the cap dropped. These fields are read only from blocks, never from
  the reply text, so a reply that says a tool failed records no failure. A turn
  with no `tool_result` block has no `tool_failures` field. The
  `sdlc:agent_turn` event header shows the same fields.

- **Host workers get a generated shell allowlist (go-quicbaas#250).** A new
  `orchestration.agent_shell_allow` list of command prefixes (default empty)
  is rendered at boot, with every `orchestration.verification_commands` entry
  as an exact rule, into `<orchestration.agent_config_dir>/settings.json` as
  Claude Code permission rules, so a worker spawned on the daemon host in
  `acceptEdits` mode can run `go`, `gofmt` or `make` instead of parking as
  needs_info. The file is generated: one that differs is overwritten
  atomically (`0600`) with a WARN naming the key, a write failure fails boot,
  and an empty or multi-line entry is refused at config load. Unset
  `agent_config_dir` writes nothing; container workers are unchanged.

- **Sysadmin tenant provisioning (go-quicbaas#358).** `POST
  /api/v1/tenants/{tenant_id}/provision` creates a tenant and its first admin
  in one call. It is the onboarding path when public registration is off.
  The admin enrolls by CSR (`cert`, the default) or by a one-time invite token
  (`invite`). The call is served over REST, QUIC, gRPC, Unix, MCP
  (`quicbaas_iam_tenant_provision`) and the embedded transport, and is
  reachable from the SDK as `iam.TenantClient.Provision`. It requires
  `tenants:create`. Released in the next tag.

- **Startup warning when self-service registration is on
  (go-quicbaas#358).** With `iam.self_service_registration.enabled: true`,
  the server logs one warning that names the flag, reports
  `require_admin_approval`, and states that anyone can create a tenant and
  become its Admin.

- **`Security().Auth().UserByCertificate` and `UserByCertThumbprint` are
  proven on every transport (go-quicbaas#376).** One case table (found,
  unbound, another tenant's user, caller with no tenant) runs on the
  embedded, gRPC and Unix transports in the unit tier, and on REST, gRPC,
  QUIC, Unix and MCP against a live daemon in the integration tier. An
  unbound certificate or another tenant's user is the typed `NotFound` on
  each.

- **FIDO2 `BeginAddCredential` adds a passkey to the caller's own account.**
  It takes no request: the owner is the authenticated caller, looked up in its
  own tenant's user store by username for mTLS and by the verified `uid`
  claim for a quicbaas-issued bearer token. A token's `sub` (the login's email
  or username) never names an account by ID, so an all-digit username cannot
  reach the account whose ID it spells. A caller with no account in its tenant
  is refused. Served on REST
  (`POST /api/v1/xkms/fido2/credentials/begin`), gRPC, MCP, QUIC, Unix and
  embedded, and used by `AdminFactors().Enroll` for fido2 factors
  (go-quicbaas#378).

- **`AdminFactors().Enroll` enrolls piv on the caller's own card slot.** The
  request's `PIVGenerator` holds the slot key and `PIVCertStore` the slot's
  certificate; `Enroll` never generates a key of its own, and a piv plan
  missing either is refused before any state changes
  (`AdminFactorUnavailableError`). The CSR is built with go-xkms
  `CreateCSRWithKey`, and the issued certificate is installed in the slot
  before the factor is persisted, so the card presents the certificate the
  factor is bound to (go-quicbaas#378).

- **`AdminFactors().Enroll` binds the request's `TenantID` for every factor.**
  PIV certificate issuance and the piv factor write act in the requested
  tenant even from an unbound context, as the passkey ceremony does; a context
  already bound to a different tenant is refused with a conflict before
  anything is issued or stored (go-quicbaas#378).

- **Token introspection reports attestation (go-quicbaas#393).** For an active
  access token that carries attestation, `POST /oauth2/introspect` now returns
  `attest_level` and `attest_aaguid`, the same values the JWT carries. An
  introspecting resource server can now enforce a hardware-only policy, as a
  JWT-parsing one already could. Both fields are omitted for an unattested
  token, and an inactive token still returns only `{"active":false}`. The Go
  SDK's `service.TokenIntrospection` has the matching `AttestLevel` and
  `AttestAAGUID` fields. Userinfo does not report attestation.

- **Token introspection on every transport (go-quicbaas#393).**
  `Security().Auth().IntrospectToken` now works over REST, QUIC, gRPC, the
  Unix socket, MCP and the embedded transport. Every transport returns the
  same `service.TokenIntrospection`, including `AttestLevel` and
  `AttestAAGUID`. An inactive token returns only `Active=false`, and a missing
  token is an invalid-input error. gRPC gains the `IntrospectToken` RPC and
  MCP the `quicbaas_introspecttoken` tool; both need an authenticated caller
  with `user_authfactors:login`. REST and QUIC call `POST /oauth2/introspect`,
  which still requires mTLS or client credentials.

- **`make changelog VERSION=vX.Y.Z` assembles the release notes before tagging
  (go-quicbaas#474).** It folds every `changelog.d/*.md` fragment into a new
  `## [X.Y.Z] - <date>` section of `CHANGELOG.md`, grouped under the Keep a
  Changelog headings in their standard order (a `### Changed — BREAKING: …`
  heading follows the plain `### Changed`), carries any text left under
  `## [Unreleased]`, and empties `changelog.d` except its `.gitkeep`. A missing
  or non-SemVer version, a version that already has a section, or a malformed
  fragment is refused with the reason, and nothing is changed. The step is
  committed before the tag; `release.yml` does not run it.

- **Go SDK re-exports for config validation and trust bootstrap
  (go-quicbaas#496, #519, #382, #440).** A consumer that may import only
  `go-quicbaas/sdk/go` now reaches these upstream primitives as pure aliases,
  instead of keeping a copy that drifts:
  - `quicbaas.ParseAdminFactors`, `AdminEnrollmentPlan`, `AdminFactor` and
    `UnsupportedAdminFactorError` (go-qrdb), to validate
    `auth.admin_factors` at config load.
  - `sdk/go/xkms/ssh/knownhosts.ValidateFingerprint` and
    `InvalidFingerprintError` (go-xkms), the OpenSSH `SHA256:` fingerprint
    check.
  - `sdk/go/xkms/trust/fetcher.DefaultBundlePath` (`/v1/ca/bootstrap`) and
    `DefaultTimeout` (go-xkms), the CA-bundle fetcher defaults.

- **`sdk/go/xkms/acme/http01` re-exports the go-xkms client-side ACME
  http-01 challenge responder (go-quicbaas#560).** An SDK-only consumer can
  now answer an http-01 challenge: `NewResponder`, `Responder`,
  `ResponderConfig`, and the typed errors `ResponderConfigError`,
  `ResponderBindError` and `ResponderShutdownError`.
- **`sdk/go/xkms/ssh/knownhosts` re-exports the OpenSSH fingerprint validator
  (go-quicbaas#382).** `ValidateFingerprint` checks an operator-supplied
  `SHA256:<base64>` host-key fingerprint and returns
  `*InvalidFingerprintError` when it is malformed.

- **Every fleet node record carries `backends` on every transport
  (go-quicbaas#700).** It lists the primary backend first, then each
  capability, each name once, and is `[]`, never `null`. One renderer,
  `FleetNode.ServedBackends`, serves REST, QUIC, gRPC (`FleetNode.backends`,
  field 16), Unix, MCP, the embedded transport and both SDKs. The Go SDK's
  `ListFleetNodes` now reaches the MCP `quicbaas_fleet_list` tool.
- **The tasks listing can ask which task holds a source reservation
  (go-quicbaas#730).** The `source_kind` + `source_ref` filter is answered from the
  reservation index, on REST, QUIC, gRPC, Unix, embedded and both SDKs.
- **A prompt response carries a per-turn tool census beside `Usage`
  (go-quicbaas#799).** `PromptResponse.ToolUse` counts the tool calls the turn
  made, by tool name.

- **Fleet nodes report host metrics on every heartbeat, and the control plane
  judges fleet health from them (go-quicbaas#760, slice A).** The daemon
  samples CPU utilisation, load averages, memory and work-directory disk. Each
  value carries its provenance (`measured` or `derived`), and a value it could
  not read is sent as unread, never as zero. `FleetHealthJudge` in
  `pkg/orchestration` is fail-safe: a node with no sample, an unread reading it
  needs, an invalid sample, or a sample older than the fleet heartbeat timeout
  is unhealthy. A sample is aged by both the control plane's clock and the
  node's clock, and the older of the two ages counts. Admission does not
  consult health yet. See `docs/agent-fleet/user.md`.

- **Placement admits a spawn through fleet health and measured capacity
  (go-quicbaas#760, slice B).** A node that is unhealthy, unmeasured or
  stale is not placed on. A node never takes more jobs than its declared
  `max_concurrent_jobs`, however idle its sample looks. A node with no
  measured room for another job is passed over, counting the spawns placed
  since its last sample. What a job costs is recalibrated from the fleet's
  own samples once at least 4 jobs are measured. The embedded node is
  measured by the control plane's host. A refusal is
  `FleetCapacityRefusedError`, naming each node and why; REST answers 503 and
  gRPC `ResourceExhausted`, and the spawn never falls through to a local
  backend. See `docs/agent-fleet/user.md`.

- **Discard removes concluded attempt workspaces (go-quicbaas#777).** The
  discard stage removes earlier attempts' workspaces, and this attempt's when
  the task completed; a parked attempt keeps its checkout. Removal runs on the
  host holding the workspace (locally, or through the fleet node's new
  `RemoveWorkspace` RPC), refuses links, non-directories and a workspace held
  by a live session, and logs a failure as `WorkspaceRemovalError`. The fleet
  daemon sweeps at start-up and every 15 minutes.
- **Fleet nodes advertise a reachable address (go-quicbaas#795).**
  `quicbaas fleet serve --advertise <host:port>` (also `advertise_addr` in
  config and `QUICBAAS_ADVERTISE_ADDR`) names the address the control plane
  dials. The node binds before it enrolls, and registration refuses an
  address that does not resolve or accept a connection with
  `422 agent_address_unreachable`. Fleet node records carry
  `advertised_address` and `reachability`. A model listing that cannot reach
  the node's daemon answers 503 (502 when the daemon fails) naming the daemon
  address, and the web Inference page shows that message and opens on a
  backend whose models list.

- **Prompts are tenant-scoped, versioned records (go-quicbaas#804).**
  `pkg/orchestration/prompts` gains a `Store` over each tenant's qrdb store
  (compare-and-swap writes, inline history bounded at 20 revisions, rollback
  and reset as new revisions, write audit with identifiers only), a
  `Resolver` that answers project → tenant → system → embedded while skipping
  unedited `follow_parent` copies, and a `Seeder`. Boot reconciles the system
  set onto the build's embedded defaults and seeds any tenant's missing
  prompts without touching an edit; creating a tenant copies the system set
  and removes the copy if creation rolls back. Each job resolves its set once
  at launch, refuses to launch when that fails, and records the versions it
  ran with in `JobStatus.Prompts` and a `prompts:resolved` audit event; the
  SDLC issue source resolves once per poll. The `prompts:read`,
  `prompts:write` and `prompts:history` permissions are registered for
  `admin` and `operator` (history also `auditor`). Transports, the GUI and
  the per-role charters follow in #805 to #807.

- **quicbaas's API module is reachable over go-qrdb's QUIC transport
  (go-quicbaas#819).** `Module.RegisterQUIC` registers the `RegisterGRPC`
  services, so every unary method that declares a `(qrdb.v1.permission)`
  projects onto QUIC under the permission gRPC already enforces, with the same
  late-bound Unavailable answer before the facade is composed. Public login and
  health methods (QUIC has no unauthenticated path) and streaming methods stay
  off QUIC. The per-service table is in `docs/composition/architecture.md`.

- **`keep` on the spawn request (go-quicbaas#843).** `SpawnSessionRequest`
  takes an optional `keep` (proto field 35, JSON `keep`). It is persisted on
  the session record and keeps a session bound to no job past the idle
  bound. It changes nothing for a session bound to a job. The field is
  carried by REST, gRPC, QUIC, Unix, the embedded transport and the MCP spawn
  tool, and is exposed by the Go and TypeScript SDKs and by
  `quicbaas orchestrator spawn --keep`. Sessions spawned from Signal chat are
  kept.

- **`quicbaas-git-sign`, git's `gpg.ssh.program` over MCP
  (go-quicbaas#903).** The new helper (`make build-git-sign`) signs commits
  with the session's key held in quicbaas. It reaches the key through the
  session's own MCP client certificate (`quicbaas_ssh_key_export` and
  `quicbaas_ssh_key_sign`), so it never holds private key material. It builds
  and armors the SSHSIG itself, and verifies the signature locally before
  writing it. It accepts only `-Y sign -n git -f <key>`; any other invocation
  is a typed `ErrInvalidInvocation` and writes no signature. A signing
  session that carries a helper (`sdlc.SigningHelper`) has
  `gpg.ssh.program` set on the commit and the train merge, and only those
  commands receive the helper's environment. The agent socket is unchanged.
- **Every SSH signature is audited.** `SignDigest` records an `ssh.key.sign`
  event on every transport, for success and failure alike. The event names
  the calling principal, its tenant and the key.
- An agent session's floor does not include `keys:get` or `keys:sign`, so
  until signing sessions are granted those permissions the helper is refused
  with `*rbac.PermissionDeniedError`.

- **`quicbaasd` installs a process-wide locked-memory budget at startup
  (go-quicbaas#1010).** New setting `server.secure_memory_budget_mib`
  (`QUICBAAS_SERVER_SECURE_MEMORY_BUDGET_MIB`): `0`, the default, derives the
  budget from the host (64 MiB, or `RLIMIT_MEMLOCK` less 2 MiB of headroom when
  that is smaller); a positive value is used as given. The daemon, and
  `quicbaasd init`, refuse to start with a typed `SecureMemoryBudgetError` when
  the budget is negative, exceeds `RLIMIT_MEMLOCK`, or cannot be derived.

- **A project can be bound paused (go-quicbaas#1041).** `quicbaas sdlc bind
  --paused` binds a project without switching its autonomy on, so it can be
  staged and switched on later with `quicbaas project update --autonomous`.
  A paused bind never switches autonomy off, and the flag is not stored on
  the binding. It is REST `?paused=true` (a value that is not a boolean is a
  `400`), gRPC `BindProjectRequest.paused`, the MCP `sdlc_bind` argument
  `paused`, and `BindRequest.Paused` / `bind(..., paused?)` in the Go and
  TypeScript SDKs.

- **A repository can be onboarded like an existing project (go-quicbaas#1041).**
  `quicbaas sdlc project onboard --repo <repo> --like <project>
  [--max-concurrency N] [--paused]` creates the repository's project from the
  template's (signing key `agent-<repo>-signing`, scope `service`), creates
  its webhook secret, binds it with the template's binding retargeted at the
  repository, provisions its webhook and labels, and checks its signing key,
  forge token, branch protection and workflows. Every step checks before it
  acts and is reported `created`, `unchanged` or `finding`, so a rerun after a
  repair picks up where the last run stopped; a missing forge token or SSH key
  is a finding, never imported. The command exits non-zero while any step is
  a finding. It is REST `POST /api/v1/sdlc/repos/{repo}/onboarding`, gRPC
  `SDLCService.OnboardRepo`, the MCP tool `sdlc_project_onboard` (all
  `sdlc:bind`), and `client.SDLC().OnboardRepo` in the Go SDK on every
  transport.

- **Onboarding can gate autonomy on a green preflight (go-quicbaas#1041).**
  `quicbaas sdlc project onboard --preflight` binds the project paused, then
  runs the binding's verification commands once as a `preflight` job: on the
  default branch, in the worker image, through the `container_command` guard,
  with no agent turn and nothing run on the daemon. Autonomy switches on only
  when every command passes; otherwise the `preflight` step is a finding
  naming each failing command and its failing lines, or the command the
  guard refused. With `--paused` a green preflight leaves autonomy off. A
  rerun on an autonomous project runs nothing. It is the `preflight` field
  on REST, gRPC (`OnboardRepoRequest.preflight`), MCP
  (`sdlc_project_onboard`) and `RepoOnboardRequest.Preflight` in the Go SDK
  on every transport.

- **The Software Factory worker image builds through the fleet's dev caches
  (go-quicbaas#1159).** `make build-worker-image` passes `DEVCACHE_GOPROXY`
  and `DEVCACHE_NPM_REGISTRY` through by name, from the caller's environment
  or command line, to new `ARG`s the Dockerfile declares but never defaults
  or `ENV`s; unset, or with a cache unreachable, the build is byte-for-byte
  what it always was. The toolchain stage's `go install` / `go get` / `go
  build` feed `DEVCACHE_GOPROXY` through Go's `|` fallback chain; the
  agent-CLI `npm install -g` evaluates `devcache-env` first. The image now
  carries `devcache-env` itself at
  `/usr/local/bin/devcache-env`, embedded byte-for-byte from dev-cache
  v0.1.0 via a BuildKit heredoc and checked against its pinned SHA-256 at
  build time, so the Dockerfile keeps building from the empty context the
  daemon's worker-image refresh depends on.

- **`sdk/go/tenantctx` re-exports `pkg/tenantctx` (go-quicbaas#1171).** A
  host that may import only the SDK binds and reads the request tenant as the
  server does: `WithTenant`, `FromContext` and `Target`. A context with no
  tenant, or a request naming another tenant, is still refused with
  `ErrForbidden`.
- **`sdk/go/xkms` re-exports `TPMPolicyPlatform` (go-quicbaas#1171)**, the
  name of the built-in TPM policy every scope has.
- **`sdk/go/xkms/acme` re-exports `ACMETPMModule` and `ACMEXKMSTPMAdapter`
  (go-quicbaas#1171)**, the types `NewACMEXKMSTPMAdapter` builds, so a
  consumer can hold and pass the TPM enrollment adapter without importing
  go-xkms.

- **`batch.yml`: fuzz, race-full, soak and bench on the batch runners
  (go-quicbaas#1277).** Adopts the handbook's batch workflow template v1. It is
  dispatch-only and in no merge gate; it runs on the `batch` runner label, so
  it never takes a CI slot from a pull request. `race-full` runs `./pkg/...
  ./cmd/...` three times under the race detector with the unit suite's full
  tag set, `soak` loops `make integration-test` (Ollama and GPU suites
  excluded), and `bench` runs `make benchmark`'s scope with `-count=5` for
  benchstat. Findings are printed as `BATCH-FINDING` log lines. The repo has
  no `Fuzz*` targets yet, so the fuzz job finds none and passes.

- **Per-package benchmark and coverage targets for the Go SDK module.**
  `make bench-sdk-go-<package>` and `make coverage-sdk-go-<package>` join
  `make test-sdk-go-<package>`: each resolves the package the same way
  (dashes name nested directories, so `transport-grpc` is
  `sdk/go/transport/grpc`) and runs inside the `sdk/go` module. Benchmarks use
  `bench-sdk-go`'s flags; coverage writes
  `coverage/coverage-sdk-go-<package>.{out,html}` and prints the total, as
  `coverage-<package>` does. An unknown package name fails before Go runs, and
  `make check-package-targets` asserts all three.

- **The container runtime moved in from go-trusted-platform
  (go-quicbaas#1349).** `pkg/containerruntime` is gtp's `pkg/compute/podman`,
  brought over with its history and tests: the `PodmanManager` lifecycle
  model, attestor hooks, exec, attach and pty, and metrics. It runs only in
  the fleet node agent and is not wired yet; a test fails if `quicbaasd`
  links it. Its exec core is replaced by in-process runc `libcontainer` in a
  later change.

- **Two runtimes can no longer share a work dir (go-quicbaas#1349).** The work
  dir scopes the owner label the container sweep reaps by, so two runtimes on
  one dir would reap each other's containers. `quicbaas fleet serve` and the
  embedded fleet node (when `embedded_fleet_node.data_dir` is set) now take an
  exclusive `flock` on `<work dir>/runtime.lock` at startup and hold it until
  shutdown; a second runtime refuses to start with `fleet.WorkDirLockedError`,
  which names the dir and the holder's PID. The lock dies with the process, so
  a crash never leaves it stale.

- **A cgo fleet node agent build and its FIPS twin (go-quicbaas#1349).**
  `make build-agent` builds `bin/quicbaas-agent`, the linux `quicbaas` CLI
  with `CGO_ENABLED=1`, statically linked (`-linkmode external -extldflags
  -static`, tags `netgo osusergo`), for runc `libcontainer`'s `nsenter` init.
  `make build-agent-fips` builds the `GOFIPS140=latest` twin,
  `bin/quicbaas-agent-fips`. `make check-agent-build` builds both and fails
  unless their build info shows `CGO_ENABLED=1` (and, for the twin,
  `GOFIPS140` with `fips140=on` by default) and `quicbaasd` still shows
  `CGO_ENABLED=0`.

### Changed

- **A 3-node integration proof that cluster-wide scheduler jobs fire once
  per tick (go-quicbaas#105).** The cluster integration config now enables
  the scheduler. The new `make integration-test-cluster-scheduler` target
  checks run records on every node. First, a node-affine job runs only on
  its node. Next, a cluster-wide job fires once per period with matching
  history on all nodes. Then the target stops the leader, and the job
  resumes under the new leader with no duplicate or missed firing. Cluster
  test readiness now accepts any live node, so a stopped node1 no longer
  fails the suite at start-up.

- **gRPC sends `rate_limited` as `RESOURCE_EXHAUSTED` (go-quicbaas#158).**
  Before this change a `rate_limited` error reached gRPC clients as
  `INTERNAL`. Every gRPC service now maps `pkg/errors` codes through one
  table; the scheduler, messaging, orchestrator, KMS, IAM, MFA, PEP and
  federation services each used a shorter list of their own. These codes no
  longer fall through to `INTERNAL` anywhere: `not_allowed` and
  `system_keyspace_violation` (`PERMISSION_DENIED`), the
  `missing_*_context` and `missing_justification` codes
  (`INVALID_ARGUMENT`), `not_implemented` (`UNIMPLEMENTED`) and
  `circuit_open` (`UNAVAILABLE`). Two codes change status: `configuration` is
  now `INTERNAL` (was `FAILED_PRECONDITION`) and `out_of_range` is now
  `INVALID_ARGUMENT` (was `OUT_OF_RANGE`), which matches REST.
  The full map is in the gRPC status table of the multi-protocol API
  reference. gRPC carries no retry-after hint.
- **The Go SDK's gRPC transport returns typed errors (go-quicbaas#158).**
  Errors from every gRPC service now carry an SDK error code, so
  `errors.Code` and `errors.IsRetryable` work on them. Before this change
  most of them came back as `unknown`. A `rate_limited` error is the
  retryable `rate_limited` code on gRPC as on REST. `rate_limited` is now
  retryable in the SDK, so the gRPC transport retries it within its
  `MaxRetries` budget. The REST transport does so only for calls with no
  dedicated route handler.

- **A rate-limited REST request now gets a typed error code (go-quicbaas#158).**
  A 429 from the global REST limiter or the OAuth2 client-authentication
  limiter now has `"code": "rate_limited"` and `"retryable": true` in its body
  and a `Retry-After: 1` header. Before this change the body had no code and
  said `"retryable": false`. Clients can now recognise a limiter refusal
  without parsing the message. Core and module routes return the same body.

- **The REST API now rate-limits every source IP by default (go-quicbaas#158).**
  The global limiter allows 1000 requests per second per source IP, with a
  burst of the same size. Over the limit, a request gets `429 Too Many
  Requests`, which the Go SDK reports as the retryable `CodeRateLimited`. The
  SDK's REST transport retries it within its `MaxRetries` budget only for
  calls with no dedicated route handler, and does not wait for `Retry-After`.
  Set `server.rest.rate_limit` to raise or lower the limit, or set
  it to `-1` to turn the global limiter off. Omitting the key, or setting it
  to `0`, keeps the default. Values below `-1` fail validation. The limit
  applies to the client address that `server.trusted_proxies` resolves.
  Behind a load balancer that is not listed there, all traffic shares the
  balancer's single bucket. The stricter per-source limiter on
  `/oauth2/token`, `/oauth2/revoke` and `/oauth2/introspect` still applies
  with the global limiter on or off.

- **Every Raft address is now configurable, and none is invented
  (go-quicbaas#185).** The new key `raft.listen_host`
  (`QUICBAAS_RAFT_LISTEN_HOST`, `--raft-listen-host`, default unset) sets
  the interface to bind when `raft.listen_address` is unset. In that case the
  bind address is `raft.listen_host` on the port of `raft.raft_address`.
  `raft.listen_address` (`QUICBAAS_RAFT_LISTEN_ADDRESS`, new flag
  `--raft-listen-address`) now defaults to unset. Any value set for it is used
  exactly as given, including `127.0.0.1:63000`, which was previously rewritten
  to `0.0.0.0:63000`. Precedence is flags > environment > file > defaults for
  every key.
- `--raft-address` sets only the advertised address. It no longer sets the
  bind address too, so a node started with `--raft-address 10.0.0.5:63001`
  binds `10.0.0.5:63001` unless `raft.listen_host` or `raft.listen_address`
  says otherwise.
- `--raft-port` keeps the configured hosts. It moves the port of the
  configured advertised address and of a configured `raft.listen_address`;
  it no longer resets them to `<hostname>` and `0.0.0.0`. If no advertised
  address is configured and the hostname cannot be read, `quicbaasd` refuses
  to start and asks for `--raft-address`; it no longer advertises
  `localhost`.
- A single-node clustered node advertises its configured `raft.raft_address`.
  An empty one refuses the boot instead of falling back to `127.0.0.1:63101`.
  See `docs/cluster/architecture.md#raft-addresses`.

- **No hardcoded addresses in the CLI, devcluster, WebAuthn origin or
  tracing (go-quicbaas#185).** A literal address now appears only as a
  defaults-layer value.
- devcluster has a new `devcluster.host` setting (env
  `QUICBAAS_DEVCLUSTER_HOST`, default `localhost`). Every node's Raft
  address, listen address and join roster is built from it, and IPv6 hosts
  are bracketed.
- The CLI tracing settings are now flags as well as environment variables and
  config keys, with the precedence flag > env > config file > default. The
  flags are `--tracing-enabled`, `--tracing-exporter`, `--otlp-endpoint` and
  `--tracing-service-name`; the keys sit under `tracing.*`.
  `localhost:4317` is the endpoint default only.
- `quicbaas upgrade start` returns `NotConfiguredError` when both `--server`
  and `--address` are empty. It no longer substitutes `localhost:50051`.
- The `quicbaas transaction` `--rest` default is now
  `https://localhost:<server.rest.port default>`, the same port the daemon
  uses (8443, over TLS). The WebAuthn issuer falls back to that port as well.

- Configuration validation rejects a
  `raft.raft_enrollment.acme.challenge_port` that is not a number from 1 to
  65535, a `raft.raft_enrollment.advertise_noise_port` outside 0 to 65535,
  and a `discovery.multicast.group` that is not a multicast IP.

- **A malformed environment override fails the config load (go-quicbaas#185).**
  `config.Loader.Load` (the SDK `NewConfigLoader`) used to drop a
  `QUICBAAS_*` value it could not parse and start on the file or default
  value. A port or count that is not an integer, a duration
  `time.ParseDuration` rejects, or a boolean other than `true`/`1`/`yes`/`on`
  or `false`/`0`/`no`/`off` now returns `*config.InvalidEnvValueError`
  (matching `config.ErrInvalidEnvValue`) naming the variable and value; every
  malformed variable is reported in one error.

- **The CLI's server address is settable by config file and environment, not
  only by flag (go-quicbaas#185).** `--address` resolves from the
  `client.address` key and `QUICBAAS_CLIENT_ADDRESS`, and `txn --rest` from
  `client.transaction_rest` and `QUICBAAS_CLIENT_TRANSACTION_REST`, with the
  precedence flag > env > config file > default. Flag names and defaults are
  unchanged.
- A malformed address fails the command with `ErrMalformedServerAddress`
  instead of being passed on to the transport.
- `quicbaas txn` subcommands now load the CLI configuration, logger and
  tracing like every other command. Before, the txn pre-run hook replaced the
  root's and skipped them.

- **A malformed daemon environment value fails `quicbaasd` startup
  (go-quicbaas#185).** The variables `quicbaasd` parses itself used to be
  dropped (`QUICBAAS_SERVER_{WRITE,READ,IDLE}_TIMEOUT`), read as false
  (`QUICBAAS_ENABLE_SCHEDULER`, `QUICBAAS_{TIMESERIES,VECTOR,BACKUP}_ENABLED`
  with any value outside `true`/`1`/`yes`/`on`), or exit the process from
  inside a helper (`QUICBAAS_SERVER_SHARDS`,
  `QUICBAAS_SERVER_ENTITY_SHARD_PINS`). Each now fails startup as an invalid
  configuration with `*config.InvalidEnvValueError` naming the variable and
  value, using the loader's rules: booleans accept `true`/`1`/`yes`/`on` and
  `false`/`0`/`no`/`off` in any case. `config.EnvBool` and
  `config.EnvDuration` are exported for this.

- **An empty CLI server address is refused before any command runs
  (go-quicbaas#185).** An empty `client.address` from `--address`, a set but
  empty `QUICBAAS_CLIENT_ADDRESS`, or the config file now fails with
  `ErrMalformedServerAddress`, as an empty `txn --rest` already did, instead
  of reaching the client as `ErrEmptyAddress`. The same holds for an empty
  `QUICBAAS_CLIENT_TRANSACTION_REST`. The error names the key and where the
  value came from (flag, environment variable, config file or default).

- Without `--transport`, the CLI picks the transport from `--address`
  (go-quicbaas#185): an `http://` or `https://` URL selects REST, anything
  else the default `unix`. An explicit `--transport` always wins. Before
  this, a URL address with the default transport was used as a Unix socket
  path.

- **The `quicbaas scheduler job` and `scheduler status` commands go through
  the SDK (go-quicbaas#185).** They call `Async().Scheduler()` on the SDK
  client the global `--transport` selects, so they behave the same on every
  transport. The CLI's own per-transport scheduler clients are deleted.
  Output changes: `job create` prints only the new job's `id`, `name` and
  `next_run`. The job view drops `target_tenant_id`, `created_by` and
  `execute_at`. `job list` drops `timestamp`. `job trigger` prints `job_id` and `status`. `scheduler status`
  shows `Uptime` instead of `Started At`, and its JSON keys are now
  `running`, `total_jobs`, `running_jobs`, `success_count`, `failure_count`,
  `uptime` and `last_tick`. `--output raw` is listed in the help.

- **`messaging.Client.GetDedupStats` takes its channel (go-quicbaas#185).**
  The server keys deduplication statistics by channel, but the SDK method took
  no argument, so it failed with `InvalidInput` on every transport. It is now
  `GetDedupStats(ctx, channel)` and is carried on REST, QUIC, gRPC, Unix, MCP
  and embedded. A missing channel is refused with `InvalidInput`, an unknown
  one with `NotFound`.

- **`quicbaas msg` runs on the SDK messaging client (go-quicbaas#185).** Every
  `msg` command now goes through `Async().Messaging()`, so it works on every
  transport the SDK offers instead of only gRPC. The CLI's own messaging
  clients are gone.
- **`msg` flags and output follow the SDK.** Flags the SDK cannot carry are
  removed: `create-channel --description`, `list-channels --limit/--offset/
  --filter`, `subscribe --replay`, `list-subscriptions --limit/--offset`,
  `publish --ack`, `watch --filter/--output/--timestamps/--raw` and
  `dedup-stats --reset/--window`. JSON and YAML output print the SDK types.
- **`msg subscribe` and `msg watch` register and exit.** The SDK has no
  notification stream, so neither command streams messages. `watch` now takes
  a KV key prefix; the REST and QUIC servers do not serve it and the command
  returns the SDK's error there.
- **`msg list-subscriptions` lists subscriber counts per channel.**

- **A node listens on its advertised Raft host by default
  (go-quicbaas#185).** With neither `raft.listen_address` nor
  `raft.listen_host` set, the Raft transport binds `raft.raft_address` itself,
  so `raft_address: node1:63001` binds `node1:63001`. No default binds
  `0.0.0.0` or `::` any more; `raft.listen_host` (for example `0.0.0.0`) and
  `raft.listen_address` (for example behind NAT) are the explicit opt-ins and
  are honoured as given. An empty or wildcard advertised host with no listen
  setting fails validation with `RaftAdvertisedHostError` instead of being
  bound. See `docs/cluster/architecture.md#raft-addresses`.

- **Interop claims audit (go-quicbaas#203).** A table in `docs/multiprotocol-api/engineering.md` lists each conformance claim with the test that enforces it. Claims with no enforcing test were narrowed: the incomplete browser authorization-code flow, the MCP client compatibility list, the gRPC client coverage, the unserved QUIC transport, and the RFCs that no external client exercises yet.

- **Module transport docs describe go-qrdb's `RegisterQUIC` hook
  (go-quicbaas#819).** They no longer say the hook does not exist. quicbaas's
  own API module still takes the no-op default: its `EmbeddingService`
  declares no `(qrdb.v1.permission)` options, and delegating to `RegisterGRPC`
  would make QUIC server construction panic.

- **Four trust-boundary rulings recorded (go-quicbaas#402, #416, #422, #329, #301).** The TOTP secret's unprotected KV read is an accepted boundary; verified hardware attestation alone satisfies `mfa_verified` for the release candidate; a PIV slot attestation reaches the server in the TLS handshake only, which browsers cannot do; and the embedded transport is not an authorization boundary — linking the SDK is the grant — while gRPC and the other network transports stay boundaries.

- **`pkg/iam`'s client-secret tests run in parallel (go-quicbaas#335).** Each
  of them derives PBKDF2-SHA256 at the production 600,000 iterations, and
  they ran one at a time. The ones that share no mutable state now call
  `t.Parallel()`. Under `-race`, the package dropped from about 18 minutes to
  under 6 on a 6-CPU runner, and the gain grows with the core count. The
  tests that swap a package seam (`verifySecret`, `tokenIDEntropy`) or
  compare wall-clock times stay sequential. The work factor and the
  30-minute timeout are unchanged.

- **Self-service registration is documented in the example config
  (go-quicbaas#358).** `.quicbaas.example.yaml` now has an
  `iam.self_service_registration.enabled: false` block, and the IAM
  configuration reference (`docs/iam/engineering.md`) explains it. The
  default is still invite-only. Setting the flag to `true` lets anyone create
  a tenant and become its Admin.

- **`quicbaasd` now refuses to start on an invalid enabled
  `iam.self_service_registration` section (go-quicbaas#358).** The section's
  validation existed but no startup path ran it, so an unknown
  `default_role`, an unsupported isolation mode, a `default_isolation_mode`
  outside `allowed_isolation_modes`, or `barrier`/`volume` allowed with an
  explicit empty `tenant_barrier_volume_pool` booted and failed only at the
  first registration. The boot-time config validator now runs it, and the
  daemon exits naming the offending key. A disabled section is not checked,
  and an enabled section with no other keys set still starts.

- **`quicbaasd` now refuses to start when
  `iam.dynamic_client_registration.anonymous_tenant_id` is `system` on an
  enabled section (go-quicbaas#358).** That setting would let an
  unauthenticated caller mint OAuth2 clients in the control plane. The
  section's validation existed but no startup path ran it; the boot-time
  config validator now does, and the daemon exits naming the offending key.
  `POST /oauth2/register` already refused a system landing tenant with 403 at
  request time, and still does. A disabled section is not checked.

- **Tenant provisioning is verified end to end against a running daemon
  (go-quicbaas#358).** New IAM integration tests provision a tenant in cert
  mode (the returned certificate logs in over mTLS and reads the tenant's
  users) and in invite mode (the admin stays pending until the invite is
  redeemed over PIV, and the token is refused a second time), assert the
  system principal is refused a read of the provisioned tenant's users, and
  assert invite provisioning of the system tenant is a 400, not a 500. The
  integration helper's PIV invite activation now calls the per-tenant route
  `POST /api/v1/iam/{tenant_id}/invites/{token}/activate/piv`; it called a
  path without the tenant segment that no route serves.

- **Self-service registration is proved end to end over REST
  (go-quicbaas#358).** A new integration test boots the daemon with
  `iam.self_service_registration.enabled` off and on. Off, both
  `register/begin` and `register/finish` answer 403
  `self_registration_disabled` and no tenant is written. On, a software
  ES256 passkey completes the ceremony: the tenant is created, the registrant
  holds its Admin role, the session cannot read another tenant's users, a
  replayed finish is refused, and the passkey signs the registrant in through
  the FIDO2 login route. The software authenticator is a shared integration
  helper, `helpers.SoftwarePasskey`.

- **Invite routing on QUIC and Unix, and the registration flag's off leg, are
  now pinned by tests (go-quicbaas#358).** New SDK transport tests assert
  `quicbaas.IAM.Invite` reaches the per-tenant route
  `/api/v1/iam/{tenant_id}/invites/{token}` over QUIC and delegates every
  invite verb over Unix, and that a request without the tenant is refused
  before it is sent. A new IAM integration test asserts that with
  `iam.self_service_registration.enabled` at its default, both registration
  steps answer `403 self_registration_disabled`.

- **The registration flag's on leg and cert-mode gRPC provisioning are now
  pinned by tests (go-quicbaas#358).** The integration stack gains
  `test-selfreg`, a single-node daemon with
  `iam.self_service_registration.enabled=true` and admin approval off. A new
  IAM integration test registers against it anonymously with a software
  WebAuthn authenticator and asserts the tenant is created with its built-in
  roles seeded, the registrant holds Admin in it, and the registrant can
  invite a member. New gRPC unit tests cover `ProvisionTenant` in cert mode: a
  valid CSR yields the issued certificate, and a missing, malformed,
  mismatched-key or below-policy CSR is refused `InvalidArgument` with the
  typed provisioning error.

- **IAM user ids are qrdb's uint64 Snowflake (go-quicbaas#389).**
  `iam.User.ID` is now a `uint64`, the id qrdb assigns, and zero means "not
  created yet". The iam user-storage interface, `MemoryStorage` and the
  qrdb adapter take and return it, and so do the Snowflake user-id fields in
  `pkg/iam` and `pkg/service`. `ParseUserID`, `FormatUserID` and
  `User.QRDBID` are removed. Both stores refuse id `0` in `GetUser`,
  `MarkUserDeleting` and `DeleteUser` with `ErrInvalidUserID`.
- The JSON encoding of these ids is a decimal string (`"id":"…"`), so an
  id above 2^53 keeps its precision in a JavaScript client. YAML carries the
  plain integer.
- REST, gRPC, MCP and the embedded transport still take a user id as a
  string. They parse it where it enters, and refuse a value that is not a
  non-zero decimal uint64 with a typed error: `400` on REST,
  `InvalidArgument` on gRPC, an invalid-input `UserIDArgError` on MCP and
  `InvalidUserIDError` on the embedded transport. OIDC subjects, external
  IdP ids and handles stay strings.

- **One go.work script for the seal integration images.** `Dockerfile.seal`
  and `Dockerfile.seal-hardware` run `test/integration/mkworkspace.sh` instead
  of four inline copies of the workspace block, and its `go` line is the
  image toolchain's `go env GOVERSION` rather than a literal.
  `make check-workspace-script`, now part of `make test`, fails if a
  Dockerfile writes a go.work inline again and tests the script against a
  temporary directory (#399).
- **golangci-lint is pinned everywhere it is installed.** The integration-test
  image and the devcontainer read `GOLANGCI_VERSION` from
  `pkg/version/toolchain.mk` and install the v2 module at it; `sdk/go`'s
  `make tools` does the same, and its `make lint` now fails when the linter is
  absent instead of skipping (#391).
- **protoc and its Go plugins are pinned.** `make install-proto-tools` installs
  protoc from its checksum-verified release zip and protoc-gen-go /
  protoc-gen-go-grpc at the pins in `pkg/version/toolchain.mk`, and
  `make proto-gen` refuses to run, naming each mismatch, unless the installed
  versions match those pins (`make check-proto-tools`). The devcontainer
  installs the plugins at the same pins (#481).

- **Trust-boundary rulings recorded (go-quicbaas#402, #416, #422, #329).**
  The plaintext TOTP secret between the KV read and `MFASecret.Secret` is an
  accepted known limitation until go-qrdb offers a protected-bytes read. A
  proven-hardware credential satisfies `mfa_verified` for the release
  candidate; second-factor evidence (WebAuthn UV, PIV PIN policy) is the
  follow-up. PIV slot attestation is accepted from the TLS handshake only, so
  attested PIV login does not work from a browser; new tests pin that an
  attestation sent outside the handshake is refused. The embedded transport
  is not an authorization boundary: linking the SDK is the grant, and gRPC
  stays a boundary.

- **Proven hardware satisfies `mfa_verified` (go-quicbaas#416).** The rule
  ratified for the release candidate is now stated where the claim is derived
  and pinned by a test: a credential whose WebAuthn or PIV attestation proves
  hardware yields `mfa_verified: true`, and an unattested or software-attested
  credential yields `false`. No behaviour changes. Evidence of a second factor
  (the WebAuthn user-verification flag, the PIV PIN policy) is not yet part of
  the rule; that is the follow-up on go-quicbaas#416.

- **The attestation-metadata refusal is pinned on the gRPC wire
  (go-quicbaas#426).** A new integration test in `test/integration/login`
  dials `qrdb.v1.UserAuthFactorService` on the quicbaas gRPC listener through
  the go-qrdb SDK. It asserts that an `Add` or `Rotate` asserting
  `attest_level` or `attest_aaguid` fails with `InvalidArgument` and a message
  naming the key, that a refused `Rotate` leaves the old factor active, and
  that a factor without reserved metadata reads back with `attest_level=none`.
  A go-qrdb bump that turned the refusal into `Internal` now fails CI.

- **The gRPC package has no linter suppression directives.** The dead legacy seal
  surface on the gRPC `Server` (`SetSealManager` and its unread field) is
  removed. The lifecycle seal shims are typed against
  `interfaces.BarrierManager` instead of the deprecated `SealManager`
  alias. The unused binary FastStateMachine encoders are removed; they
  wrote a truncated length prefix for oversized keys. Tests dial with
  `grpc.NewClient`.

- **gRPC client limits are refused, not clamped.** `TSQuery`,
  `TSListMetrics` and `ListBackupsFromRequest` reject a limit beyond the
  int32 range as invalid input before the RPC is sent. A negative limit
  is passed to the server unchanged.
- **The `interfaces.SealManager` alias is removed.** Its users take
  `interfaces.BarrierManager`, and the server seams are named for the
  barrier.

- **TPM-backed node provisioning now treats the go-xkms IAK policy update as
  a re-provisioning event (go-quicbaas#665).** Operators must re-provision TPM
  nodes that were provisioned before the go-xkms v0.49.0-alpha bump, and must
  refresh anything that pinned the old IAK public key or certificate.

- **More backends report a tool census.** codex `exec --json` now reports
  `PromptResponse.ToolUse`, one call per tool item. If any completed item
  cannot be decoded, its census is unknown (nil), not a count. Ollama and API inference
  report a zero census, because their requests offer the model no tools. The
  sdlc turn census prints `tool_uses=unreported` when the backend reports no
  census and the content holds no `tool_use` block. A turn whose tool use was
  not reported is no longer classified as a non-answer.

- **The TypeScript SDK's QUIC transport refuses every verb with a typed reason
  (go-quicbaas#809).** Orchestration, cost and worker-image verbs, plus auth,
  barrier, ceremony, bootstrap, `connect` and `disconnect`, no longer throw a
  bare "not implemented". `QuicNotImplementedError` is now a
  `TransportNotSupportedError` and names the transport, family, method and
  reason. Orchestration and cost refuse because the server's QUIC listener has
  no route for them (go-quicbaas#819); the other families refuse because the
  SDK does not speak qrdb's frame protocol. Nothing is sent over the network.
  The reasons are recorded in `docs/software-factory/api.md`.

- **The TypeScript SDK's projects, sdlc and accounts clients now exist on every
  transport (go-quicbaas#809).** QUIC carries them as the REST dialect over
  HTTP/3. MCP carries them over the server's `project_*`, `sdlc_*` and
  `quicbaas_agent_account_*` tools. An argument a tool does not read is refused
  rather than dropped: `metadata`, `clear_description`, the `autonomous`
  project filter and the `status` account filter. gRPC-Web, Unix and Wails
  cannot carry these families yet. On those transports every verb rejects with
  the new `TransportNotSupportedError`, which names the transport, family,
  method and reason; the field is no longer `null`. Each reason is recorded in
  `docs/software-factory/api.md`. MCP tool failures surface as the new
  `McpError`.

- **The TypeScript SDK's Unix transport refuses every verb with
  `TransportNotSupportedError` (go-quicbaas#809).** The server's Unix socket
  serves native gRPC only, and the SDK has no Node gRPC client. The
  orchestrator, auth and connection verbs therefore reject with the typed
  refusal naming the transport, family, method and reason, as projects, sdlc
  and accounts already did. `UnixNotImplementedError` is removed: its message
  pointed at a framing protocol the server does not speak.

- **The TypeScript SDK's MCP transport now carries the orchestrator family
  (go-quicbaas#809).** `McpClient.orchestrator` calls the server's
  `quicbaas_orchestrator_*`, `quicbaas_fleet_*` and
  `quicbaas_sdlc_worker_image*` tools. It covers jobs, fleet, sessions, spend
  and cost settings, backends, runners, health, inference, the workflow list,
  task create/readmit/delete, attention, and the worker image. A verb with no
  server tool now rejects with `TransportNotSupportedError` instead of
  `McpNotImplementedError`, and so does an argument the tool does not read.
  The verbs without a server tool are task list/get/claim/complete/decompose,
  workflow create/get/update/delete, `listBackendModels` and the three
  streaming verbs. `PromptSessionRequest`, `CloseSessionRequest` and
  `RotateSessionAccountRequest` gain an optional `tenant_id`, which the MCP
  session tools require. The session, job, fleet and workflow page listings
  pass their filters, `limit`, `offset`, `sort` and `q` to the tool. They
  return the server's page, with its `total` and `next_offset`, as REST does.
  The verb list is in `docs/software-factory/api.md`.

- **Deleting a project with an SDLC binding is refused (go-quicbaas#891).**
  The delete fails with `ProjectBoundError` before the managed workspace is
  touched, and the message names `quicbaas sdlc unbind` as the first step.
  REST returns `409`, gRPC returns `FailedPrecondition`, and MCP passes the
  remedy through in the tool error. A binding store that cannot be read
  refuses the delete too. Delete never cascades into offboarding. The check
  runs on every node with a tenant store resolver, including nodes with the
  SDLC module disabled.

- **Barrier credentials are bytes on every go-quicbaas wire
  (go-quicbaas#962).** The `secret` of `BarrierInitializeRequest`,
  `BarrierUnsealRequest` and `BarrierShamirInitializeRequest`, and the
  `passphrase` of `BarrierEnableEncryptionRequest`,
  `TenantBarrierInitRequest` and `TenantBarrierEnableEncryptionRequest`, are
  now protobuf `bytes`. The frames are byte-identical to the old `string`
  frames, but a credential no longer has to be valid UTF-8. The generated Go
  fields change from `string` to `[]byte`, so gRPC clients compiled against
  `api/proto` must update their call sites. Shamir share fields stay
  `string`.
- **REST break: barrier credentials in a JSON body must be base64.** This
  covers `secret` on `/api/v1/barrier/initialize`, `/unseal` and
  `/shamir/initialize`; `passphrase` on barrier enable-encryption and tenant
  barrier init; and `key` on tenant barrier unseal. A raw string that is not
  well-formed base64 now gets `400` with `BarrierCredentialEncodingError`.
  The response does not echo the rejected text, and the request body is
  wiped after it is decoded.
- **TypeScript SDK: barrier credentials are `Uint8Array`.**
  `BarrierInitRequest.secret`, `BarrierUnsealRequest.secret`,
  `BarrierShamirInitRequest.secret`, `TenantBarrierInitRequest.passphrase`
  and the `key` argument of `tenantBarrierUnseal` now take raw bytes, and the
  REST client base64-encodes them. Callers that passed pre-encoded strings
  now pass the bytes.
- MCP is unchanged on the wire. A credential is still a JSON string, and
  the server converts it to bytes in one function and wipes the copy after
  use.

- **SDLC webhook secrets are wiped with the SDK's `secure.Wipe`
  (go-quicbaas#1010)** instead of a hand-rolled loop the compiler could drop.

- **A verification command the allowlist refuses no longer fails an
  onboarding.** `project onboard` reports it as a `binding` finding with its
  remedy, and the steps after it wait.

- **Docs name only CLI commands that exist (go-quicbaas#1258).** Documents `quicbaas upgrade`, indexes attestation and service-registry, and replaces invented `quicbaas` verbs and flags across `docs/` with real commands or config-file notes.

- **CA, ACME and TPM documentation points at go-xkms (go-quicbaas#1258).**
  A feature go-quicbaas re-exports from go-xkms is documented once, in
  go-xkms. `docs/certificate-authority/` now keeps only the go-quicbaas delta
  (transport matrix, permissions, CLI verbs, TLS configuration keys, key
  custody) and links to the go-xkms CA, ACME, trust-bootstrap and DANE pages.
  The built-in certificate generator, OpenSSL CA tutorial, certificate
  key-type tables, broker-as-CA ACME prose and profile semantics are removed.
  QuicBaaS's own certificate service and `/api/v1/acme/*` verbs are marked as
  being removed, per the SPEC rows. The attestation, composition,
  security-hardening, go-sdk and ssh pages link to go-xkms for the TPM 2.0,
  TPM-policy, attestation-evidence and ACME behaviour they re-export.

- **CI is tiered (go-quicbaas#1266, handbook sdlc §5a).** Every pull request
  runs the PR tier: lint, unit tests, build and security, plus the
  merge-result and snapshot jobs. The full tier (race, web, docker, the FIPS
  build step and `integration.yml`) runs on push to `main`, on
  `workflow_dispatch`, and on a pull request labelled `ci:full`. The label
  takes effect on the pull request's next push or branch update. `CI Gate`
  passes a full-tier job the tier skipped and fails one that was selected and
  did not succeed. `nightly.yml` and `integration.yml` no longer have a
  `schedule:` trigger; the coordinator dispatches the nightly full tier.
  `integration.yml` now triggers on pushes to `main` instead of the
  nonexistent `master` and `develop` branches.
- **Lint's ceiling is 75 minutes, up from 45.** Lint takes 31-41 minutes on
  most runners, and every run on the slowest runner hit 45, which turned
  `main` red with no code at fault.

- **QuicBaaS builds and deploys only on released go-qrdb, go-xkms and
  go-quicraft versions.** `make check-library-pins`, now part of `make test`,
  fails when `go.mod` or `sdk/go/go.mod` takes any of the three at a
  pseudo-version or through a `replace` directive. `make proto-gen` reads
  go-qrdb's `authz.proto` from the pinned module in the module cache instead
  of a sibling `../go-qrdb` checkout, so generated code matches the deployed
  qrdb. `docs/go-sdk/engineering.md` documents the deployment pins.

- **The PR tier runs two unit-test legs, not six (go-quicbaas#1272).** A plain
  pull request push runs lint, build, security, Merge Result, Merge-Result
  Snapshot, the `default` and `sdk-go` unit-test legs, and `CI Gate`. The
  `standard`, `lean`, `minimal` and `coverage` legs move to the full tier
  (job `test-full`), so the coverage threshold holds on `main` and on a
  `ci:full` pull request rather than on every push.
- **Adding `ci:full` starts a full-tier run at once.** The `pull_request`
  trigger of `ci.yml` and `integration.yml` now carries the `labeled` type.
  Any other label also starts a run, which re-runs the PR tier on the same
  commit; the ref-keyed concurrency group cancels the run it supersedes.
- **Every `CI Gate` check is tagged `pr` or `full`.** A skip passes only for a
  `full` job when the full tier was not selected; every other skip fails the
  gate. `test/buildgates` (run by `make test`) asserts that every job is in
  the gate's `needs` with a tagged `check` line, that the tags match each
  job's `if:`, that every `pull_request` workflow has a ref-keyed
  cancel-in-progress group, and that no workflow but `automerge.yml` carries
  a `schedule:` trigger.

- **`quicbaas fleet deploy --binary` defaults to `bin/quicbaas-agent`**, the
  cgo agent build, instead of `bin/quicbaas-static`. `quicbaasd` is never
  built with cgo.

- **A clustered control plane refuses a loopback fleet node address
  (go-quicbaas#1349).** On the node that hosts a co-located agent, a loopback
  address (`127.0.0.1`, `::1`, `localhost`) passed the reachability probe,
  but no other node of the cluster could dial it. Registration on a clustered
  control plane now refuses it with `422 agent_address_loopback_in_cluster`
  (`AgentAddressLoopbackInClusterError`), which names `--advertise`,
  `advertise_addr` and `QUICBAAS_ADVERTISE_ADDR` as the fix. A single-node
  control plane still accepts loopback, and every other address still goes
  through the probe.
- **The dev cluster's gRPC ports move to 9290-9292 (go-quicbaas#1349).** Node
  2 took 9091, the fleet node agent's default, so an agent could not run
  beside a dev cluster node. `devcluster.base_ports.grpc` now defaults to
  9290. The agent's port is unchanged.

### Removed

- **`scheduler job history --cursor`.** The SDK's job history has no cursor.
  When more executions exist, the command says so; raise `--limit` to see
  them.

- **The SDK Ollama client no longer has `DefaultModel()` or `BaseURL()`.**
  No transport and no server verb served them, so they always returned an
  empty string. `HealthResponse.BaseURL` carries the base URL.

### Fixed

- **Batch soak survives a failed iteration** (#1317). The failure summary
  piped `grep | head` under pipefail, so a failed iteration ended the step with
  exit 141 instead of letting the loop go on. It now uses `grep -m`, also
  prints each testify error, and keeps that iteration's service logs as
  `soak-logs/<i>.compose.log`. A new always-run step brings the integration
  stack down when the runner kills the loop at timeout or on cancel.

- **Audit signature verification fails closed when signing is on (#22).**
  With `sign_logs` enabled, `AuditLogger.VerifySignature` now reports an
  event with an empty signature as unverified instead of valid, so stripping
  a signature no longer hides a tampered field. With signing off every event
  still verifies. Records written before signing was enabled carry no
  signature and now report unverified while signing is on; they remain
  readable.

- **Secrets pointer updates are decided by the store (go-quicbaas#120).**
  The internal secrets backend made only a path's first publish and Destroy
  conditional; a Store, soft Delete or Rollback that updated an existing
  pointer wrote it unconditionally, so two writers in different processes
  could both be acknowledged and the last one silently won. Every pointer
  update now goes through `CompareAndSwap` against the pointer bytes the
  writer read. The loser gets `ErrWriteConflict` and its reserved version
  entry is removed. A store without guarded writes still takes an
  unconditional write and needs a single writer process.

- **The Go SDK account list keeps its facets over MCP (go-quicbaas#124).**
  `account.Client.List` over the MCP transport now returns the facet counts,
  applied limit and offset, and next offset that the
  `quicbaas_agent_account_list` tool already sends. Before this fix it kept
  only the accounts and the total. The QUIC transport is the REST client
  over HTTP/3, so it already carried every list's facets.
- A cross-transport parity test now lists projects, accounts, tasks, jobs,
  fleet nodes, sessions and workflows over REST (which also covers the QUIC
  wire), gRPC, unix, MCP and embedded. For each list it checks that every
  transport returns the same facets, and that a list with no counted facets
  returns nil facets. One pair is not covered yet: workflows over gRPC and
  unix.

- **The Go SDK's `ListTasks` works over MCP (go-quicbaas#124).** The server
  now registers `quicbaas_orchestrator_list_tasks`, the tool name the SDK's MCP
  transport derives for `ListTasks`; before, the call failed with "tool not
  found". The tool takes the same filters, paging and facets as
  `GET /api/v1/orchestrator/tasks` and calls the same `ListTasksPage` service
  method. It requires `orchestrator:task_list`, the permission the gRPC
  `ListTasks` RPC declares. The cross-transport facet parity test now checks
  tasks over MCP too.

- **Seven Go SDK orchestrator verbs now work over MCP (go-quicbaas#124).**
  `RegisterFleetNode`, `RemoveFleetNode`, `DisableFleetNode`,
  `EnableFleetNode`, `CreateTask`, `DecomposeTask` and `GetTaskArtifact` had
  server tools, but the tools are named after the surface
  (`quicbaas_fleet_register`, `quicbaas_orchestrator_task_create`,
  `quicbaas_task_get_artifact`, ...). The SDK's MCP transport built a different
  name from the RPC, so each call failed with "tool not found". The transport
  now calls each tool by its real name. It also translates each tool's result
  into the SDK response:
  - the RFC 3339 timestamp from decompose;
  - artifact content sent as text, not base64.

  `quicbaas_fleet_register` now takes `model` and `metadata`, which REST and
  gRPC already took. `quicbaas_orchestrator_task_create` now returns the full
  task record under `task`, next to its summary fields. Over MCP, a failed
  create now comes back to the SDK as an error, as it does over REST.
  `ListBackendModels` stays unmapped. `quicbaas_orchestrator_list_backends`
  lists backends, not the models of one backend, so it does not fit that verb.

- The fleet disable and enable tools now return snake_case keys (`node_id`,
  `disabled`, `disabled_at`, `enabled`, `timestamp`). They used to return
  PascalCase. The SDK's translation of the PascalCase keys has been removed.

- MCP tools now report a missing workflow as not found and a duplicate
  workflow as already exists. Both used to come back as internal errors.

- MCP tools now report a missing fleet node or agent backend as not found.
  Both used to come back as internal errors.

- **gRPC orchestrator RPCs answer an unknown backend with `NotFound`
  (go-quicbaas#124).** `SpawnSession`, `PromptSession`, `SessionStatus`,
  `CloseSession` and `RotateSessionAccount` used to return `Internal` when the
  named backend was not registered. They now return `NotFound`, as REST (404),
  MCP (not found) and the gRPC `ListBackendModels` RPC already did, even when
  the service wraps the error. The mapping now lives in one place for every
  orchestrator RPC.

- The REST orchestrator routes now return 400 for an invalid workflow
  definition. They used to return 500.

- **The embedded qrdb node pins the configured SPIFFE trust domain (#125).**
  `iam.spiffe_trust_domain`, set in the config file or by an SDK consumer on
  `sdk.ServerFullConfig`, only reached quicbaas's own first-boot and
  transports; the embedded qrdb node never received it, so its mTLS
  authenticator did not pin the domain the admin certificate was issued under
  and its built-in CA minted certificates without a SPIFFE SAN. The value is
  now passed to the node as its `auth.spiffe_trust_domain`. Left unset, the
  node keeps qrdb's default (no SPIFFE pin).

- **Closing an embedded-transport stream while its handler is sending no
  longer panics (go-quicbaas#144).** `Close` cancels the stream context
  instead of closing the receive channel, and every handler sends through one
  helper that gives up once the stream is closed, so a send can no longer hit
  a closed channel. `Recv` still drains buffered messages, including a
  handler's final error, before it returns `ErrRecvOnClosedStream`; that error
  is now delivered even when the buffer is full rather than dropped.

- **Calling `CloseSend` on an embedded-transport stream while another
  goroutine is in `Send` no longer panics (go-quicbaas#144).** `CloseSend`
  wakes any blocked `Send` and closes the send channel only once no `Send` is
  in flight. A `Send` that races `CloseSend` either delivers its message or
  returns `ErrSendOnClosedStream`, and the handler still sees end of input
  exactly once.

- **The documented error contract now matches what the server sends
  (go-quicbaas#158).** The REST error body is a flat object (`error`, `code`,
  `details`, `timestamp`, `request_id`, `retryable`), not a nested `error`
  envelope, and its codes are the lower-case `pkg/errors` codes. The error
  table in `docs/multiprotocol-api/api.md` now lists each code with its real
  HTTP status and retryability (`timeout` is 408, not 504), and notes that
  the 400/401/403/404/408/409 responses from the core routes carry no
  `code`. The invented upper-case and nested examples in the scheduler,
  secrets, messaging, Ollama and data-services docs are replaced. A test
  pins the REST error fields and checks the doc table against `pkg/errors`.
  The wire format is unchanged.

- **The root gRPC client reads `rate_limited` back (go-quicbaas#158).** The
  `pkg/api/grpc` client and `pkg/service.FromGRPCError` returned a throttled
  call as `resource_exhausted`. They now share one gRPC status map, which reads
  `rate_limited` from the `RESOURCE_EXHAUSTED` status message, as the Go SDK
  does.
- **The Go SDK's gRPC transport keeps `OUT_OF_RANGE` and `DATA_LOSS`
  (go-quicbaas#158).** They came back as `unknown`; they are now
  `invalid_input` and `internal`.

- **The global REST rate limit now covers module routes (go-quicbaas#158).**
  The routes the unified API server serves through the quicbaas service
  module skipped the global limiter, so a client could exceed its per-IP
  limit by calling them. They now share the core router's limiter. Each
  client has one budget across the whole REST surface and gets the same 429
  on every route. Module routes resolve the client address with the same
  `server.trusted_proxies` rules as the core routes.

- **`storage.wal_dir` follows `storage.data_dir` from every source (#176).**
  A daemon whose config file or `QUICBAAS_STORAGE_DATA_DIR` set
  `storage.data_dir` and left `storage.wal_dir` unset kept the absolute
  default WAL directory (`/var/lib/quicbaas/wal`) and failed the boot-time
  writable-directory check; only the `--data-dir` flag derived it. The WAL
  directory is now `<data_dir>/wal` whichever source set `data_dir`, unless
  `wal_dir` is set explicitly, in which case it wins. The derivation is one
  function, `config.DeriveWALDir`, run by the daemon and by `config.Loader`,
  which now also reads `QUICBAAS_STORAGE_DATA_DIR` and
  `QUICBAAS_STORAGE_WAL_DIR`.

- **The auto-issued server TLS certificate honours configured SANs and no
  longer repeats them (go-quicbaas#177).**
  - Each SAN now appears once. A cert used to carry the host name up to four
    times and `127.0.0.1` twice. DNS names are compared without regard to
    case, and IPs by value.
  - A SAN added to `server.additional_san_dns` or
    `server.additional_san_ips` now takes effect at the next restart. The
    server used to keep serving the first certificate it issued. It now
    re-issues the certificate over the same key, revokes the old one as
    superseded, and logs the added SANs. A certificate a previous boot
    revoked but did not delete is replaced without a second revocation, so
    an interrupted re-issue no longer blocks startup.
  - The external-CA path now includes the additional SANs too.
  - The config validator rejects an entry in `server.additional_san_ips`
    that is not an IP address.

- **The Secrets API reports when a secret was written, not when it was read
  (go-quicbaas#179).** `GET /api/v1/secrets/<path>` returns the stored write
  time of the returned version as `created_at`. `GET /api/v1/secrets`
  returns the first version's write time as `created_at`, the latest
  version's as `updated_at`, and the real `current_version` (it was always
  1). The fix is in the secrets service, which every transport passes
  through unchanged. The times come from the per-version records the store
  already keeps, so
  secrets written before this fix show their real write times. A read whose
  version history cannot be loaded now fails, and the list leaves such a
  secret out, instead of reporting the time of the read.

- **A secret read over the KV backend reports the version it returned
  (go-quicbaas#179).** The KV secrets backend now names the version it read
  in the returned metadata, as the memory and encrypted backends already
  did. `GET /api/v1/secrets/<path>` with no version therefore reports the
  version and `created_at` of the data it returns, even when a write lands
  during the read; before, it could report the newer version's number and
  time beside the older data. The stored entries are unchanged.

- **A secret write reports the version the backend assigned
  (go-quicbaas#179).** The secrets service used to predict the next version
  from the size of the history and store that guess in the secret's
  metadata. Concurrent writers could report the same version, and after a
  version was removed the guess fell behind the backend. Store, rotate,
  rotation-policy and status writes now take the version from the backend's
  write and no longer put a version into the metadata. The API, wire shapes
  and tenant scoping are unchanged.
- A secrets manager that cannot report the version of a write, or a read
  whose metadata carries no version, is now an internal error
  (`SecretVersionNotReportedError`) instead of a silent fallback. The
  `pkg/secrets` backends implement `VersionedBackend`, and `Manager` gains
  `StoreVersion` and `StoreVersionWithOptions`.

- **A project's `discovery` mode now governs every SDLC trigger, not only
  review (go-quicbaas#182).** A verified webhook delivery to a `poll` project
  is acknowledged (`202`, `"ignored":"poll"`) and acts on nothing: no poller
  nudge, triage wake, ruling readmission or review. Previously only the review
  dispatch honoured the mode. The triage backstop skips `webhook` projects, as
  the review floor already did. A `webhook` binding with no
  `forge.webhook_secret_ref` is refused at bind time: every delivery would
  fail verification and the mode runs no sweep, so the project would discover
  nothing. `both` with no secret stays legal. The engine's issue poller still
  sweeps every project whatever its mode.

- **The inference and embedding upstream endpoints resolve through
  configuration, not through literals in the code (go-quicbaas#185).**
  `pkg/config/upstream_defaults.go` now states each provider's default
  endpoint once: Ollama, OpenAI, Voyage and LM Studio. The RAG embedding
  factory, the server's embedding wiring, the embedded fleet node and the
  `--embedded-fleet-node-ollama-url` flag default all read that value instead
  of restating it.
- **`rag.embedding.api_url` can be set from the environment** as
  `QUICBAAS_RAG_EMBEDDING_API_URL`, and the environment value wins over the
  config file.
- **With RAG unconfigured, the server's embedding manager dials
  `ollama.base_url`.** It used to fall back to a hard-coded local address
  whenever Ollama was disabled.
- **An endpoint that resolves empty is a typed
  `config.UpstreamEndpointMissingError` naming the key to set.**
  - For a provider with no default, embedding stays disabled.
  - For a blank `server.embedded_fleet_node.ollama_url`, the embedded fleet
    node refuses to start.
- **The embedded fleet node's default Ollama endpoint is now
  `http://localhost:11434`**, the same value as `ollama.base_url`. It was
  previously `http://127.0.0.1:11434`.

- The CLI docs' Global Flags table lists the root command's real persistent
  flags. It no longer lists `--output`, `--consistency`, `--max-retries` and
  `--retry-backoff`, which only some command groups have, or
  `--tls-skip-verify`, which does not exist; `--tenant` defaults to `system`,
  not the retired `default`, and `--transport` to `unix`.

- The CLI docs' "Transport selection" section describes what the CLI does
  (go-quicbaas#185), including the `.sock` switch to `unix` under `grpc`
  (CLI) and the switch to REST for an `http://` or `https://` address under
  `grpc` (SDK client).
- The orchestration CLI examples and the CLI agent instructions no longer
  name `--tls-skip-verify`, which does not exist. Certificate verification
  is never bypassed; the examples trust the server with `--tls-ca`.

- The scheduler commands select their transport by the same rule as every
  other command, so `--transport grpc` with a `.sock` address dials the
  socket, and an unknown transport returns the typed
  `UnsupportedTransportError` naming the transports the scheduler supports.
- The root help names the real default socket, `$HOME/quicbaas.sock`, not
  `/tmp/quicbaas.sock`, and its remote-server example passes the transport.

- **The SDK MCP transport sends and reads the scheduler keys the server
  tools use (go-quicbaas#185).** Labels go out as an object, status and owner
  type as strings, timeouts as duration strings, and the history limit, the
  cancel reason, the delete `force` flag and `node_affinity` now reach the
  tools. Results are decoded through the scheduler service types, so tags,
  run and failure counts, timeouts, job history and scheduler status are no
  longer lost. The scheduler parity test now runs over MCP as well. The MCP
  reference in `docs/scheduler/api.md` lists `node_affinity`, the server's
  real required fields, and RFC3339 timestamps.

- **The SDK reaches the ParameterStore and Ollama verbs over MCP
  (go-quicbaas#185).** The SDK MCP transport derived tool names that the
  server never registered, so these calls failed with "tool not found".
  - ParameterStore `GetParameter`, `SetParameter`, `DeleteParameter`,
    `ListParameters`, `SearchByTags`, `GetParameters`, `SetParameters` and
    `DeleteParameters` now call `quicbaas_parameter_get`, `_set`, `_delete`,
    `_list`, `_search`, `_batch_get`, `_batch_set` and `_batch_delete`.
  - Ollama `ListModels`, `GetModelInfo` and `IsAvailable` now call
    `quicbaas_ollama_model_list`, `quicbaas_ollama_model_info` and
    `quicbaas_ollama_health`.
- **The transport translates the arguments and results of these verbs.**
  - Requests are sent in the string-typed arguments the tools parse.
  - Results are decoded into the typed `client/parameterstore` and
    `client/ollama` responses.
  - A wrong request type, or a parameter value that is not valid UTF-8, is
    refused as `InvalidInput` before any tool is called.
  - An unknown ParameterStore method is `Unimplemented`.
- **The Ollama tools return no `Timestamp` and no `Modelfile`.** Those
  fields stay zero over MCP.
- **The contract test no longer exempts these verbs.** `EmbedWithModel`
  stays listed.

- **Dedup figures are reported correctly.** The server's `total_messages`
  counts unique messages, but every SDK transport treated it as the total
  number of checks. `DedupStats` now reports `UniqueMessages` as the server's
  unique count and `TotalChecks` as unique plus duplicates.
- **The MCP dedup tool refuses an unknown channel.** `quicbaas_msg_dedup_stats`
  now checks the channel exists, as the gRPC and REST handlers do, and refuses
  an unknown one with a NotFound code. The SDK MCP transport no longer answers
  `GetDedupStats` with Unimplemented.

- **Ollama `Health`, `Embed` and `EmbedBatch` work over MCP
  (go-quicbaas#185).** The tool names already matched, but the SDK client
  rejected each tool result as the wrong type.
  - The SDK MCP transport now decodes the `quicbaas_ollama_health`,
    `quicbaas_ollama_embed` and `quicbaas_ollama_embed_batch` results into
    `HealthResponse`, `EmbedResponse` and `EmbedBatchResponse`.
  - `EmbedBatch` sends its texts as the JSON array string the tool expects.
  - A wrong request type is refused as `InvalidInput` before the tool is
    called.
- **The embed tools return no `Timestamp`.** It stays zero over MCP, as it
  does over REST.

- **An unknown `--output` no longer half-runs a `msg` command.** The format is
  checked before the command contacts the server.

- **SDK REST and QUIC `messaging.Client.Subscribe` keep the filter's key prefix
  (go-quicbaas#185).** The REST transport, which QUIC also uses, sent the
  filter's event types but dropped `Filter.KeyPrefix`. A REST or QUIC
  subscriber therefore received every key, while a gRPC or MCP subscriber
  received only the prefix it asked for. The prefix is now sent as the subscribe
  route's existing `key_prefix` field. The embedded transport now builds
  `WatchChannel` and `Subscribe` options through the same request mapping as
  gRPC, REST and MCP. An embedded `WatchChannel` with an empty key prefix is
  refused with `InvalidInput`.

- **A remote daemon call's token fetch honours the caller's context
  (go-quicbaas#193).** `RemoteACPBackend` took its bearer token from an
  `oauth2.TokenSource`, which has no context, so a slow token endpoint held
  Spawn, Prompt, Status, Close and every other remote RPC, and the REST or
  gRPC handler waiting on it, past the caller's deadline. The backend now takes
  a `RemoteTokenSource` whose `Token(ctx)` returns when the caller's context
  ends. The central's token source reuses a valid cached token and shares one
  in-flight exchange among concurrent callers, without holding a lock across
  the network call. It builds the request with `http.NewRequestWithContext`.
  A token that cannot be had now fails the call with `RemoteBackendTokenError`
  (`ErrRemoteBackendToken`). Before, the call was sent without a token.

- **CLI help examples now name commands that exist (go-quicbaas#228).** The
  per-tenant barrier help showed `quicbaas tenant barrier ...`; the group
  lives under `iam tenant`, so the examples now read
  `quicbaas iam tenant barrier ...`. The `scheduler job` verbs showed
  `quicbaas scheduler <verb>` without `job`, and the top-level help named
  `rag ingest`, `kms create-key` and `secrets store`, none of which exist;
  they now show `rag query`, `kms key generate` and `secrets put`. A test
  resolves every `quicbaas ...` example in the CLI's help against the real
  command tree, so a wrong path fails the build.

- **The desktop UI reports a denial as a denial (go-quicbaas#236).**
  Previously every failed desktop binding call was reported as
  `UNAVAILABLE`, so a 401 or 403 read as an outage, and the rejection reached
  the page as a bare string with no status. A 401 or 403 from the server, or a
  typed unauthorized/forbidden error, now surfaces as `UNAUTHORIZED` or
  `FORBIDDEN`; only a genuine transport failure stays `UNAVAILABLE`. The
  TypeScript SDK's Wails client rejects with the same `APIError` (carrying
  `status`) that the REST client throws, so the dashboard shows "not
  permitted" on both transports.
- **The IAM view and fleet deploy dialog start from your own tenant
  (go-quicbaas#312).** Previously both defaulted to `system`, and the IAM
  tenant selector always offered `system`, so a tenant-scoped operator
  managed, or deployed a node into, a tenant other than their own. Both now
  start from the signed-in tenant. A tenant listing only adds entries to the
  IAM selector, as it already did for the header tenant chip.

- **The Go and JavaScript SDKs now call quicbaas's own session verbs,
  `POST /api/v1/iam/{refresh,validate,logout}` (go-quicbaas#259, closes the
  subset filed as #231).** Validate and logout send the access token in the
  `Authorization: Bearer` header, not the body, so validate, logout and
  renewal now work on a composed node. Before this, the SDKs called the
  xkms-owned `/api/v1/auth/*` paths, so validate was rejected, logout
  revoked nothing, and renewal failed. The Go REST transport also no longer
  clears a caller-configured `Authorization` header after `ValidateToken`.

- **Deleting a secret you do not have now answers `404`, not `500`
  (go-quicbaas#281).** A delete of a path that is absent from the caller's
  tenant — including one that exists only in another tenant's — reported an
  internal error. It now reports `not_found`, as read, rotate and status
  updates already did.
- **The secrets tenant-isolation tests now test isolation (go-quicbaas#281).**
  Two tenants, each with its own bearer, write the same path; each reads back
  only its own value, and neither can read, list, update or delete the
  other's. The old test wrote two different paths and passed with tenant
  scoping removed.
- **`docs/secrets/cli.md` no longer shows `--tenant-id` as a way to isolate
  secrets (go-quicbaas#281).** The CLI has no such flag. The tenant comes from
  the caller's credential; the API's `tenant_id` field may name only the
  caller's own tenant and selects its DEK.

- **WebAuthn registration no longer leaves a credential behind for an account
  being deleted (go-quicbaas#290).** The credential write-through refuses an
  account in the `deleting` lifecycle before writing, and re-checks after the
  write so a deletion that starts mid-ceremony rolls the credential and its
  login factor back. The ceremony fails with `WebAuthnRegistrantDeletingError`,
  or `WebAuthnRegistrantLookupError` when the account cannot be read.

- **An IAM request with a malformed field answers 400 / `InvalidArgument`,
  not 500 / `Internal` (go-quicbaas#335).** A field the identity store
  refuses (email, username, display name, tenant ID, user ID, role ID, role
  name, and the batch import/export request fields) now answers 400 on REST
  and QUIC and `InvalidArgument` on gRPC and Unix, and the embedded transport
  hands back an `ErrInvalidInput`-coded error. The error names the field, and
  `errors.As` still reaches the `*iam.ValidationError` behind it. The
  validators in `pkg/iam` now report through the same coded error every
  transport already maps, so no transport needed a case of its own.

- **A malformed IAM create or update is refused as malformed, whatever the
  server's state (go-quicbaas#335).** Creating a pending user with a malformed
  email on a server with no invite store answered `Unavailable` on gRPC and
  500 on REST, because the invite store was checked before the request.
  `pkg/iam` now validates every field before any lookup or dependency check:
  user create before the invite store, role references and tenant quota;
  user update before the user and its named roles are looked up; role update
  before the role is looked up. A malformed field therefore answers 400 /
  `InvalidArgument` on every transport. A well-formed pending create with no
  invite store is still refused, and REST now reports it the way gRPC does:
  503 Service Unavailable (it was 500), because REST no longer resolves the
  store itself but leaves that refusal to the shared `CreateInvitedUser`.

- **The IAM service wrapper judges a create or update before it looks for
  the identity store (go-quicbaas#335).** On a server with no identity store,
  a malformed `Security().IAM()` user create or update was refused as
  "identity store not available" rather than for its field. The wrapper now
  runs the same field validation as `pkg/iam` (now exported as
  `iam.ValidateCreateUserOptions` / `iam.ValidateUpdateUserOptions`) first.
  A well-formed request with no identity store is still refused as
  unavailable.
- **`make test-iam` no longer times out before its tests finish.** Under
  `-race`, `pkg/iam` takes about 16 minutes, more than `go test`'s default
  10-minute timeout. `test-iam`, `test-iam-coverage` and `test-verbose`
  (which includes `pkg/iam`) now set `-timeout=30m`.

- **A session's history spinner is its own (go-quicbaas#351).** The UI session
  store held one `historyLoading` flag for every session, so when a second
  session was opened in the same tenant while the first was still loading, the
  first load finishing cleared the second's spinner. The flag is now the
  in-flight load's own token, cleared only by the load that set it, and the
  history cursor is keyed to the session it pages and pinned before a request
  goes out.

- **Sidebar dashboard-label test no longer times out under suite load
  (go-quicbaas#349).** It read `MainApp.svelte` through dynamic
  `node:*` imports inside each case; it now reads the file once at
  collection through static imports.

- **MCP tool errors no longer leak server-side failure text (go-quicbaas#358).**
  A tool call that failed for a server-side reason (storage, raft, internal)
  returned the full error text to the MCP client, including paths and wrapped
  store errors. MCP now applies the REST rule, from one shared classification
  (`errors.DescribesRequest`): an error that describes the request keeps its
  message, and any other coded error answers `the request could not be
  completed` with its cause logged server-side. The error code is unchanged.
- **MCP sealed-window and server-composing refusals are typed (go-quicbaas#358).**
  Both used to reach the SDK caller as `INTERNAL`. They now carry the MCP
  service-unavailable code, which the SDK returns as `UNAVAILABLE`, as REST
  (503) and gRPC (`Unavailable`) already did.

- **MCP tool errors keep their typed code (go-quicbaas#358).** A refused MCP
  tool call used to reach the SDK caller as an internal error, whatever the
  service said. For example, tenant provisioning refused as forbidden or
  already-existing, or a missing secret, all arrived as `INTERNAL`. The
  server now puts the MCP error code in the tool result's
  `structuredContent` (`{"code": N}`), and the SDK MCP transport returns the
  matching `sdk/go/errors` code. An error the server cannot classify is still
  internal. Tenant provisioning in `cert` mode is now also tested on gRPC.

- **A provisioned tenant admin can log in with the certificate provisioning
  returns (go-quicbaas#358).** Cert-mode tenant provisioning bound the signed
  admin certificate to the new admin but never enrolled it as an `mtls` login
  factor, so `auth login --method mtls` could not resolve it. Provisioning now
  enrolls it through the same enroller first-boot uses, under the provisioned
  tenant and with the tenant in the factor's provenance. If the enrollment
  fails, provisioning returns no certificate and deletes the admin it created,
  then fails with `*TenantProvisionLoginFactorError`; a retry starts over. If
  that cleanup fails too, it fails with `*TenantProvisionRollbackError`. The
  cleanup runs detached from the request, bounded by its own timeout, so a
  canceled or timed-out request no longer strands an admin that has no login
  factor. It never deletes the tenant, because qrdb retires a deleted tenant
  ID and a retry could not reuse it. It deletes only the admin its own call
  created, so it cannot remove an admin that a concurrent provision of the
  same tenant created. Provisioning an
  existing tenant again now returns the existing admin's ID instead of an
  empty one, and fails with `*TenantAdminLoginCredentialMissingError` rather
  than reporting success when that admin holds no active login factor. PIV
  invite activation also enrolls the activated certificate as an `mtls` login
  factor now, under the invited tenant, before it activates the user. If that
  enrollment fails, activation returns `*iam.PIVActivationLoginFactorError`
  and the user stays pending. A certificate already enrolled for another user
  is rejected before the invite is consumed, so that activation can be
  retried with the right certificate, on any transport.
- **A failed or losing PIV invite activation no longer leaves its certificate
  able to log in (go-quicbaas#1275).** Activation now consumes the invite
  before it activates the user, so exactly one of two racing activations wins;
  the other fails with `*iam.PIVActivationRedeemError` (wrapping
  `ErrInviteUsed`) instead of succeeding. Any activation that fails after
  enrolling revokes the login factor it created, never one that existed
  before the call. If the user update fails after the invite is consumed,
  activation fails with `*iam.PIVActivationUpdateError` and the user must be
  re-invited. If revoking the factor fails, activation fails with
  `*iam.PIVActivationFactorCleanupError`, which names the residual factor,
  and the audit log records its ID. Only the activation that consumed the
  invite enrolls the factor, so a losing activation that presented the same
  certificate can no longer revoke the factor the winner logs in with. A
  factor store failure after the invite is consumed means the user must be
  re-invited. The revocation also runs detached from the request, bounded by a
  timeout, so canceling the request does not leave the factor in place.
  Activation is also arbitrated per user, not only per token: a pending user
  can hold several live invites (a retried provisioning mints another), and
  before this change two activations presenting different tokens could each
  enroll a factor. Activation now takes a per-user claim in the tenant store,
  a create-if-absent decided by the store, before it writes anything. The
  loser fails with `*iam.UserActivationInProgressError`, which satisfies
  `iam.IsUserNotPending` and so maps to the same conflict status, having
  written nothing. A failed activation releases the claim; a successful one
  keeps it, so a later invite of the same user cannot activate it again unless
  an administrator returns the user to pending. A tenant store that cannot
  perform guarded writes is refused with
  `*iam.UserActivationClaimUnsupportedError`. A factor revoked by a failed
  activation still reserves its certificate, so the re-invited user must
  activate with a different certificate until qrdb can release it.
- **Tenant provisioning no longer leaves an admin nobody can use
  (go-quicbaas#358).** Provisioning now accepts only `prefix` isolation and
  refuses `barrier` (the default), `volume` and `raft` before writing
  anything, with `*ProvisionBarrierIsolationError`: those keep the tenant's
  IAM behind its own barrier, sealed until the tenant admin initializes it,
  and qrdb cannot yet hold that admin outside it. The admin CSR is parsed,
  signature-checked and held to the key policy (RSA 2048+, ECDSA
  P-256/P-384/P-521, Ed25519) before any write, failing with
  `*ProvisionAdminCSRInvalidError` or `*ProvisionAdminCSRKeyError`. When qrdb
  fails after creating the admin, for example because the CA will not sign,
  provisioning deletes the admin that call created, so a retry starts over. A re-run reports the existing admin only if that account is
  active and holds the tenant-admin role; otherwise it fails with
  `*TenantAdminAccountMismatchError`. In invite mode an omitted
  `invite_expiry_hours` now gets the default invite lifetime, and a value
  above the maximum is capped, as user invites are; before, an omitted expiry
  minted an invite that had already expired.

- **The MCP transport refuses an IAM request it cannot encode
  (go-quicbaas#358).** An IAM request that could not be encoded as JSON used
  to reach the tool with no arguments, and the call returned nothing and no
  error. It now fails as invalid input before any I/O. Tenant provisioning is
  tested in `cert` and `invite` mode on the REST, QUIC (over a real HTTP/3
  listener), MCP and Unix SDK transports.

- **A self-registered tenant creator holds the tenant's Admin role, or no
  account at all (go-quicbaas#358).** Registration wrote the role names into
  `User.Roles`, which holds role IDs, and discarded the write's error, so the
  creator got a session without the Admin role. It now resolves the built-in
  `admin` and default roles to their IDs and assigns them. If a grant fails,
  finish returns an error and mints no session, and the account is deleted.

- **`iam.self_service_registration.require_admin_approval` now defaults to
  `true` (go-quicbaas#358).** It was documented as the safe default but was
  never applied, so the server ran with `false`: with self-registration on,
  new accounts were active without admin approval. An explicit
  `require_admin_approval: false` is still honoured.

- **`iam.self_service_registration.default_role` now defaults to `User`
  (go-quicbaas#358).** It was documented as the default but never applied,
  so enabling self-registration without naming a role failed validation at
  startup. An explicit role is still honoured, and an invalid one is still
  rejected.
- **The environment now reaches every scalar
  `iam.self_service_registration.*` key (go-quicbaas#358).** Before, a
  `QUICBAAS_IAM_SELF_SERVICE_REGISTRATION_*` variable took effect only when
  the config file also named the key, so an environment-only deployment
  could not turn registration on. `allowed_isolation_modes` remains
  file-only.

- **`iam.self_service_registration.tenant_barrier_volume_pool` now defaults
  to `default` (go-quicbaas#358).** It was documented as the default but
  never applied, so allowing `barrier` or `volume` isolation without naming a
  pool failed validation. An explicit pool is still honoured, and an explicit
  empty pool with either mode allowed is still rejected.
- **`iam.self_service_registration.default_isolation_mode` now defaults to
  `keyspace` in the config itself (go-quicbaas#358).** The validator used to
  substitute `keyspace` for an empty value; it no longer does, so an explicit
  empty `default_isolation_mode` is now rejected like any other mode outside
  `allowed_isolation_modes`.

- **A tenant's WebAuthn override is validated when it is written
  (go-quicbaas#368).** Creating or updating a tenant with a malformed
  `settings.webauthn` RP ID or origin is refused with an `ErrInvalidInput`
  error naming the field (REST 400, gRPC `InvalidArgument`), held to the same
  rules as the global `iam.webauthn` config. Those rules now live in
  `pkg/webauthnrp`, shared by `pkg/config` and `pkg/iam`.
- **A stored bad override fails closed.** The per-tenant WebAuthn factory
  validates the merged relying party before building it and returns
  `*iam.WebAuthnTenantRPError` instead of building a relying party that fails
  every ceremony; an override stored before this release is caught there.

- **The web UI reconciles the session identity before it attaches a bearer
  (go-quicbaas#369).** Previously, when a sibling tab signed in while a request
  was being prepared, the request could go out under the sibling's session and
  its response commit under this tab's previous one. It now goes out under the
  session in effect, and the stale response is discarded. A sibling tab's
  renewal of the same login is still adopted without ending the session.

- **A replaced or revoked PIV certificate can no longer go on resolving the
  account after concurrent binding updates (go-quicbaas#375).** QuicBaaS no
  longer keeps its own legacy-PIV thumbprint index. Both the SPKI thumbprint
  and the legacy certificate digest now resolve through qrdb's own
  certificate-binding index, which is updated in the same write as the user
  record.

- **REST and QUIC `FIDO2().FinishRegistration` report the credential ID.** The
  REST transport finished registration on the IAM WebAuthn route and filled
  `CredentialID` with the user ID; it now posts to
  `POST /api/v1/xkms/fido2/register/finish`, the FIDO2 service gRPC, MCP, Unix
  and embedded already used, and returns the attested credential's ID
  (go-quicbaas#378).

- **WebAuthn relying-party settings changes and login handoffs are now
  race-free.** A relying-party settings change can no longer leave the old RP
  cached when it races a ceremony that is building the tenant's service. Login
  ceremony handoffs are consumed exactly once and expire with the ceremony
  timeout, so abandoned or failed logins no longer accumulate in memory, and
  two concurrent finishes for one challenge cannot both proceed
  (go-quicbaas#384).

- **Vector tests no longer fail in a `vector`-only build.** The
  `pkg/server` index-factory, embedding-provider and lifecycle-seam tests
  require `vector && qrdb_vector`, and the "not compiled" errors in
  `pkg/embedding` and `pkg/server` name both tags (#514).

- **Deleting a role now strips it from every holder in the tenant
  (go-quicbaas#435).** The cascade used to read only the first 1000 users
  listed, so later holders kept the deleted role id. It now pages through
  every user. Users deleted while it runs no longer make it skip a holder:
  each page overlaps the one before, and if that shared user has moved,
  the cascade starts its scan again. A failure partway leaves the role in
  place, and a retry finishes the cascade.
- **The qrdb user and role adapters return exactly the offset a caller asks
  for.** An offset that was not a multiple of the limit used to return the
  whole page holding it, which made a role delete over a qrdb tenant with
  256 or more users loop until it was cancelled.

- **Role sentinels can be told apart (go-quicbaas#449).**
  `errors.Is` compares only the error code, so it treated a duplicate role
  name and a duplicate role id as the same error. It did the same for
  `ErrSystemRoleImmutable` and `ErrReservedRoleName` against any other
  forbidden or invalid-input error. Each sentinel now carries its own typed
  condition. `IsRoleAlreadyExists`, `IsRoleIDAlreadyExists`,
  `IsSystemRoleImmutable` and `IsReservedRoleName` each match only their own
  error. The code a client receives is unchanged.
- **Audit event IDs no longer fall back to a timestamp (go-quicbaas#450).**
  The audit store saves events under this ID, so two events with the same
  timestamp ID could overwrite each other. A CSPRNG failure now returns
  `AuditLogIDGenerationError` before any change is made. Admin assignment
  create/update/delete and impersonation start/end/record operations fail
  rather than run without an audit record.
  `BuildAuditEventForImpersonatedOperation` now returns an error as well.
- **Tenant barrier help shows the right command (go-quicbaas#228).** The
  examples said `quicbaas tenant barrier ...`, but the command is
  `quicbaas iam tenant barrier ...`. A test now checks that every example
  resolves through the real CLI root.

- **Audit log IDs are unique by construction (#450).** An ID is still
  `audit_` followed by 32 hex digits, now an 8-byte timestamp that never
  repeats within a process (one past the last value when the clock has not
  advanced or has stepped back) plus 8 random bytes from `xkms.Rand` that
  separate processes. Uniqueness within a process no longer depends on the
  random bytes or the clock. A CSPRNG failure is still refused with
  `AuditLogIDGenerationError` (#449), so no audited action proceeds without
  an ID. `MemoryAuditStorage.SaveEvent` now rejects an ID it already holds
  with `ErrAuditEventExists` instead of overwriting the record. An audit log
  ID addresses records; it is not a capability, and reading one still needs
  `audit:read` and the record's tenant scope.

- **Two context-propagation tests in `pkg/service` can now fail
  (go-quicbaas#508).** `TestSecretsService_GetSecret_ContextTimeout` asserts
  `context.DeadlineExceeded`, and its mock's fallback returns an error that
  names the missing propagation. `TestDistributedSearch_ContextCanceled` uses
  a coordinator timeout longer than the shard delay, so only the caller's
  cancellation can end the search, and it asserts the typed timeout error.
- **`TestBootOrder_CARunsAfterStandaloneNodeInit` checks only boot order
  (go-quicbaas#408).** A failure of `initialize()` before the CA seam is now
  reported as an infrastructure failure, with the real error. The test also
  turns off the embedded node's REST, gRPC and MCP listeners, so it binds no
  port and cannot collide with other jobs on a shared CI host.

- **The TypeScript SDK's REST client no longer rounds 64-bit ids.** Every
  REST response body is parsed with `parseJSONPreservingLargeIntegers`, which
  now decides by member name: an integer past 2^53 under `id`, `ids`, `*_id`,
  `*_ids`, `*Id`, `*Ids`, `*ID` or `*IDs` arrives as its exact decimal
  string, and an integer under any other key (a `time.UnixNano` timestamp, a
  size, a counter) stays a `number`. A bare top-level integer is kept exact.
  `RAGDocument.id` (new `RAGDocumentID`) and `PlacementNodeInfo.lease_id` are
  now `number | string`, and the RAG document methods accept either; before
  this, deleting or reindexing a RAG document whose hashed id exceeded 2^53
  addressed an id the server never issued. The rule is documented in
  `docs/multiprotocol-api/api.md`.

- **gRPC integer fields no longer wrap silently (go-quicbaas#559).** Every
  `int` to `int32` narrowing in `pkg/api/grpc` is now checked. Some
  examples: list limits, counts and totals, secret retention, channel
  sizes, lease renewals, backup code counts, DEK warning thresholds,
  rebalance shard counts and ceremony share indexes. A client request value
  outside the int32 range is rejected as invalid input before the RPC is
  sent. A server value that does not fit its wire field now returns
  `codes.Internal` with the field name, instead of a wrapped number. DEK
  re-encryption progress counts and the time estimate still saturate at
  the int32 maximum, and this is now documented.
- **gRPC trace spans record entity IDs correctly.** An entity ID is a
  uint64 and is now recorded as its decimal string. Before, IDs above
  MaxInt64 were recorded as negative numbers, and some spans recorded an
  empty string.

- **Lint suppressions outside the API, server, IAM, security and service
  packages are replaced by fixes (go-quicbaas#559, slice A).** 82 of 94
  `//nolint` directives are gone. Behaviour changes that come with them:
  - The Go code chunker no longer fails on every declaration with a doc
    comment, and the comment appears once per chunk.
  - The RAG file watcher rejects a malformed exclude glob at construction.
  - `Stop` reports a failed close of the underlying notifier.
  - Pipeline retry jitter is drawn from `crypto/rand`.
  - SDK transports refuse values too large for the wire field instead of
    truncating them.
  - The scheduler refuses an execution timestamp before the epoch.
  - Triage records a stale disposition label it could not remove on the
    job audit trail.

  The 12 directives that remain are false positives that a fix would only
  make worse: gosec G101 on token-named constants that are not credentials,
  `bodyclose` on `websocket.Dial`, and G301 on a fixture directory other
  containers must read.

- **MCP tools refuse whole-number arguments they cannot hold (#559).** A
  limit, offset, threshold, page size, version, dimension or similar
  argument that is negative, NaN, or too large for the request field was
  narrowed by a bare cast, wrapping to a wrong value. It is now refused as
  invalid input (`invalid <argument>`, `MCPInvalidInput`), with the `conv`
  range error as the cause. List page caps (KMS keys, DEKs, vector listing)
  still saturate at the cap, as documented. A KMS key version the response
  cannot hold is reported as an internal error instead of a wrong version.
  `conv.SafeFloat64ToUint64` is new. No lint suppression directive remains
  in `pkg/api/mcp`.

- **The service layer no longer suppresses linter findings; it fixes them
  (go-quicbaas#559).** Integer conversions in `pkg/service` are now checked or
  saturating instead of wrapping. As a result:
  - a KV read timeout too large for a duration is rejected as invalid input;
  - secret versions beyond the platform `int` are rejected as invalid input;
  - a negative key or secret version reported by a backend is an internal
    error rather than a huge unsigned number;
  - list, backup and time-series page sizes and limits beyond `int` mean "all"
    instead of wrapping negative, which used to panic or return nothing;
  - out-of-range time-series entity IDs read as absent.

  One justified `//nolint` remains in `pkg/service`: G101 on an environment
  variable name.

- **REST responses refuse server numbers they cannot hold (#559).** A
  count, total, version, size, uptime or shard count that did not fit the
  REST response field was narrowed by a bare cast and reported as a wrong,
  often negative, value. It is now a sanitized internal error (500), with
  the `conv` range error kept as the internal cause. A vector cluster total that
  would wrap `uint64` is refused the same way. Cache size gauges still
  saturate at the field's maximum, as documented. A negative transaction
  compare version and a vector namespace dimension beyond `uint32` are
  refused as invalid input (400) instead of wrapping.
  `conv.SafeSecondsToDuration` is new.
- **MCP secrets watch and integer parameters are range checked (#559).**
  The secrets watch `timeout_seconds` and integer parameters given as
  floats are refused when out of range instead of wrapping. MCP and prompt
  record ids hash through the shared `id.HashString` helper instead of
  discarding the `hash.Hash.Write` result.
- No lint suppression directive remains in `pkg/api/rest`. The secrets
  watch REST client and the session events stream test now close
  response bodies where the close is visible, and a failed status check
  no longer leaks the body.

- **gRPC vector handlers no longer panic on out-of-range values
  (go-quicbaas#559).** A request value outside its range returns
  `codes.InvalidArgument`. A service value that does not fit its wire field
  returns `codes.Internal` with the field name.
- **gRPC handlers no longer swallow conversion errors.** An unknown
  algorithm, a YAML encoding failure or a role lookup failure is now
  returned to the caller. No default algorithm is substituted.
- **gRPC embedding, backup, timeseries, entity-type, dynamic-secret and
  worker-image responses are range-checked.** A count, size or port that
  does not fit its wire field returns `codes.Internal` with the field
  name, instead of a wrapped or clamped number. A negative `ListBackups`
  limit is rejected as invalid input.
- **gRPC watch streams reject unknown event types.** An event type the
  wire format does not define now fails the stream with `codes.Internal`,
  instead of being sent as a different type.

- **Transaction validation errors name the right field (#559).** A REST
  transaction validation error built the field name from the index with
  `string(rune(i))`, so `compare[3].id` came out as `compare[\x03].id`
  and index 12 as a form feed. The index of `compare`, `success` and
  `failure` entries is now written in decimal.

- **The frontend build is reproducible (go-quicbaas#664).** `make
  build-frontend` installs with `npm ci` from the tracked
  `cmd/quicbaas/frontend/package-lock.json` and never rewrites it. Before,
  it ran `npm install` with the lock excluded. The build root mirrors the
  repository layout, so the lock's `file:../../../sdk/typescript`
  dependencies resolve outside the checkout. Its suffix is a hash of the
  checkout path, so concurrent worktrees no longer share one build
  directory. `make test-frontend` now runs a new `make install-frontend`
  first, so it works in a fresh checkout. The dead `_build-frontend` target
  is removed, and the tracked SDK and frontend `dist/` trees are regenerated
  from current source.

- **Listing another tenant's fleet nodes is refused, not answered empty
  (go-quicbaas#680).** The orchestration service checks the requested tenant
  against the caller's own before it scans the registry. Previously the store
  scanned the caller's keyspace, found nothing, and the listing returned an
  empty fleet with 200. The caller now gets 403 on REST and QUIC,
  `PermissionDenied` on gRPC and Unix, and the typed forbidden error on MCP and
  the embedded transport. The system tenant gets no cross-tenant lift. A store
  whose scan denies the prefix (go-qrdb#648) surfaces as the same forbidden
  error.

- **The gRPC heartbeat no longer drops the node's observation.**
  `FleetNodeHeartbeatRequest` now carries `FleetNodeObservation` (backends,
  capacity, signing agents and relay, images, device telemetry, host metrics).
  `*_reported` flags keep an empty list distinct from an absent one. The Go
  SDK sends the observation on every transport. Its MCP heartbeat now reaches
  `quicbaas_fleet_heartbeat`; it used to call a tool name that does not exist.

- **A turn's tool use is now in its content (go-quicbaas#799).** Two backends
  used to drop every block that was not text: the stream-json CLI and codex
  `exec --json`. Those backends now keep `tool_use`, `tool_result` and
  `thinking` blocks. Each kept block carries its tool name, tool-use id, error
  flag and byte size, but never its payload. A block that cannot be decoded
  becomes an `unreadable` block, and the text around it is kept. The new
  `ContentBlock` fields cross the remote_acp and orchestrator gRPC wires.

- **gRPC and QUIC authorize `EmbeddingService` (go-quicbaas#819).** gRPC
  denied every embedding RPC because none was mapped to a permission. Each RPC
  now requires the verb REST and MCP already apply to the same operation:
  generation and cache clearing require `embedding:embed`; provider listing and
  inspection, default-provider selection and cache statistics require
  `embedding:list_models`.

- **Sessions bound to no job are now concluded once they go quiet
  (go-quicbaas#843).** Reconciliation used to end a session only through its
  job, so a session with no job stayed open forever. The maintenance sweep now
  concludes a session with no job once it has been quiet past the longest job
  idle bound, with reason `session_idle` and evidence such as `session has
  been quiet for 59h55m0s, past the idle bound of 3h0m0s, and is bound to no
  job`. A session is kept if its record carries the new persisted `keep`
  marker, if it is the node's lead session, or if its record shows a turn in
  flight. The sweep reads the stored record again before it writes the
  ending, so a session whose record shows a prompt, a keep mark or a job
  binding written in the meantime is not concluded. A prompt still running
  is not yet on the record, so a sweep during that turn can still conclude
  the session. Older records that carry a project name in `project_id`
  reconcile the same way.

- **The idle sweep reclaims ordinary job-less sessions (go-quicbaas#843).**
  A spawned session's durable record said `active` from spawn until it
  ended, and the sweep spares an active session, so a job-less session that
  was not kept was never reclaimed however long it sat quiet. The record now
  says `active` only while a turn runs: a session is spawned `idle`, each
  turn marks it `active` and marks it `idle` again when it ends, whether the
  turn succeeded, failed or was cancelled. A closed, errored or resumable
  record keeps its status. Session listings and status now report `idle`
  for an open session with no turn in flight.

- **A triage nudge that arrives while the project is already being triaged
  is no longer dropped (go-quicbaas#894).** Previously the nudge lost the
  project's triage lease and was discarded, so an issue opened after the run
  in flight had listed waited for the periodic sweep. The losing nudge now
  leaves one durable rerun mark per project in the tenant's SDLC store
  (`sdlc_triage_rerun`). The run takes the mark before it lists, and again
  after it cleans up; a mark taken at cleanup sends the same job round to
  list again, at most 3 extra times. Past that bound the mark stays for the
  next nudge or sweep. A mark that cannot be written is returned as
  `TriageRerunUnrecordedError`.

- **A triage needs-info verdict must ask a question, and a duplicate must
  share something with what it duplicates (go-quicbaas#1135).** A needs-info
  reply now asks its questions on `SDLC-TRIAGE-QUESTION:` lines (at most
  five, each cut to 300 characters), and the posted comment lists them
  numbered. A needs-info reply with no question, such as a summary of the
  issue under "What is missing:", is set aside as unusable and asked again,
  with the existing retry bound, instead of parking a well-scoped issue that
  nobody can answer. A duplicate verdict is set aside when the two issues
  name no file path or backticked identifier in common. The hidden verdict
  marker now also records `model=` (the model the triage session reported,
  `unknown` when none) and `prompt=` (`TriagePromptRevision`, a hash prefix
  of the prompt text that a test pins), so mis-triage can be counted per
  model and prompt. Comments posted before the change still parse.

- **The Software Factory worker image carries the C headers portfolio cgo
  dependencies include (go-quicbaas#1164).** `libssl-dev` (go-tpm-tools' TPM
  simulator, `openssl/aes.h`) and `libusb-1.0-0-dev` (go-xkms `xkey`) join
  `build-essential`, so go-xkms `make lint` typechecks in a lane and in
  `lane-verify`. A new image probe compiles and runs a cgo program including
  both headers.

- **SDLC version guards are decided by the store (go-quicbaas#1273).**
  `pkg/sdlc` no longer guards bindings, deliveries, train entries and train
  ledgers with the qrdb DAO's conditional save, which read the version and
  wrote in a separate step, so concurrent writers holding the same version
  all succeeded and every write but the last was lost. A create now lands
  only through `PutIfAbsent` and an edit only through `CompareAndSwap` over
  the bytes the writer read: exactly one contender wins and the rest get
  `VersionConflictError`. `PutDelivery` and `PutBinding` re-read and retry
  when they lose, so concurrent replacements each get their own version. A
  tenant store without atomic writes is refused with a `BackendError`
  carrying the new `ErrGuardedWriteUnsupported`. Records keep their key
  layout and JSON encoding, so existing data reads back unchanged.

- **SDLC deletes remove only the record they checked (go-quicbaas#1273).**
  Deleting a binding, merge-train entry, reviewer override (one or all of a
  project's) or issue cluster read the record, checked it was the right one,
  then deleted the key without a guard, so a write landing between the read
  and the delete was erased although it had been acknowledged. Each delete
  now goes through `CompareAndDelete` over the bytes it read. A record
  changed after that read is kept and the delete returns
  `VersionConflictError`; a cluster copy re-filed into a newer cluster is left
  to it; a record another delete already removed counts as deleted. A tenant
  store without atomic deletes is refused with a `BackendError` carrying
  `ErrGuardedWriteUnsupported`.

- **A reviewer override set during an unbind no longer reaches the next
  binding (go-quicbaas#1273).** Setting an override checked the project's
  binding, then wrote the override; unbinding deleted the binding, then
  cleared the overrides. An override whose check passed before an unbind and
  whose write landed after it survived, and the project's next binding
  silently ran its reviews with it. A binding now carries an `epoch` the
  store draws when the project is bound and keeps across updates. Each
  override records the epoch it was set under, and reviewer selection ignores
  an override whose epoch is not the current binding's.

- **A PIV activation whose user write landed keeps its login factor
  (go-quicbaas#1275).** When the user update reported failure but had
  committed (a lost response or a timeout), the activation revoked the
  certificate's new mTLS login factor. That left an active, certificate-bound
  user with a spent invite and no usable login, and no further activation
  could repair it because the user was no longer pending. The activation now
  re-reads the persisted user, detached from the request's cancellation and
  bounded, and succeeds if the user is active and bound to the certificate.
  Only an update that did not land, or a re-read that fails, revokes the
  factor. The FIDO2 activation's reconcile re-read uses the same bounded,
  detached read.

- **The MCP `StartJob` tool now reports the right start time
  (go-quicbaas#1280).** It used to read the nanosecond timestamp as seconds,
  which gave a date far in the future. The time is now rendered in UTC to the
  nanosecond.
- **A stream-json turn with a tool block that cannot be decoded now reports
  an unknown tool census (go-quicbaas#1280).** Before, it reported a count
  that left that call out.
- **Go SDK content blocks now keep their tool metadata (go-quicbaas#1280).**
  `PromptContentBlock` and `InferenceContentBlock` carry `tool_name`,
  `tool_use_id`, `is_error` and `bytes` across the embedded, gRPC, JSON and
  MCP transports.
- **The TypeScript SDK's unpaged MCP listings now return every item
  (go-quicbaas#1280).** `listJobs`, `listSessions`, `listFleetNodes` and
  `listWorkflows` follow `next_offset` to the last page. `listWorkflowsPage`
  now passes `project_id` and `mode` to the tool, and MCP sessions keep their
  `agent_id`.

- **gRPC streaming reads report service errors (go-quicbaas#1284).**
  `List`, `Query`, `ScanIndex` and `TimeSeriesQuery` used to log a failed
  service call and still end the stream with OK, often after sending no rows.
  A gRPC caller could not tell "no rows" from "the server failed". These
  calls now end with a non-OK status. Rows streamed before the failure are
  still delivered. Request errors (not found, invalid input, unauthorized,
  forbidden, conflict) keep their message. Every other error class keeps its
  status code, but its message is replaced by "the request could not be
  completed", the same rule REST applies, and the cause is logged on the
  server.

- **A disconnecting client can no longer crash the server with "send on
  closed channel" (go-quicbaas#1284).** The gRPC PEP `Subscribe` handler
  closed the updates channel on return while the policy service goroutine
  could still be sending on it. The handler now leaves the channel to its
  sender, and it cancels the context it passes to the service so the service
  goroutine always exits. The WebSocket MQTT, STOMP and AMQP handlers had the
  same defect: they closed their delivery channel while a hub publish, which
  runs subscriber callbacks outside the hub lock, could still be sending on
  it. They no longer close it.

- **Query results and query errors are no longer lost to a stream race
  (go-quicbaas#1284).** The query service closes its result channel before it
  returns, and several callers treated that closed channel as success.
  - REST `GET /api/v1/query/...` could return an empty list in place of a
    buffered result. It could also answer HTTP 200 for a failed query.
  - REST `POST /api/v1/query/range` answered HTTP 200 for a failed scan.
  - The embedded transport, which also serves QUIC and Unix, returned success
    for a failed List, Query, ScanIndex or TimeSeriesQuery stream.
  - The MCP `quicbaas_query` and `quicbaas_scan_index` tools closed the
    service's channel a second time and panicked.

  Every caller now waits for the service's verdict once the channel closes.
  The gRPC List, Query and ScanIndex methods still log a service error and
  report success. That is left for a follow-up.

- **The worker-image refresher now binds each tenant it acts for
  (go-quicbaas#1310).** Every pass bound only the orchestration tenant key,
  so the tenant-scoped agent catalog refused each call with "no tenant is
  bound to the request" and the pass skipped every tenant. The refresher and
  its smoke now bind go-qrdb's tenant key as well when they read bindings and
  catalogs, check the fleet, repoint agents and spawn the smoke session. A
  tenant whose catalog cannot be read is still reported as skipped and the
  pass carries on to the next tenant. No system-tenant lift was added.

- **Building the same metric concurrently no longer panics
  (go-quicbaas#1313).** `NewCounter`, `NewGauge` and `NewHistogram` in
  `pkg/util/metrics` checked the metric cache and registered the collector
  under separate locks, so two callers that missed the cache together both
  registered and the second panicked with `duplicate metrics collector
  registration attempted`. All six constructors now share one helper that
  re-checks the cache and registers under a single write lock, so every
  caller gets the same collector. Metric names, the registry and the
  wrong-type cache eviction are unchanged.

- **Catalog storage benchmarks build valid paths (go-quicbaas#1316).**
  `BenchmarkPebbleStoragePutEntry` and `BenchmarkPebbleStorageGetEntry`
  built keys with `string(rune(i))`, which appends control characters,
  spaces or slashes, so `PutEntry` refused them with `PATH_INVALID`. The keys
  now use the decimal index. `BenchmarkBatchProcessor_ImportUsers` gets the
  same fix for its generated email addresses.

- **The integration suites now authenticate their data-plane calls
  (go-quicbaas#1317).** The api/grpc, api/rest batch and shard-header, and
  batch suites dialled with server trust only and sent no bearer. The server
  correctly refused every entity and batch call as unauthenticated within
  milliseconds. The suites now act as a provisioned tenant user whose only
  role holds `kv:get`, `kv:put`, `kv:delete`, `kv:list`, `kv:range` and
  `batch:execute`, carried as a bearer on gRPC and REST. No server
  authorization check changed. A unit test in `pkg/api/grpc` pins that role
  to the interceptor's method mapping: it must admit every data-plane RPC and
  still be denied an admin RPC.

- **The FIDO2 login integration tests pass a WebAuthn origin (go-quicbaas#1320).**
  go-xkms's software authenticator refuses a ceremony without an origin, so
  passkey registration and assertion in `test/integration/login` failed before
  the server saw them. Every ceremony in the suite now uses `https://localhost`,
  which the integration server's relying party accepts.

- **An expired request context on a REST list or query is a `408`, never an
  empty `200` (go-quicbaas#1326).** When the service call returned no page
  and no error after the request context had expired, the handler picked at
  random between the empty result and the timeout, and could answer `200`
  with an empty page. It now answers `408`. A page or a service error that is
  already available still wins over the timeout, in that order. This covers
  the entity list and query handlers and the KV list handler.

- **An expired request context on a REST range query is a `408`, never an
  empty `200` (go-quicbaas#1326).** The range query handler (`ScanIndex`)
  picked at random between the call's verdict and the expired context, so it
  could answer `200` with no results, turn a service error into a `408`, or
  drop pages it had already received. It now answers `408` only when the
  call was still running at expiry or returned nothing after it. A service
  error still wins, and pages received before a clean completion are
  returned with `200`.

- **A CLI agent that exits mid-prompt reports its exit, not "file already
  closed" (go-quicbaas#1329).** The session supervisor of a persistent
  stream-json CLI agent reaped the process as soon as it exited, and
  `exec.Cmd.Wait` closed the stdout pipe while the stream reader was still
  draining it, so the prompt failed with the untyped `read |0: file already
  closed` and lost the agent's last output. The agent's stdout is now a pipe
  the backend owns and only the stream reader closes, so a prompt sees every
  record the agent wrote: an `is_error` result still reports `ErrStreamJSON`,
  and a stream that ends without a result reports
  `ErrStreamJSONProcessExited` with the exit code and stderr tail.
- **A CLI agent that exits behind unread output is still reaped
  (go-quicbaas#1329).** The supervisor reaps the agent the moment it exits
  instead of waiting for its stdout to be drained, so a prompt that timed out
  with the reader's buffer full no longer leaves the process unreaped, the
  session active, and `ProcessExitObserver` never called. The output the
  agent left stays readable to the end of the stream.

- **A closed CLI agent session no longer leaks its stream reader
  (go-quicbaas#1329).** When a persistent CLI session was closed while its
  stdout reader was waiting on a full record buffer that nobody would drain
  again, the reader goroutine blocked forever, holding its scanner buffer and
  every buffered record. Closing the session now stops the reader, which
  ends with `SessionClosedError`. While the session is open, the reader
  still waits for the consumer and never drops a record.

- **`messaging.Client.GetChannelStats` works over MCP (go-quicbaas#1352).**
  The SDK MCP transport refused it, so `quicbaas msg channel-info` and
  `quicbaas msg list-subscriptions --channel` always failed with
  `--transport mcp`. The server now registers `quicbaas_msg_channel_stats`,
  which requires `messaging:stats` as the REST route and the gRPC method do,
  and refuses an unknown channel with a NotFound code. The SDK request type is
  exported as `messaging.GetChannelStatsRequest`.

- **`make test-sdk-go`, `make test-sdk-go-coverage` and `make coverage` fail
  when their package list cannot be built.** They passed
  `$(go list ... | grep -v ...)` straight to `go test`, so a failing `go list`
  (a broken `go.mod`, a package that does not load) left an empty argument
  list, and `go test` with no packages tests only the current directory and
  can pass. Each now builds the list first and exits non-zero, naming the
  target, when `go list` fails or the filter leaves nothing.
  `make check-package-targets` drives all three with a failing and an empty
  `go list`.

- **`make coverage-<package>` now fails when the package's tests fail.** It
  used to write the report after a failing `go test` and exit 0. The report
  step itself now fails the target when `go tool cover` cannot write the HTML,
  and `make coverage-sdk-go-<package>` accepts an absolute `COVERAGE_DIR`.
  `make check-package-targets` runs every per-package target (`test-`,
  `bench-`, `coverage-` and their `sdk-go-` forms) with failing tests and
  fails if any of them exits 0.
- **`make integration-test-agents` reports the test result, not `tee`'s.** The
  run is piped through `tee`, so the target took `tee`'s exit status and
  passed whatever the tests did.

- **The production preset no longer advertises `0.0.0.0` as its Raft address
  (go-quicbaas#185).** `config.ProductionConfig` set `raft.raft_address` to
  `0.0.0.0:63000`, an address no peer can dial. It now carries only the port,
  `:63000`; the operator supplies the host with `raft.raft_address`
  (`--raft-address`), and until then validation refuses the config with
  `RaftAdvertisedHostError`, whose message names that key and flag. The
  validator now keeps that typed error as the cause of the
  `raft.listen_address` failure, so callers can match it with `errors.As`.

### Security

- **An authenticated caller with an empty tenant is not the system tenant
  (go-quicbaas#348).** Only a principal bound to the system tenant id itself
  (`auth.IsSystemSubject`) acts as system. The per-tenant barrier gates now
  refuse an authenticated empty-tenant caller with `ErrForbidden`, so it can
  no longer read every tenant's barrier status. The embedded transport's IAM
  admin and account-reservation verbs refuse a bound empty-tenant subject with
  `PermissionDeniedError` instead of letting it keep whatever tenant it named.
  An unbound in-process context (the embedding host, no subject) keeps its
  access.

- **The forge token no longer reaches a host's disk (go-quicbaas#899).**
  Previously it was written beside the workspace spec under the executing
  host's projects root and bind-mounted into the container. The spec
  directory now holds only `workspace.json`, and a spec that names a token
  file is refused. The daemon delivers the token per session, over exec
  stdin, to `/run/quicbaas/credentials/forge-token`: mode `0400` on a 1 MiB
  tmpfs, owned by the container's user. It is removed on every session
  close, and a failed removal is logged and audited as `forge_credential`
  with no secret in it. The token goes with the container on reap. Anything
  in a worker image that read `/run/quicbaas/workspace/forge-token` should
  follow the spec's `forge_token_file`, which now names the new path.
  Per-job, expiring forge tokens are not yet possible; that needs a
  forge-side capability.

- **The system tenant gets no lift on the account, agent catalog, cost
  settings and spend policy services (go-quicbaas#1150).** A request's
  `tenant_id` now resolves through `tenantctx.Target`: a caller names only
  its own tenant, and the system tenant naming another tenant is refused
  (`TenantTargetDeniedError`; REST 403, gRPC `PermissionDenied`), as is a
  caller with no tenant. Embedded SDK callers acting for a tenant name it
  with `transport.ContextWithTenant`.
- **gRPC IAM, federation, project and session servers confine
  `tenant_id` to the caller's own tenant (go-quicbaas#1150).** Each
  tenant-scoped method checks the requested tenant before the service is
  reached; another tenant, the system tenant and a tenantless caller get
  `PermissionDenied`. Federated login begin, invite activation and tenant
  provisioning are unchanged.

- **A REST IAM path names only the caller's own tenant (go-quicbaas#1150).**
  The tenant-scoped IAM routes under `/api/v1/tenants/{tenant_id}/` used the
  path's tenant as given. These are apps, federation provider administration
  and account links, GDPR, MFA, policies, roles, sessions, users and WebAuthn
  credentials. They now resolve it through `tenantctx.Target`. A caller of
  another tenant, the system tenant and a tenantless request get `403`.
- **gRPC session event reads are confined the same way.**
  `SubscribeSessionEvents` and `GetSessionConversation` return
  `PermissionDenied` for a `tenant_id` that is not the caller's. An omitted
  `tenant_id` on `GetSessionConversation` now reads the caller's own
  conversation instead of the system tenant's.

- **App and MFA objects are looked up inside the caller's tenant
  (go-quicbaas#1312).** The handlers checked that a request named the
  caller's own tenant, then fetched the object by its id alone. This
  affected app get, update, delete and secret rotation, and MFA enrollment
  complete and cancel and challenge verify. A caller could therefore reach
  another tenant's app or MFA record by its id. These verbs now look the
  object up inside the resolved tenant on REST, gRPC, MCP (MFA) and the
  service layer (apps). REST also binds an MFA record to the URL's user.
  Another tenant's object answers the same not-found as a missing one.
- **Cancelling an unknown MFA enrollment id now answers not-found** instead
  of succeeding.

- **App and MFA verbs honour a request's tenant id only for the caller's own
  tenant (go-quicbaas#1312).** The service layer's app register and list, the
  embedded transport's app register, list, get and delete, and the MCP and
  gRPC MFA verbs that take a tenant id (begin enrollment, status, disable,
  begin challenge, backup codes, and gRPC verify code) used the request's
  tenant id unchecked. A caller could therefore register or list apps in, or
  enroll, read, disable or mint backup codes for a user of, another tenant.
  These verbs now refuse a tenant id that is not the caller's own; the
  system tenant gets no lift. The embedded app get and delete also look the
  client up inside the caller's tenant.

## [0.14.0-alpha] - 2026-10-02

go-trusted-platform v0.2.0-alpha upstream step U3. Highlights: service registry,
workload placement engine, RFC 9334 attestation Verifier, go-xkms
v0.49.0-alpha / go-qrdb v0.30.1-alpha / go-quicraft v0.15.0-alpha, and tenant
isolation that fails closed on every transport (pkg/tenantctx; go-qrdb v0.28
strict certificate and audit confinement). BREAKING changes are marked below.

- **go-qrdb v0.30.1-alpha** (patch over v0.30.0): a shard is handed out only
  once it can serve a linearizable read; `NewClusteredNode` blocks until a
  quorum has elected and committed. No go-quicbaas change.
- **go-qrdb v0.31.0-alpha is not adopted in this release.** It compiles (vet
  clean on every tag set; MVS selects go-quicraft v0.16.0 and go-truststrap
  v0.4.0-alpha), but its third-party updates bring go-chi v5.3.2, which also
  registers the HTTP `QUERY` method on all-method routes:
  `TestRouteSurfaceParity` reports new `QUERY /api/v1/metrics`,
  `QUERY /api/v1/metrics/` and `QUERY /ui/*` routes. Whether those routes may
  answer `QUERY` is a surface decision, not a golden refresh; it is left to
  the next go-quicbaas release.

Stack: go-xkms v0.49.0-alpha (go-xkms#1388, merge train #1383, #1387),
go-qrdb v0.30.1-alpha, go-quicraft v0.15.0-alpha (hold lifted: go-qrdb#566 is
resolved in go-qrdb v0.25.1).

### Added

- **Service registry on every transport (go-quicbaas#1143, handbook 13 G9).**
  `client.Registry()` (also `ClusterMgmt().Registry()`) registers, renews,
  deregisters, resolves and watches lease-based service-instance endpoints over
  gRPC, Unix, REST, QUIC, MCP and the embedded transport, served by the new
  `RegistryService` (`quicbaas.registry.v1`, `/api/v1/registry/*`,
  `quicbaas_registry_*` tools) and the `quicbaas registry` CLI. `Resolve`
  returns the revision it read at and `Watch` starts from a revision, so a
  watcher sees every change exactly once; the SDK resumes a dropped watch from
  the next undelivered revision. New permissions `service_registry:register`
  and `service_registry:read`. Docs: `docs/service-registry/`.
- Workload placement in the scheduler (go-quicbaas#1143; handbook doc 00 §R,
  L1 amendment 2026-10-01): `pkg/scheduler/placement` filters and scores
  caller-supplied node facts (abstract capacities and opaque labels) by label
  constraints, capacity, affinity, anti-affinity and topology spread, with
  bin-pack and spread strategies, and records the decision in one guarded
  go-qrdb transaction, so concurrent placements never overcommit a node.
  Node facts live on qrdb leases; cordon and drain are supported. Reached as
  `Async().Scheduler()` `RegisterNode`, `RenewNode`, `DeregisterNode`,
  `GetNode`, `ListNodes`, `CordonNode`, `UncordonNode`, `DrainNode`, `Place`,
  `Release`, `GetPlacement`, `ListPlacements` on REST, QUIC, gRPC, Unix, MCP
  and embedded; CLI `quicbaas scheduler node …` / `placement …`; TypeScript
  `scheduler.registerNode` … `listPlacements`. New permission family
  `placement:read|place|manage`.
- The attestation **Verifier** (go-quicbaas#1143; handbook doc 00 §R and
  13 G10): `Security().Attestation()` gains `PutEndorsement`,
  `ListEndorsements`, `DeleteEndorsement`, `PutReferenceValues`,
  `GetReferenceValues`, `ListReferenceValues`, `DeleteReferenceValues` and
  `AppraiseQuote` on REST, QUIC, gRPC, Unix, MCP and embedded, plus the
  `quicbaas attestation` CLI. Endorsements (`ak-root`, `reference-signer`)
  and signed CoRIM reference values are stored per tenant in qrdb; reference
  values are accepted only under a stored reference-signer — never trusted on
  first use — and re-verified at every appraisal. `AppraiseQuote` checks the
  AK certificate, the quote, an optional event log and the signed PCR
  baseline with go-xkms's evidence primitives and returns an attestation
  result that separates forged evidence (`cryptographic_failure`) from
  absent evidence. New permission `attestation:provision` (Admin).
  `pkg/service/attestationtest` builds real AK, quote and CoRIM fixtures.
  Docs: docs/attestation/.
- `sdk/go/xkms/acme`: the External Account Binding vocabulary go-xkms owns
  (go-quicbaas#1090) -- `EABPurposeAccountBinding`, `EABPurposeEndorse01`,
  `EABPurposeEnroll01`, `EABStatusActive`, `EABStatusUsed`,
  `EABStatusRevoked`, `EABStatusExpired` and `EABDeviceInfo`, aliased so a
  consumer writing bindings through to the ACME EAB store uses go-xkms's
  values rather than copies. The TPM lifecycle and EK credential challenge
  half of #1090 shipped in v0.13.0-alpha.
- `sdk/go/xkms/signserver`: the node-local, sign-only xkms server a
  remote-mode PKCS#11 module signs through, and KMS key-create with PKCS#11
  identity (`ProvisionECKeyPair`, `KeyRequest`), go-xkms#1385.
- `sdk/go/xkms/spiffe`: SPIFFE ID building and validation.
- `sdk/go/xkms/evidence`: the RFC 9334 evidence primitives (TPM2_Quote, AK/EK
  certificates, TCG event logs, TPM2_Certify, IAK/IDevID) and signed CoRIM
  reference values.
- `sdk/go/xkms/ca`: certificate-profile selection -- the `ipsec-vtep` and
  `x509-svid` profiles, name-constrained subordinate CAs and the
  `tp-attestationEvidence` extension.
- `sdk/go/xkms`: the TPM-policy wire types (`TPMPolicy*`, `TPMObjectPolicy*`,
  `TPMAuthorityRotate*`, tenant TPM mode and vTPM) that replace go-xkms's
  removed `Policy*` service; and `ACMEChallengeClient`,
  `ACMEChallengeClientConfig`, `NewACMEChallengeClient` in the SDK root.
- `server.acme.allow_private_challenge_targets` (default `false`): lets ACME
  http-01 and enroll-01 validation reach reserved addresses, for devices that
  enroll from a private network.
- docs/go-sdk/api.md records how to obtain `libxkms_pkcs11.so`: go-xkms does
  not publish it as a release asset, so a consumer builds it from the go-xkms
  tag with `make build-pkcs11-module` (glibc; a musl IKE daemon reaches it
  through `p11-kit`).

### Changed

- **go-qrdb v0.20.6 → v0.30.1-alpha and go-quicraft v0.13.1 → v0.15.0**
  (go-xkms v0.48.0-alpha requires v0.25.1; v0.27 adds durable leases and moves a
  re-put key to its new lease, go-qrdb#581, so re-registering a service
  instance while its old lease is still alive no longer loses the new
  registration when the old lease expires). Absorbed:
  - `Admin().AddMember` takes the replica's Raft member identity. AddNode now
    carries it: `identity` on REST `POST /api/v1/cluster/nodes` (and
    `replacement_identity` on node replace), `identity` (field 4) on gRPC
    `AddNodeRequest`, the `identity` argument of `quicbaas_add_node`. It is
    optional when the cluster has already committed the replica's identity.
  - `secret.NewSecretValue` and `NewLiteralSecretValue` report a sealing
    failure as an error instead of returning a value that reads as empty;
    resolvers and the SDK secret borrow propagate it.
  - quicbaasd defers `secure.WipeAll` on every orderly exit in place of the
    memguard-era `EnablePurge`/`Purge` pair.
  - go-qrdb's unified REST server serves its `/v1/barrier`, `/v1/ceremony`
    and `/v1/init` wire routes itself. quicbaas no longer registers its
    copies on the unified server, where the duplicate made go-qrdb's
    registrar panic and the node fail to boot. The standalone sealed-window
    listener still serves them; `GET /v1/ceremony/officers` (quicbaas's own)
    stays.
  - **Sealed window narrowed with go-qrdb:** rekey, the recovery-key
    generate / delete / status verbs and the barrier officer list are no
    longer reachable while sealed, on any transport. Officer and
    recovery-officer registration are method-qualified (`POST
    /v1/barrier/officers`), and the REST bypass matches with go-qrdb's
    `sealedwindow.RESTEntryMatches`.
  - First boot resumes again after a failure that followed admin creation.
    go-qrdb v0.25 verifies an existing admin by reading it back before it
    treats "username already exists" as success, so the quicbaas user
    adapter implements `firstboot.UserResolver`.
  - Modules may not install router middleware (go-qrdb's registrar refuses
    `Use`); the host-module route probe reports it by name.
  - **Strict tenant confinement (go-qrdb v0.28):** no caller, the system
    tenant included, acts on another tenant's certificates or audit.
    `IssueDeviceIdentity` and fleet `Deploy` issue only in the caller's own
    tenant (`tenantctx.Target`): a request naming another tenant is refused
    with `ErrForbidden` wrapping `*tenantctx.CrossTenantError` (it used to
    override the caller's tenant). Fleet operators deploy into a tenant as
    that tenant. `audit:read:cross` is gone; the dead serial-namespace
    helpers that let the system tenant reach every tenant's certificates are
    deleted.
- **Breaking (SDK):** `sdk/go/xkms/secure` follows go-xkms v0.48: `WipeAll`
  replaces `CatchInterrupt`, `EnablePurge`, `Purge`, `PurgeOrPanic` and
  `NotInitializedError`; `NestedBorrowError` and `EmptyBorrowError` are new.
- **Breaking (SDK):** `cluster.AddNodeRequest` is `{ShardID, NodeID, Address,
  Identity}`. It used to carry only an address and a name, so `AddNode` sent
  shard and node 0 on gRPC, a body REST rejected, and a type the embedded
  transport refused; it now works on gRPC, Unix, REST, QUIC and embedded.
- **Breaking (SDK):** `Client.Discovery()` and `DiscoveryRegistry` are removed.
  The registry used to be composed client-side over raw qrdb lease, KV and watch
  calls with an unauthenticated context tenant; it is now a server-side service
  scoped to the authenticated tenant. Use `Client.Registry()`.
- **Breaking (SDK):** `sdk/go/xkms/luks` follows go-xkms v0.47.0-alpha's
  one-LUKS unification (go-xkms#917, merge train #1383). The TPM sealer is
  built over a `TPMSealUnsealer` (go-xkms's TPM) with a `TPMSealerConfig`
  choosing the storage parent: `SealParentPSRK` (default, platform PCR
  policy, `XKMSTPMTokenType` token) or `SealParentSSRK` (plain PolicyPCR,
  systemd-tpm2 `TPMTokenType` token). `TPMOpener`, `TPMOpenerFunc`,
  `DefaultTPMOpener`, `TPMToken`, `DefaultTPMParentHandle` and
  `ErrTPMInvalidHandle` are gone upstream and from the re-export; new are
  `SealParent`, `ParseSealParent`, `LibExecutor`/`NewLibExecutor`,
  `EnsureKeyringAvailable` and their errors. `sdk/go/xkms.TPMSealPolicy` is
  removed (go-xkms dropped the type).
- A composed node keeps quicbaas's `/api/v1/backups` surface: go-xkms
  v0.47 (go-xkms#728) registers its own node-backup routes on the same
  paths, four of which collide outright (a live qrdb registrar panics on
  them), so the co-hosted xkms module's `/api/v1/backups/` subtree joins
  `XKMSRouteExclusions`.
- **ACME challenge validation refuses reserved addresses by default.** go-xkms
  now validates http-01 and enroll-01 through one SSRF-safe client; set
  `server.acme.allow_private_challenge_targets` where devices are on a
  private network.
- Container attestation binds the PCR read to the signed quote through
  go-xkms's evidence primitives (`ParseQuote`, `VerifyQualifyingData`,
  `VerifyPCRValues`); the local digest recomputation is gone. A quote over
  more than one PCR bank, or over the SHA-1 bank, is now refused as unbound
  rather than accepted. `QuotedPCRDigestMismatchError` carries the go-xkms
  cause instead of a recomputed digest (`Recomputed` is replaced by `Cause`).
- TPM 2.0 key blobs persist through a file-based go-xkms storage backend at
  `seal.tpm2.key_dir` (go-xkms takes TPM key storage only as a
  `storage.Backend`).

### Removed

- `seal.tpm2.platform_policy`: go-xkms always binds the Platform SRK to the
  platform PCR policy (go-xkms#681), so the switch no longer existed upstream.
- `sdk/go`: `ACMERenewalConfig` (go-xkms deleted the unused RenewalService,
  go-xkms#1271).
- `sdk/go/xkms`: the `Policy*` request and response aliases (go-xkms removed
  the policy service for TPM policies).

### Security

- **Tenant isolation fails closed on every transport (go-quicbaas#1150).**
  The services read a go-quicbaas-private tenant key that nothing on the
  unified gRPC server set, treated the empty result as "single-tenant /
  system", and then honoured the tenant a request named, so a tenant caller
  authenticated by go-qrdb reached other tenants' and system data. Services now
  read the tenant go-qrdb's AuthMiddleware binds, through the one helper
  `pkg/tenantctx`; a request with no tenant bound is refused (403 /
  `PermissionDenied`) instead of being read as the system tenant. The legacy
  gRPC/Unix listener's interceptor, the platform-token REST path and the MCP
  upstream projection bind the same central key. `iam.TenantFromContext` and
  `iam.ContextWithTenant` are removed.
- **A caller-supplied tenant is checked (go-quicbaas#1150).** The orchestrator's
  REST `?tenant_id=`, gRPC `tenant_id` and MCP `tenant_id` argument, the
  object-storage `X-Tenant-ID` / `tenant_id` (now enforced in the service, so
  every transport), the hooks' `X-Tenant-ID` (and their team-name-as-tenant
  fallback, removed), the SDLC and agent-catalog `tenant_id` and the scheduler's
  `tenant_id` / `owner_id` / `target_tenant_id` may only name the caller's own
  tenant. Anything else is refused with a typed `tenantctx.CrossTenantError`
  for every caller, the system tenant included. `ErrCrossTenantAccess` now maps
  to `PermissionDenied` on gRPC (it fell through to `Internal`).
- **Scheduler: a cross-tenant create is refused, never answered with nothing
  (go-quicbaas#1150).** `CreateJob` / `ScheduleJob` by a system caller naming
  another tenant returned a nil error and a nil job, which crashed the gRPC
  handler; a tenant caller can no longer file a job in another tenant's
  namespace by `owner_id` or in the system namespace by owner type.
- A tenant can no longer renew or revoke another tenant's registration lease:
  every registration writes a lease-bound ownership mark under its tenant, and
  `Renew`/`Deregister` refuse a lease without one (indistinguishable from a
  missing lease, so IDs cannot be probed).

### Fixed

- `Async().Scheduler()` job methods worked over MCP only: gRPC, Unix and
  embedded had no scheduler handler, and REST/QUIC never substituted `{id}`
  and returned untyped maps. Every transport now maps through
  `scheduler.Dispatch`.
- The gRPC scheduler client dropped `node_affinity` on `CreateJob`.

## [0.13.1-alpha] - 2026-09-29

### Fixed

- The v0.13.0-alpha module could not be downloaded: two frontend test files
  differed only by letter case (`SdlcReviewerProfiles.test.ts` and
  `sdlcReviewerProfiles.test.ts`), and the Go module proxy refuses to zip such a
  tree. The component test is renamed `SdlcReviewerProfiles.component.test.ts`,
  and `make test` now runs `check-case-collisions`, which fails on any two
  tracked paths that differ only by case.

## [0.13.0-alpha] - 2026-09-29

The Software Factory's production-readiness release (go-quicbaas#1123), which
has run the burn-in fleet since 2026-09-23. Pooled provider accounts are
balanced, capped and fail over on a provider limit; fleet agents sign through
a relay over their mTLS link and are placed by load, capacity and image; every
backend reports its usage, and turns are priced, billed and held to spend
limits. Reviewers are named profiles per project. Agent containers no longer
write a credential back: every credential lives in, and rotates in, the
server. Lab host names are gone from the tree, so it passes the public-release
gate (pkg/labstrings).

Stack at release: go-xkms v0.31.0-alpha, go-qrdb v0.20.6-alpha, go-quicraft
v0.13.1-alpha (held; see Changed).

### Upgrade notes

- Redeploy each fleet node with a spec that declares
  `agent.max_concurrent_jobs`; hosts running a hand-written unit can be
  brought under `agent deploy` the same way. A redeploy replaces the unit.

- Upgrade every fleet agent with the server. An agent that predates named
  workspaces reports none; the server closes that session and refuses the
  spawn (`SessionWorkspaceUnsupportedError`) rather than let the checkout land
  inside a container layer.
- Jobs in flight at the upgrade respawn under the new layout, cloning afresh
  from the branch they pushed; nothing unpushed from before the upgrade is
  carried over.
- The KMS signing agent's socket is still bound on the daemon host, so delivery
  and ssh-remote checkouts run only on an agent co-located with the daemon (or
  its in-process backend) until go-quicbaas#1013. Upgrade the co-located agent
  with the server: an older one advertises no signing trait, and signing
  spawns would have nowhere to go.

### Security

- A relayed sign for another tenant, session or key is refused on the control
  plane; the agent refuses an unknown session, another tenant's, one spawned
  with no relay, and a second attach. A dropped relay link is final: signs fail
  typed, with no fallback.

- **Sandboxed agent containers drop every capability and have a pids limit** (#1040).
  Every worker, reviewer and triage container now starts with `--cap-drop ALL`.
  Only `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETGID` and `SETUID` are added back,
  which is what `sudo` and `apk` need. Each container also gets a
  `--pids-limit` (default 4096, counting threads). This covers the embedded
  agent and remote `quicbaas agent serve`, on the CLI, JSON-RPC and exec
  transports, the orchestrator's detached sandbox and the tool container.
  Passwordless `sudo` and a writable rootfs are kept, so root inside a worker
  still installs packages. It no longer holds `NET_RAW`, `MKNOD`, `SETFCAP` or
  the rest of Docker's default set. A caller's `ContainerConfig` cannot widen
  the policy. seccomp and AppArmor defaults stay in force.
  `ContainerSpec.PidsLimit` is measured by `ContainerConfigDigest`.
- Operators configure the policy with `sandbox_cap_add` / `sandbox_pids_limit`
  in the embedded-agent and remote agent configs, or with
  `--sandbox-cap-add` / `--sandbox-pids-limit` (`QUICBAAS_SANDBOX_CAP_ADD` /
  `QUICBAAS_SANDBOX_PIDS_LIMIT` in the agent-daemon unit and image). A policy
  that cannot be applied is refused at startup.
- `make test-worker-image` checks the image under the production flags,
  rendered by the same two calls the spawn makes. It asserts that `sudo apk add`
  works, that root's `CapEff` has no `NET_RAW` or `MKNOD`, and that a fork
  past the pids limit fails cleanly.

- **The daemon refuses to start when first-boot created no administrator.** A
  failed first-boot used to log `First-boot bootstrap failed — no admin
  credential will be created this boot` at WARN and carry on serving: the node
  answered `/health/ready` with 200 while no admin user, no admin assignment and
  no certificate existed, and at `--log-level error` the warning was not even
  printed. IAM initialization now returns a typed `NoAdministratorError` and
  startup aborts before any listener comes up; the message names the cause and
  the cause is reachable with `errors.Is`. A `FirstBootBootstrapError` now
  unwraps to BOTH the `ErrFirstBootBootstrap` sentinel and its cause, which is
  what makes the specific failure (e.g. `ErrNoSPIFFETrustDomain`) legible to a
  program instead of only to a human reading the message. (#57)

- **A count of admin assignments is no longer mistaken for an administrator.**
  First-boot skipped whenever the assignment listing was non-empty, so an
  orphaned grant whose user was deleted, a tenant-scoped administrator, or a
  grant on an account that cannot authenticate all skipped bootstrap for a
  platform nobody could administer. The check now requires a `super_admin`,
  system-scoped grant held by a user who exists and may authenticate, and it
  fails closed when the lookup cannot answer rather than reading "I could not
  check" as "there is nobody". (#57)

- **The first-boot super-admin grant is written last.** PIV binding,
  hardware-factor enrollment and bundle delivery used to run AFTER the grant was
  persisted, so a failure in any of them left the grant behind and the next boot
  read it as completion — serving with an administrator who had no usable
  credential. The grant is now the final step, which is what makes a failed
  bootstrap resumable. A re-entry that can deliver no credential (a CA is
  configured and qrdb's idempotent first-boot reissues nothing) fails with the
  new `AdminBundleNotDeliveredError` instead of completing. Because that one
  cause is NOT resumable — the certificate is already bound and will not be
  reissued, so every restart lands on the same refusal — the refusal withholds
  its "will resume from where it stopped" line for it alone, rather than printing
  that immediately after telling the operator to wipe and re-bootstrap. (#57)

- **A CA-backed node must declare `iam.spiffe_trust_domain`.** That requirement
  already existed — first-boot fails closed without it, because the admin
  certificate would carry no tenant SAN for login to resolve — but the failure
  was swallowed. It now refuses the boot. Existing deployments are unaffected: a
  node that already has an administrator never re-enters first-boot. The
  integration fixtures and the CLI's own ephemeral embedded node declare one
  explicitly. (#57)

- Provisioning a session workspace never follows a link out of the tenant's
  projects subtree: every filesystem operation goes through an `os.Root`
  opened at `<projects_root>/<tenant>`, workspace levels must be directories
  (`WorkspaceLinkError`), and modes are set through a verified handle rather
  than by name, so a link a tenant plants through its own mount — or swaps in
  mid-provision — cannot redirect a chmod, a directory or the forge token.

### Added

- **`Security().Secrets().GetWithBytes` reads a secret without the plaintext
  ever becoming a Go string** (go-quicbaas#954, security-review.md §6).
  `GetWithBytes(ctx, path, field, fn, opts...)` fetches the stored payload
  as bytes, locates `field` without decoding the payload into a map of
  strings, seals the value into protected storage (the qrdb `SecretValue`
  re-exported by `sdk/go/secret`), wipes every intermediate buffer, and
  lends the plaintext to `fn` for the duration of the call only. An empty
  `field` lends the whole stored payload. Served by the gRPC, Unix, REST,
  QUIC and embedded transports. **The MCP transport refuses it** with
  `CodeUnimplemented` before any I/O: MCP delivers tool results as text, so
  the secret would already be an ordinary string inside the MCP client.

- **`sdk/go/xkms` re-exports go-xkms#798's TPM lifecycle and EK credential
  challenge** (go-quicbaas#1090). New aliases: `ProvisioningState`,
  `CredentialChallenge`, `ActivationKey`, `NewCredentialChallenge`,
  `ActivationKeyName`, and the sentinels `ErrTPMClearLockoutRefused`,
  `ErrTPMClearPlatformRefused`, `ErrTPMProvisioningStateRead`,
  `ErrTPMCredentialChallenge`, `ErrTPMEKPublicRequired`,
  `ErrTPMActivationKeyNameRequired`, `ErrTPMActivationKeyCreate`,
  `ErrTPMActivationKeyRequired` and `ErrTPMCredentialChallengeRequired`. The
  verbs `State`, `ClearForReprovision`, `CreateActivationKey` and
  `AnswerCredentialChallenge` arrive through the `TrustedPlatformModule`
  alias.

- A fleet agent on another host can now run delivery and ssh-checkout sessions:
  the KMS-backed signing agent is relayed over the agent's existing mTLS
  AgentRuntime link (`AgentRuntime.SigningRelay`) instead of mounted. The agent
  binds its own socket under `quicbaas agent serve --sockets-root` (derived like
  the server's when unset), whose signers forward each request; the control
  plane answers it from the session's daemon-local agent, so the key never
  leaves the daemon host and `StopSigning` still closes the window. Every relayed
  signature is audited (session, tenant, agent, key fingerprint, SHA-256 of the
  data — never the data). Agents advertise `signing-relay` at registration and
  on every heartbeat (go-quicbaas#1013).

- `quicbaas agent deploy --spec <node>.yaml` deploys from a node spec: the SSH
  target, the control plane, `projects_root`, `worker_images`, and an `agent:`
  section that is exactly the daemon's config schema (`agent.Config`) — so
  capacity, mount roots, backend URLs, the image map and registry, auto-pull,
  sandbox policy and container runtime are all declarable. The deploy renders
  it to `<install-dir>/agent.yaml` and the unit runs `agent serve --config`.
  Flags set on the command line override the spec. The annotated template is
  `deployments/fleet/example.yaml` (go-quicbaas#1022).
- `quicbaas agent serve --config <file>` reads an `agent.Config` YAML file; a
  flag set explicitly on the command line overrides it. `--max-concurrent-jobs`
  declares the host's capacity from the command line.
- `quicbaas agent deploy --preflight` checks a node without changing it: ssh
  and the pinned host key (an algorithm mismatch is named as one), the deploy
  key, systemd --user and lingering, the container runtime and docker group,
  free disk for images and workspaces, the worker images and their
  `AGENT_UID` against the node's uid, and that the node reaches the control
  plane over TLS verified by the deploy's CA, tunnelled through the SSH
  connection. Every failure is a typed error carrying its fix. `agent deploy`
  runs the checks first unless `--skip-preflight`.
- `quicbaas agent stop`, `agent start` and `agent undeploy`. `stop` and
  `undeploy` remove the agent from the fleet registry after stopping it, so a
  stopped node never reads `running`; `undeploy` removes the unit, config,
  binary, identity and credentials and keeps workspaces unless
  `--purge-workspaces`.
- Runbook: `docs/software-factory/fleet.md`.

- `max_concurrent_sessions` on pooled accounts, settable on create and update
  over REST, gRPC, QUIC, MCP, Unix, the SDK and the CLI
  (`--max-concurrent-sessions`). 0 is unmetered. An account at its cap is not
  selected. A pool whose accounts are all capped defers admission, as a spent
  usage window does, and a spawn that loses the race for the last slot is
  requeued uncharged (`accounts_saturated`). `GET
  /agent-accounts/{id}/usage` reports `live_sessions`, counted from the
  session records.
- The live count holds while spawns are in flight. The control plane's
  session counter is also a reservation table, and every resolution reserves
  a slot on the account it selects under a per-tenant lock. Metered and
  unmetered accounts are both reserved; the cap is enforced only where one is
  set. Selection and claim are one decision, because an automatic claim is
  conditional on the count it selected by and re-selects if that count moved.
  So of N concurrent spawns against a cap of one exactly one gets the account,
  and a burst against unmetered accounts spreads across the pool.
  - A reservation is satisfied only by the session record that names it
    (`SessionRecord.ReservationIDs`, carried through the daemon's spawn
    response).
  - A failed resolution or spawn gives it back, and an orphaned reservation
    expires after 15 minutes.
  - Worker daemons reserve against the control plane's table through new
    verbs, `POST/DELETE /api/v1/agent-accounts/{id}/reservations[/{rid}]`.
    The same verbs are on gRPC (`ReserveAccountSession` /
    `ReleaseAccountSession`), MCP and the SDK.
  - The verbs are bound to the authenticated caller's tenant on every
    transport and permissioned `agent_accounts:materialize`.
- A project whose own accounts are all at their cap falls back to the
  tenant-wide pool, as a project whose accounts are all held does.
- Subscription-limit failover. The CLI's structured signals are read first:
  `rate_limit_event` rejected, assistant `error: rate_limit`, and
  `api_error_status: 429`. The result text (`You've hit your session limit ·
  resets 9pm (America/New_York)`) is only a fallback. The verdict crosses
  the daemon wire. The account is held until the stated reset and the refusal
  is recorded in `last_error`. The SDLC runner rolls the worker onto another
  account on the same branch without charging the attempt. When no account is
  free, the task is requeued, uncharged, until the first hold lifts.
- A static-token credential that expires within two minutes is not handed to a
  new session.
- A pool that is entirely cooling down or saturated is audited
  (`pool_exhausted`) and counted
  (`quicbaas_orch_account_pool_exhausted_total`), both at spawn and when
  admission defers a project, once per exhaustion. Limit holds are counted in
  `quicbaas_orch_account_limit_holds_total`.

- Bounded factory metrics (#1058 ruling F7):
  `quicbaas_factory_tokens_total{tenant,project,kind,provider,backend,model,direction}`,
  `quicbaas_factory_cost_micros_total{…,basis=equivalent|billed}` and
  `quicbaas_factory_spend_deferrals_total{tenant,project,axis}`. `model` is a
  name the price table lists or `other`, so the series count cannot grow
  without bound. A spent account pool counts on
  `quicbaas_orch_account_pool_exhausted_total{reason="spent"}`.

- The spend report takes a time range (`from`/`to`, RFC 3339) on every
  transport: REST query parameters, gRPC fields, MCP arguments, the embedded
  transport and the Go and TypeScript SDKs. A tenant or project range is read
  from the ledger's time-indexed quota plane, so its cost follows the range,
  not the history (#1058).
- A tenant-level spend report pro-rates each subscription's monthly fee over
  its range (`subscription_fee_micros`, per account and summed), idle
  subscriptions included. The fee is shown beside the per-turn billed figure,
  never smeared across turns (#1058 ruling F4, #791).
- The Cost page has a range selector (all time, 24 hours, 7 days, 30 days) and
  shows the subscription fees over the range (#1058).

- A spent account is skipped before any selection strategy runs, so
  `least_usage`, `static` and the worker daemon's pool all fail over to a
  sibling with headroom instead of requeueing onto the same refusal. A pool
  whose every account is spent is the typed deferral `AccountsSpentError`
  (`accounts_spent`): refunded, requeued until the first account frees up, and
  never parked (#1058 ruling F6, #781).
- Admission defers a project whose own spend limits, or whose tenant's, are
  spent (axis `project_spend` / `tenant_spend`), with the window's usage in the
  reason and an `orchestration_project:spend_deferred` audit event when the
  deferral starts (#1058 ruling F6).
- The account usage verb carries the spend gate's verdict (`spend`) on every
  transport and in `quicbaas agent account usage`. The worker daemon fails
  over on it (#1058).
- The spend report carries the scope's own limits with live usage — the
  project's at project level, the tenant's at tenant level — and the Cost page
  shows them (#1058).

- Spend windows meter list-price dollars as well as tokens
  (`max_equivalent_micros`), on the priced turns in the window. A spent dollar
  window refuses with the axis named (#791, #1058).
- One `SpendLimits` type is carried by an account, a project and a tenant, and
  each is settable on every transport (REST, gRPC, QUIC, MCP, Unix, the
  embedded, Go and TypeScript SDKs) and the CLI:
  - an account's spend policy — windows and failure breaker —
    (`--spend-window`, `--breaker-*`) (#781);
  - a project's limits (`spend`), replacing the never-enforced
    `token_budget` (#1058);
  - a tenant's own limits, `GET`/`PUT /api/v1/orchestrator/spend-policy`,
    `quicbaas orchestrator spend-policy get|set`, gated on the new
    `spend_policy:write` permission (#1058).
- The project dialog edits spend windows (hours, max tokens, max list-price
  dollars) (#1058).
- Project and tenant limits are stored and validated. A tenant's windows are
  reported against its usage by `spend-policy get`; reporting a project's
  windows, and admission deferral for a spent project or tenant, follow in a
  later change (#1058). An account's windows are enforced at
  credential release as before.

- Turns are priced. `orchestration.pricing` in `quicbaas.yaml` is a price
  table per model, overridable per tenant, with input, output, cache-read and
  cache-write rates per million tokens. Every ledger entry is stamped when it
  is recorded with its list-price equivalent and a `price_ref` naming the
  table entry, so a later price change never re-prices history. A model the
  table does not name is unpriced, never guessed (#791, #1058).
- Accounts carry their billing (`subscription` with an optional monthly fee,
  or `api`), settable on create and update over REST, gRPC, QUIC, MCP, Unix,
  the embedded and Go SDKs, the TypeScript SDK, and the CLI
  (`--billing`, `--monthly-fee`). Every turn carries a billed figure beside
  its equivalent: zero on a subscription, the list price on a metered key,
  and unknown when nobody configured the account (#1058).
- The spend report and the Cost page show both figures on the scope, on every
  project, account and model row, with how complete each is ("at least — N
  turns unpriced"); a breakdown row covering only some of its turns is marked
  `≥`. An unmeasured figure is a dash, never a zero (#1058).
- Every turn is ledgered, local inference included. A turn on no pooled
  account (OpenVINO triage, a review model on Ollama) is recorded against its
  project and tenant and never against an account's allowance. Entries carry
  the job kind, the host, the agent and the turn's duration (#1058).
- The ledger writes project and tenant quota planes, so a project's or a
  tenant's window and every time-ranged read cost what the window is worth
  (#1058).

- Local inference is costed from electricity: `power_watts × turn seconds /
  3.6e6 kWh × electricity_price_per_kwh`. The rate defaults to $0.12/kWh and
  is overridable per tenant. Local price entries carry `power_watts`, and
  `engine_power_watts` covers an engine's unlisted models. An explicit
  per-token rate still wins. A turn with no measured duration is unknown, not
  $0. Entries record their `price_basis` and `energy_mwh`, and every roll-up
  and the Cost page show local energy beside dollars (#1058).
- Runtime cost settings: a tenant's electricity rate and per-engine draws are
  readable and replaceable over REST (`/api/v1/orchestrator/cost-settings`),
  gRPC, MCP, the Go and TypeScript SDKs, the CLI
  (`quicbaas orchestrator cost-settings get|set`) and the Cost page, gated on
  the new `cost_settings:write` permission (#1058).

- sdlc: adopted issues honour the repository's `priority:*` labels — `critical` +600, `high` +300, `low` −300 on top of the blast-radius priority; unlabelled issues rank exactly as before (#1129).

- **The CLI list commands page, sort and search, and say how many records
  there are.** `orchestrator job list`, `orchestrator task list`,
  `orchestrator sessions`, `agent list`, `project list` and
  `agent account list` take `--limit`, `--offset`, `--sort` and `--search`,
  which reach the list endpoints as `limit`, `offset`, `sort` and `q`. `--all`
  follows `next_offset` to the last page. Since #968 every listing answers 25
  records by default, and the CLI printed those 25 with no sign that more
  existed and no way to ask for them. Table and text output now end with
  "Showing N–M of T" and, when there is one, the next page's offset. JSON and
  YAML keep the envelope. One flag set, `pageFlags` in
  `cmd/quicbaas/list_page.go`, serves every command. An unknown `--sort`
  field comes back as the server's 400, reported as an invalid-input error.

- **`session_rotation` project setting: `resume` (default) or `fresh`.** It
  decides what the replacement session keeps when a worker's pooled account
  rotates. `resume` reads the old session's transcript before closing it and
  carries the conversation into the new session's first prompt
  (`sdlc:session_resumed`); `fresh` starts a new conversation told only why it
  is new (`sdlc:session_rolled reason=account_rotated`). A project that never
  set it runs `resume`; a resume whose conversation cannot be read starts fresh
  and says why (`resume_unavailable=`). Set it with `session_rotation` on
  REST, gRPC, QUIC, MCP, Unix and the embedded transport, the Go and
  TypeScript SDKs, `quicbaas project create|update --session-rotation`, and the
  project dialog's "When a Worker's Account Rotates" field (owner ruling,
  2026-09-24).

- A pooled agent account can take its credential from a tenant secret instead
  of holding it inline: `credential_secret_ref` names the secret by its short
  name (e.g. `agents/claude/claude1/oauth_token`), and `credential_secret_file`
  materializes it as a file (e.g. `.codex/auth.json` for the codex reviewer).
  The secret is read in the ACCOUNT's tenant on every spawn and release, so
  writing it rotates the very next spawn with no account write — on a remote
  agent daemon too, because a referenced account's release is marked
  `single_use` and the daemon re-releases it per spawn instead of caching it.
  Exactly one of an inline credential and a reference is accepted; a reference
  is static-token only and must resolve when it is written. A secret that later
  goes missing parks the work uncharged and puts the account in `error` with a
  `last_error` naming the reference. On a remote agent daemon the release
  refusal carries `fault_class: credential_not_found` in its error body, which
  the daemon decodes whole (up to 64 KiB, so a long message cannot cut the
  class off) and rebuilds into the missing-credential fault. Re-applying the
  reference (`account update --credential-secret-ref`) returns the account to
  service. `update --credential-secret-ref` also switches an inline account
  over and destroys its inline envelope; if that destroy fails, retrying the
  same update finishes it, since every update of a referenced account removes
  any leftover envelope. Wired on REST, gRPC, MCP, QUIC, Unix, embedded, the Go
  and TypeScript SDKs, and `quicbaas agent account create|update
  --credential-secret-ref [--credential-secret-file]` (go-quicbaas#1023).
- `quicbaas secrets put --from-stdin | --from-file PATH` stores a secret's raw
  bytes verbatim, with no `KEY=VALUE` JSON envelope; from an interactive
  terminal `--from-stdin` reads one line with echo disabled. Interactivity is
  detected by the terminal driver, so `--from-stdin </dev/null` is refused as
  an empty value rather than prompting. The value never
  appears on the command line or in the output (go-quicbaas#143).
- Each resolution carries the delivery grant its credential was served under,
  so two concurrent spawns of a single-use account each report their own grant
  and every release stays tracked by session teardown.
- An account update is a conditional write: it lands only if the account is
  unchanged since it was read, and otherwise re-reads and re-applies. A rename
  overtaken by a switch to a secret reference can no longer save a stale copy
  that leaves the account with no credential source. Every account record
  write (update, revoke, and every usage, refresh, status, cooldown and expiry
  stamp) now commits with the KV's compare-and-swap, so a writer in another
  store instance or daemon can no longer be overwritten; a lost update is a
  `409` / gRPC `Aborted`. An inline rotation overtaken by a switch to a secret
  reference is refused (`AccountCredentialSourceChangedError`) and removes the
  envelope it wrote instead of re-creating one on a referenced account; an
  automatic OAuth renewal overtaken the same way does the same.
- Automatic account stamps no longer undo an operator: a renewal outcome or a
  failed secret read never replaces `revoked`, and a failed-read `error` is
  stamped only if the account still reads the reference that read attempted,
  as last applied — so re-pointing or re-applying a reference while an older
  read fails leaves the working account in service.
- A failed `credential_secret_ref` read reports only a sanitized refusal (the
  reference and a failure class) on REST, gRPC and MCP; the secrets service's
  own error, and any diagnostics it carries, never leave the process.

- **Every issue that waits on a person has a parked task.** The issue source
  offers each open, untriggered issue labelled needs-info, escalated,
  blocked or `task:blocked` as a task adopted parked, carrying triage's last
  question, so it appears in Needs-you. The interval sweep backfills issues
  labelled before this existed. A parked adoption spends no adoption slot.
- **`note` resolve action.** Posts the operator's text to the task's issue
  under the factory marker and leaves the task parked. It is served on every
  transport and in the Needs-you view as **Add note**.
- **`project_idle` attention kind.** Names an autonomous, unparked project
  that holds parked work with nothing pending or in progress.

- **A merge train for every self-reviewed project.** Approved pull requests
  are queued instead of merged; a train takes up to `merge_train.max_size`
  (default 5) of them, builds `queue/<n>` in a container (the target plus
  each approved head, a signed `--no-ff` merge each), and runs the target's
  own CI **once** through a pull request of its own. Green: the project's
  counting reviewer profile reviews the train's pull request through the
  ordinary review job, told it is a train, which changes it carries and that
  each was already approved on its own head, so it judges how they combine;
  the train never posts a review or a review status of its own. Approved: the
  train's pull request lands through the forge's ordinary merge by the
  project's strategy, so branch protection is enforced on exactly the commit
  that lands; each change's own pull request is closed naming where it
  landed. Changes requested: the train is abandoned, every change it carried
  is told the findings on its own pull request with a link to the train
  review, and goes back to the queue with its approval standing, bounded to a
  train half the size so a smaller train re-forms; a train that carried one
  change ejects it to its worker with the findings. A review job that ends
  with no verdict is asked again, up to three review jobs per head; past that
  the train is abandoned without ejecting anyone, and every change is told the
  review never decided and rides again on its own approval. A train waiting on
  its review resumes the wait after a restart without asking twice. Red: the train is bisected over its prefixes, the
  first change that turns it red is ejected back to its worker with the
  train's red, the verified prefix lands and the rest are requeued. A void red
  is re-run, a host defect stops the train without ejecting anyone, and a
  target that moved abandons the train. Every decision is on a guarded ledger,
  so a restart resumes the same probe or finishes the same landing. On by
  default (`merge_train.disabled`); a project with no reviewer profile that
  counts toward merge merges one change at a time, and records why
  (`sdlc:train_off`). A fourth JobRunner, `merge_train`, one per
  project; backstop `sdlc.train_sweep_interval` (5m). See
  `docs/software-factory/merge-train.md`.
- **Triage clusters related ready issues into one task and one pull
  request.** Issues a pass finds ready whose measured footprints share a
  file or a package are adopted as one task under the lowest-numbered issue,
  whose contract carries every member's verbatim and whose pull request
  closes them all; members are told where their work went and are never
  triggered on their own. No model turn is spent deciding. On by default
  (`clustering.disabled`), up to `clustering.max_size` (default 4) issues per
  task. See `docs/software-factory/triage.md`.
- Both policies travel on the binding over REST, QUIC, Unix, gRPC, MCP and the
  embedded transport, in the Go and TypeScript SDKs, and in
  `quicbaas sdlc binding`.
- `ForgeBackend.ClosePullRequest`, and `ForgeCapabilities.NativeMergeQueue`
  (false for Gitea; read by nothing yet).

- cli: `quicbaas ssh agent` serves an ssh-agent socket for a KMS-held key, so git commit signing and SSH pushes use keys that never leave the KMS.

- **Attention inbox.** `GET /api/v1/orchestrator/attention` lists every
  blocked task and environmental alert (a fleet agent offline, a pooled
  credential erroring, the tenant's own barrier sealed) a tenant carries,
  paged and faceted by project and kind; `POST .../attention/{taskID}/resolve`
  applies
  one of five operator rulings (`approve_recommendation`, `answer`,
  `allow_another_round`, `close_as_done`, `readmit`), posting the ruling to
  the task's forge issue before the task moves. A blocked task's
  question and recommendation are extracted from the worker's own reply
  (`sdlc.ExtractAsk`). Served on REST, MCP
  (`quicbaas_orchestrator_attention_list` /
  `quicbaas_orchestrator_attention_resolve`), the embedded transport, and the
  Go and TypeScript SDKs. The desktop and browser UI surfaces this as
  **Needs You** in the sidebar with a count badge, a dashboard card naming
  the oldest item's age, a per-project parked-count strip, and a dismissible
  banner for environmental alerts at the top of every page.
- A blocked task may now be granted one extra review round from the
  attention inbox (`Task.ReviewRoundBonus`, bounded by
  `orchestration.MaxReviewRoundBonus`) without raising the project binding's
  `max_review_rounds` for every other task it drives.

- **The Software Factory worker image keeps itself current** (go-quicbaas#1021).
  A model release that needs a newer agent CLI (claude-opus-5-5 needs Claude
  Code 2.1.280) no longer strands every project until somebody rebuilds by
  hand. The daemon runs a scheduled, gated refresh (`pkg/sdlc/workerimage`):
  once a day (`refresh_interval`) — and whenever an operator asks, from the
  CLI, the API or the web UI — it reads the latest `@anthropic-ai/claude-code`
  and `@openai/codex` from npm and the versions the bound images carry from
  their new labels, rebuilds the embedded Dockerfile under a content tag
  `<version>-cc<claude-code>-cx<codex>`, gates exactly that build — the
  image's probes plus one real session per agent the bindings run and the
  default Claude model, on the tenant's pooled credential — publishes it to
  `sdlc.worker_image.registry` with its digest recorded, and only then rebinds
  every binding naming a stale managed image through the SDLC service. A
  failed pass changes nothing and is logged at error, counted on
  `quicbaas_sdlc_worker_image_refresh_total{outcome="failed"}` and audited;
  previous tags are never overwritten, so a rollback is a rebind. A pass that
  could not read every tenant ends `partial` (none readable: `failed`), never
  `current`; a promotion that would downgrade either CLI is refused; each
  rebinding is a write guarded on the record it read, so a concurrent `Bind`
  or `Unbind` is never undone; and a probe cut short has its container
  force-removed.
  Configuration: `sdlc.worker_image.*`. See
  `docs/software-factory/worker-image.md`.
- **`quicbaas sdlc worker-image status | refresh [--wait]`**, over every
  transport: REST/QUIC `GET /api/v1/sdlc/worker-image` and
  `POST /api/v1/sdlc/worker-image/refresh`, gRPC/Unix
  `GetWorkerImageStatus`/`RefreshWorkerImage`, MCP `quicbaas_sdlc_worker_image` and
  `quicbaas_sdlc_worker_image_refresh`, embedded, and `client.SDLC()` in the Go SDK.
  Host verbs under the new cross-tenant permissions `worker_images:read` and
  `worker_images:refresh`.
- **A "Worker image" panel on the Agent Fleet page** shows each bound image
  with its Claude Code and Codex versions, npm's latest at the last check, the
  last check's time and outcome, and **Check for updates now**, which requests
  a pass and follows it to its outcome. TypeScript SDK:
  `orchestrator.getWorkerImageStatus()` / `refreshWorkerImage()` (REST and
  Wails), backed by the desktop binding
  `OrchestratorBinding.GetWorkerImageStatus` / `RefreshWorkerImage`.
- **Remote agents pull a promoted image themselves.** Under `--auto-pull`
  (`auto_pull` for the embedded agent) an agent now pulls an image a spawn
  names before starting it when its host does not hold it, so a digest-pinned
  registry reference reaches every node at its first job instead of a manual
  `docker save | docker load` per node per version.
- **`make push-worker-image WORKER_IMAGE_REGISTRY=<host>/<owner>/<name>`**
  publishes a hand-built worker image and prints its digest-pinned reference.

### Changed

- **Dependencies track the newest stack:** go-xkms (and `sdk/go`, `xkey`)
  v0.30.0-alpha to v0.31.0-alpha; go-qrdb (and `sdk/go`) v0.20.2-alpha to
  v0.20.6-alpha, in both the root module and `sdk/go`. go-quicraft stays at
  v0.13.1-alpha, with the reason on its `require` line: go-qrdb
  v0.20.6-alpha's `sdk/go/node` builds its quicraft host without declaring
  an at-rest encryption choice, so go-quicraft v0.14 refuses every
  in-process node with `ErrAtRestEncryptionUnspecified`. The pin lifts when
  go-qrdb#566 (the clustered host never declares at-rest encryption) ships
  in a tag.

- Placement ranks every eligible agent by the jobs live on it against its
  advertised `max_concurrent_jobs` and takes the least loaded — ties broken by
  fewest recent placements, then name — instead of the first agent the registry
  lists, which put all work on one host while the rest of the fleet idled. An
  agent at capacity is skipped; host affinity still pins a workspace to its
  host. A signing spawn may now be placed on an embedded agent, one advertising
  this daemon's `signing-agent:<id>`, or one advertising `signing-relay`.
- The sockets-root preparation and orphan sweep moved from `pkg/sdlc` to
  `orchestration.EnsureSigningSocketRoot`, shared by the daemon and the fleet
  agent; the daemon still adds its signing-root marker.

- `agent deploy` refuses a node that declares no capacity
  (`CapacityUndeclaredError`): set `agent.max_concurrent_jobs` in the spec or
  pass `--max-concurrent-jobs`. Every deployed host now reports capacity, so
  the fleet's capacity is no longer undeclared.
- The installed unit and nohup launcher run `quicbaas agent serve --config
  <install-dir>/agent.yaml` instead of a flag list.
- `agent deploy` results in YAML use snake_case keys (`installed_path`, …),
  matching JSON.

- Pooled provider accounts are balanced by default (go-quicbaas#1046). An
  unpinned spawn now takes the account serving the fewest live sessions, then
  the one with the least recorded usage. `default: true` only breaks a tie. On
  the control plane and on every worker daemon the default strategy is
  `least_usage`; `static` is still registered for a caller that names it. On
  the burn-in fleet, tenant `automatethethings` pools three Claude accounts,
  and every worker had run on `claude3`, the default, while `claude1` and
  `claude2` were never selected.
- A provider limit falls back to a five-hour hold (`DefaultAccountLimitBackoff`,
  previously one hour) when its reset cannot be read.

- The SDLC worker charter now tells a worker to confirm where a fact came from
  whenever it relies on a file outside its own diff: `git show
  origin/<base>:<path>` for what the base says and `git branch --contains
  <commit>` for which branch a commit belongs to, rather than trusting the
  working copy. A clean `git status` does not prove the tree is the lane's
  base. Isolation itself was already in place: every factory worker clones
  its project inside its own container, so no two workers share a working
  directory (go-quicbaas#870).

- **The gRPC list RPCs page, sort and search like every other transport.**
  `ListJobs`, `ListTasks`, `ListSessions`, `ListAgents`, `ListProjects` and
  `ListAccounts` take `limit`, `offset`, `sort` and `q` and answer with
  `total`, `limit`, `offset` and `next_offset` (`0` on the last page). The
  fields are read by the same `orchestration.ParsePage` and checked against
  the same allow-lists as REST, QUIC, Unix, MCP and the embedded transport; a
  negative `limit`/`offset` or an unknown sort field is `InvalidArgument`
  naming it. Before this the gRPC servers passed a nil page and answered the
  whole ordered set (go-quicbaas#968 follow-up).

- **An RPC that names no paging now receives the default page of 25**, as a
  REST request with no `?limit=` already did. A gRPC caller that read the whole
  listing in one call must follow `next_offset`. `ListTasksResponse.total_count`
  keeps meaning the matched count (it equals `total`); `ListAgentsResponse.count`
  is the size of the page, as on REST.

- The Go SDK gRPC transport (and the Unix transport, which delegates to it)
  sends `page.Params` on these listings and fills `page.Envelope` from the
  response.

- **Go SDK: `project.Client.List` takes a `*ListProjectsRequest`**, as
  `account.Client.List` does, instead of a bare tenant ID. The request already
  carried `page.Params` and the transports already put them on the wire, but
  the old signature built the request itself and could not pass a page.
  Callers write `List(ctx, &project.ListProjectsRequest{TenantID: id})`.

- **`project_list` and `quicbaas_agent_account_list` page like the
  orchestrator list tools.** Both MCP tools now accept `limit` (default 25,
  capped at 100), `offset`, `sort` (allow-listed per listing; an unknown field
  is refused with `UnknownSortFieldError`) and `q`, pass a non-nil page to the
  service, and answer with the shared page envelope — the records under
  `projects`/`accounts` plus `total`, `limit`, `offset`, `next_offset` (absent
  on the last page), `facets` and `timestamp`. `project_list` previously
  returned the service struct with Go field names (`Projects`, `Total`); the
  keys are now snake_case like every other listing, which the Go SDK's MCP
  transport already decoded.

- **`quicbaas barrier enable-encryption --tenant` refuses a wrong-scope
  answer.** If the server reports it migrated any scope other than `tenant`,
  the verb fails with `BarrierScopeMismatchError` instead of reporting another
  barrier's migration as success.
- The quicbaas-owned surfaces are unchanged by owner ruling: `/api/v1` system
  and per-tenant routes, gRPC `api/proto/barrier.proto` and the MCP tools keep
  `target_strategy` and their existing responses. `docs/barrier/cli.md`,
  `docs/barrier/api.md`, `docs/barrier/engineering.md` and
  `docs/multi-tenancy/engineering.md` document both shapes.

- Software Factory spawns (delivery, review, triage) name their workspace —
  tenant, project, key — instead of bind-mounting a directory the daemon
  provisioned on its own host. The host that runs the session provisions it
  under its own projects root, writes the workspace spec and forge token beside
  it, and reports the directory, which the daemon records on the session. A
  fleet agent on another machine no longer refuses every sdlc or review spawn
  at its mount check (go-quicbaas#981).
- A job's later sessions — review rounds, a rolled-over worker, the respawn
  after a restart — are pinned to the host holding its checkout with strict
  host affinity (`JobStatus.workspace_pin`). A pinned agent that is gone, or no
  longer holds the checkout, is refused with a typed error
  (`WorkspaceAgentUnavailableError`, `WorkspaceStaleError`) and the attempt is
  parked for an operator, uncharged — never cloned afresh on another host.
- `quicbaas agent serve --projects-root` (default `<--work-dir>/projects`) is
  where an agent provisions job workspaces; its mount policy admits that root
  tenant-scoped, so it needs no `--allowed-mount-root` entry.
- A spawn that mounts the daemon's KMS signing socket (delivery, ssh
  checkouts) is placed only on an agent that proved it can reach that socket:
  the daemon marks its sockets root with a random identifier, a co-located
  agent finds it under its `--allowed-mount-root` and advertises
  `signing-agent:<id>` on registration and every heartbeat. With no such agent
  and no in-process backend the spawn is refused
  (`SigningAgentUnavailableError`) and parked, instead of refused at a remote
  agent's mount check.

- The factory never force-pushes. An approved pull request that conflicts
  with its base is now a merge round, not a rebase round: the
  `merge_conflict` prompt tells the worker to `git fetch origin <base>`,
  `git merge origin/<base>`, resolve each conflict keeping both sides'
  intent, commit the merge and re-run verification. The worker charter
  forbids amending, rebasing or resetting a published commit. Every
  publication, including the mid-attempt push on an ephemeral workspace, is
  a plain push; `--force-with-lease` is gone. A push git refuses as
  non-fast-forward now surfaces as `PublishCommandError`. Owner ruling
  2026-09-04 (handbook version-control §5b); go-quicbaas#1051.

- **A job waiting in `reviewing` releases its worker container and stops counting against the fleet.** Once the worker's branch is pushed, the sdlc runner closes the worker's session and container for the whole CI and review wait. It no longer sits idle for hours with a `pending` session label. The job's lease is marked `Dormant`, so the fleet and backend capacity checks stop counting it, just as the project budget and the admission plan already did. A review that asks for changes wakes the lease through admission on all three axes, and waits if any is full. It then spawns a fresh container on the same branch and workspace. The stall detector reads each job's own runner declaration, so a slow sdlc review is reported and never ended for lacking a session it released on purpose. A respawn inside one attempt keeps the attempt's `Delivery` whole (go-quicbaas#938, go-quicbaas#1036).

- **`session_rotation` governs a refused account's session switch**
  (go-quicbaas#1046). When the provider refuses a worker's pooled account for
  a usage limit and the runner moves the session onto another account, the new
  session now follows the project's `session_rotation`, as a rotated
  credential already did (go-quicbaas#997): `resume` (the default) carries the
  refused session's conversation into it (prompt `account_resumed_note`,
  audited `sdlc:session_resumed class=account_limited`); `fresh` keeps the
  previous behaviour (`account_rolled_note`, `sdlc:session_rolled`).
- **`session_rotation` governs a respawned review worker** (go-quicbaas#938).
  A worker released on entry to `reviewing` whose review asks for changes is
  respawned under the project's `session_rotation`: `resume` (the default)
  reads the released session's conversation before closing it and carries it
  into the new session (prompt `worker_resumed_note`; `sdlc:worker_released`
  records `replayed_turns=`); `fresh` keeps the previous behaviour
  (`worker_released_note`).

- **The agent fleet is the Fleet.** The node daemon and its registry are named for what they are, on every surface and with no aliases: `quicbaas fleet …` (provider accounts move to `quicbaas account …`), REST `/api/v1/fleet[/{nodeID}…]` with mTLS enrollment at `POST /api/v1/fleet/enroll`, gRPC `RegisterFleetNode`/`GetFleetNode`/`ListFleetNodes`/`RemoveFleetNode`/`FleetNodeHeartbeat` and the node's `FleetRuntime` service, MCP `quicbaas_fleet_*` and `project_{grant,revoke}_fleet_node`, the `pkg/fleet` package, and the UI's **Fleet** page at `#/fleet`. The daemon's identity flags are `--node-cert`/`--node-key` (config `node_cert_file`/`node_key_file`), a node spec says `node_bind` and `node:`, and quicbaasd's in-process node is `server.embedded_fleet_node` / `--embedded-fleet-node*`. `#/agents` and `/api/v1/agents` are left free for AI agent definitions. Every fleet node must run the new binary: an old daemon enrolls at a path that no longer exists.

- **The default Claude coding model is `claude-opus-5-5` (Claude Opus 5.5).**
  `orchestration.DefaultClaudeModel` names it once; the ACP model catalog
  offers it for `claude`, `claude-code` and opencode's `anthropic/` entry in
  place of the superseded `claude-opus-5`, which is no longer listed. Codex
  review routing is unchanged.

- **The documented worker bindings pair the model with an image that runs
  it.** The examples in `docs/software-factory/sdlc.md`, `user.md` and
  `api.md` name `quicbaas-software-factory-worker:0.11.0-alpha` (Claude Code
  2.1.280). Older images carry a Claude Code that rejects `claude-opus-5-5`
  as `unrecognized_model` (2.1.278 in `0.10.0-alpha`).

- **The Makefile names no forge.** `GITEA_HTTP_ORIGIN` has no default any more
  (it carried the private forge under a waiver, go-quicbaas#1130).
  `stage-gomodauth` reads it from the environment, else from a
  `GITEA_HTTP_ORIGIN=` line in the agent tokens file beside the token, and
  fails with a message naming both places when a token is present but no
  origin is set. `verify-gomodauth` passes its origin explicitly and now
  proves both the refusal and the tokens-file source
  (docs/testing/private-modules.md).

- **The public tree keeps the agent files out, and test files are scanned.**
  `CLAUDE.md`/`AGENTS.md` (any depth), `.claude/` and `.serena/` stay in the
  private repository but are `export-ignore` in a new `.gitattributes` (so
  `git archive` and forge source tarballs omit them) and excluded from the
  Docker build context. `pkg/labstrings` scans only the published manifest
  (`PublishedFiles`) and proves the exclusion three ways. The `**/*_test.go`
  allowance is gone: the ~45 test files that used fleet hostnames, the fleet
  subnet and owner paths now use neutral fixtures, and a new `owner-account`
  rule reports the owner's bare account name
  (docs/release/public-releasability.md).

- **The public-releasability gate knows the whole fleet** (go-quicbaas#1130).
  `pkg/labstrings` now also reports the remote agent host's name and the
  burn-in node's deployment directory, and the Makefile lost its whole-file
  allowance: that allowance had let a private forge default
  (`GITEA_HTTP_ORIGIN`) land unreported. The one remaining lab value in the
  Makefile carries an inline waiver naming the release issue it must be gone
  by. Fleet hostnames, lab addresses and the owner's account name were
  replaced with neutral fixtures (`agent-NN`, `gpu-01`, RFC 5737
  addresses, `operator`) in the tests, comments and changelog that carried
  them.

- **The worker image pins its agent CLIs.** The Dockerfile installs
  `CLAUDE_CODE_VERSION` / `CODEX_VERSION` (required build arguments; the
  Makefile pins them) instead of `@latest`, labels the image with every tool
  version, and `make build-worker-image` tags it with the content tag as well
  as `:<version>`.
- **The toolchain pins moved to `pkg/version/toolchain.mk`**, which the
  Makefile includes and the binary embeds, so a daemon built by any path
  (make, the release workflow, a Dockerfile) knows the toolchain its worker
  image is built with. `make print-GOLANGCI_VERSION` and the rest are
  unchanged.
- **`make test-worker-image` runs the probes in Go** (`deployments/agents/
  software-factory-worker/probes.go` via `./deployments/agents/
  software-factory-worker/probe`) — the same list the refresh gate runs — and
  additionally asserts the two agent CLIs are the versions the labels claim.
  That list includes the workflow-lint probe (#1039) and the production-boundary
  probes (#1040): full control under the spawn's capability set and a fork past
  a lowered pids bound, whose flags the probe runner now renders itself with the
  spawn's own calls (`ImageRunSpec.Security`), so `scripts/sandboxargs` is gone.
  The actionlint and shellcheck pins moved to `pkg/version/toolchain.mk` with the
  rest, and the image is labelled with both versions.

### Deprecated

- **`Secrets().Get` for secret material.** `Secret.Data` holds field values as
  ordinary Go strings that cannot be wiped; read keys, passwords and tokens
  with `GetWithBytes`. `Get` stays for non-sensitive fields until the
  coordinated signature change (security-review.md §6, sequencing step 2).

### Removed

- `quicbaas_orch_agent_tokens_total{agent_id,job_id,tenant}`: its `job_id`
  label was unbounded and nothing recorded it. Use
  `quicbaas_factory_tokens_total` (#1058).

- `ProjectQuotas.TokenBudget` / `token_budget` / `--token-budget`: nothing
  enforced it. Use a project spend window (#1058).

- `AgentRegistration.container_id`. Nothing ever wrote it. No registration
  path knows an agent's container, and the agent detail view no longer has a
  Container row. The protobuf field number 9 and its name are reserved (#862).

- **quicbaas keeps no groups.** Identity is go-qrdb's, and a role binding is the grouping it offers. The local Group subsystem that duplicated it is gone everywhere: the group model and its storage, service and InheritanceManager group hierarchy; the REST `/api/v1/tenants/{tenant_id}/groups` routes; the gRPC `CreateGroup`, `GetGroup`, `UpdateGroup`, `DeleteGroup`, `ListGroups`, `AddUserToGroup` and `RemoveUserFromGroup` RPCs; the eight `quicbaas_iam_group_*` MCP tools; the Go SDK `GroupClient` and `UserClient.AddToGroup` / `RemoveFromGroup`; and `quicbaas iam group` together with `iam user list --group`. Also removed: batch group import and export, the GDPR `groups` data category, the `group_admin` delegated admin role and the `group:*` admin permissions, the tenant group quota (`max_groups`), the users-by-group filter, and federation's `default_groups` (`default_roles` is the provisioning grant). Proto fields and values are reserved: `ListUsersRequest.group` (6), `UserDataExport.groups` (5), `DeletionSummary.group_memberships_removed` (6), `default_groups` (17) on `ExternalProvider`, `CreateProviderRequest` and `UpdateProviderRequest`, and `ADMIN_ROLE_GROUP_ADMIN` (4). The OIDC `groups` claim is unchanged: it carries the names of the roles the user is bound to.

- `.github/workflows/pr-base-guard.yml` (#463). It existed only for the
  private forge's stacked-PR retargeting problem.

### Fixed

- **A failed verification's record and escalation carry its failing lines,
  not its first line** (#1037). `sdlc:verification` recorded the first line
  of stderr, and on go-luks2 that was GNU make 4.4's harmless
  `env: can't execute 'GOPATH'` (go-luks2#205), so both escalations of
  go-luks2#12 named the wrong cause. A failed command's record is now its
  header line followed by the lines naming a failure from ahead of the tail
  (`--- FAIL`, `FAIL\t`, `panic:`, `error:`, `Error `, `make: *** ` and the
  verification evidence's own markers) and each stream's last lines, bounded
  by `VerificationSummaryMarkedLines`, `VerificationSummaryTailLines` and
  `VerificationSummaryLineBytes`. The escalation a spent round budget ends on
  carries the same lines. A passing command keeps the one-line form. The
  worker's truncated verification evidence gathers the same failure lines
  ahead of its tail, since the record reads stdout through it. A failed
  command's output is redacted whole before it is bounded, selected or cut,
  so no cut can leave a credential fragment in the round's prompt, the
  record or the posted escalation. The escalation's evidence is sized to
  what the forge comment keeps (`publicOutputLimit`), with the failing lines
  kept first, so long harmless lines can no longer push the failure out.

- **A CI check the runner failed while tearing down its own job container is
  re-run, not sent to the worker.** A job whose every step passed but which
  act_runner then failed removing its container (`Error while stop job
  container … volume is in use`) was read as the change's failure, because the
  runner writes that line as a `##[error]` annotation — costing a worker round
  and an owner escalation (go-luks2 PR #203). The runner's own lines now live
  in one table in `pkg/cifault` (`runner_teardown`, `runner_lost`), are never
  counted as the change's failure, and classify `void`: the review gate re-runs
  the failed jobs through the forge, bounded at three per check per head, and
  writes an `sdlc:ci_rerun` event to the job's audit trail for each. A step
  that ended `Process completed with exit code N` stays a real failure
  (go-quicbaas#1011).

- Triage no longer re-posts a verdict identical to its last one on the same
  issue each time a merge reopens it (go-quicbaas#1013 carried sixteen identical
  "duplicate of #981" comments).

- **Orchestration: the shipped workflows no longer pin a retired model**
  (#1015). `workflows/autonomous.yaml`, `code-review.yaml` and
  `software-dev.yaml` named `claude-sonnet-4-5-20250514` for every role. The
  handbook's model-usage policy forbids pinning an older model, and the Claude
  backend no longer offers that ID. Every role in these files does coding or
  review, so none names a model now, and each runs its backend's configured
  default. A new test loads every shipped workflow and fails if any role names
  a model outside its backend's advertised catalog, so a retired ID cannot ship
  again. The "Built-in Workflows" section of
  `docs/software-factory/engineering.md` had drifted from the files. It now
  shows them exactly as they ship.

- The nohup launcher single-quoted `$HOME`, so its pid and log files landed
  in a literal `$HOME` directory under the working directory. They are now
  under the user's home, where `agent stop` finds them.

- **Docker test images fetch private modules on a developer or agent host** (#1031).
  `make stage-gomodauth` built the `gomodauth` BuildKit secret only from the
  variables a Gitea runner injects, so anywhere else it was written empty and
  the image's `go mod download` failed on `github.com/jeremyhahn/go-auth` with
  `unknown revision`. It now falls back to a Gitea read token from the
  environment or from a tokens file in the agent's home directory, against an overridable `GITEA_HTTP_ORIGIN`,
  and refuses a value that is not token-shaped. `integration-test-seal`,
  `integration-test-tenantbarrier`, `integration-bench`, `test-e2e-docker` and
  `test-e2e-acp-docker` now stage the secret too, and every one of them empties
  it once its images are built, failure and interrupt paths included. The file
  is forced to 0600 before a token is written into it, `Dockerfile.seal` now
  mounts the secret for its module download (the seal lane never received it),
  and `integration-test`'s go.mod backup paths are overridable
  (`GOMOD_BACKUP`, `SDK_GOMOD_BACKUP`). `make verify-gomodauth` pins the
  contract. See `docs/testing/private-modules.md`.

- **Sandboxed agent containers get the CI runners' locked-memory limit** (#1038).
  Docker's default `RLIMIT_MEMLOCK` is 8 MiB, so a suite that keeps its secrets
  in `mlock`ed memory failed in a worker but passed in CI. The worker could not
  raise the limit because the sandbox drops `CAP_SYS_RESOURCE`. Every sandboxed
  container now starts with `--ulimit memlock=4294967296:4294967296` (4 GiB),
  what the CI runners pass. It is applied by the same `SandboxSecurity` policy
  as the capability set and pids limit, on every spawn path.
- `ContainerSpec.Ulimits` (`ContainerUlimit`, also re-exported from
  `sdk/go/orchestration`) carries `--ulimit` flags and is measured by
  `ContainerConfigDigest`.
- Operators set ulimits with `sandbox_ulimits` in the embedded-agent and remote
  agent configs, or with `--sandbox-ulimit name=soft[:hard]`
  (`QUICBAAS_SANDBOX_ULIMITS` in the agent-daemon unit and image). Entries
  apply by name over the default. A ulimit the runtime would refuse is
  rejected at startup.
- The worker-image probes check the memlock limit under the production policy
  and lock 64 MiB for real.

- **SDLC: the worker image carries actionlint and shellcheck** (#1039). A
  project whose `make lint` lints its GitHub Actions workflows (go-blockstore)
  failed verification in the worker on a tree CI passed. The target fails
  closed without shellcheck, because actionlint would otherwise skip every SC*
  rule and still exit 0, and the image carried neither tool. The image now
  builds actionlint with `go install` at the Makefile's `ACTIONLINT_VERSION`
  and installs the upstream static shellcheck release at `SHELLCHECK_VERSION`,
  checked against a pinned SHA-256 for each architecture. `make
  test-worker-image` checks both pins, and checks that actionlint reports a
  shellcheck finding (SC2046), so the image cannot pass with shellcheck
  unreachable.

- A one-shot CLI turn that exits non-zero is read for its structured result
  object before the process error is reported. A subscription limit (429,
  exit 1) now holds the account and fails over.
- A remote worker turn's token usage is recorded. The daemon now returns it
  on the Prompt response. Previously every remote turn, which is every
  factory worker turn, was charged as nothing, so `/usage` reported zero for
  every pooled account.
- A resume does not count the session it reconstitutes against its own
  account's cap. After a restart, an idle persistent session on a cap-one
  account no longer refuses itself as saturated.

- **SDLC: finished work is no longer refused on "nothing to commit"** (#1048). When
  `git status` reported a change that `git add --all` then staged as nothing — a
  file rewritten to its committed content in between — the runner's commit exited
  1 and refused an attempt whose worker had already committed the real work, so
  the work was never pushed and every retry failed the same way. The publisher now
  asks the index (`git diff --cached --quiet`) after staging, skips the empty
  commit, and publishes the commits the branch already carries; a branch with
  nothing of its own is the ordinary "no changes" outcome.
- **SDLC: a worker's own commits are signed, and an unsigned one is never published** (#1048).
  The checkout now configures the worker's git to sign with the attempt's key, the
  daemon writes an `allowed_signers` file admitting only that key beside the
  workspace spec, and the publisher refuses to push when any commit the branch
  carries beyond its base is not signed by it (`UnsignedCommitError`). An index
  probe that git cannot answer stops the publication before any commit or push.
  The check runs inside every push, the teardown publish of a failed attempt
  included, and it accepts only a good signature whose signer fingerprint is the
  attempt's own SSH key, so a trusted OpenPGP signature does not pass.
  It verifies, and reports the head of, the exact ref being pushed
  (`refs/heads/<branch>`), never `HEAD`.

- Blocking a task now ends the job it has running (go-quicbaas#1054). On the
  node that took the block the job is aborted at once, the way the stall
  detector ends one. On any other node the job's own lease heartbeat re-reads
  the task and aborts it within a third of the lease TTL. Either way the lease
  is released, the container is torn down, and nothing is published. The sdlc
  delivery runner also re-reads its task before every state, every push and
  before opening a pull request, so a block that races a publication wins.
  Both checks fence on the attempt's identity: the job keeps its authority only
  while the task still names it as the open attempt. A block and a readmit that
  both land between two heartbeats therefore still end the old job. Before this
  change the old job would see a pending task and publish anyway. On
  2026-09-22 a task blocked at 23:11 had its job open a duplicate pull request
  at 23:34.
- The `forge_issue` task source no longer adopts an issue that a pull request
  already closes. Two sources count. One is an open pull request whose title or
  body uses a closing keyword (`close[sd]`, `fix(e[sd])`, `resolve[sd]`)
  followed by `#<n>`, `owner/repo#<n>`, or the issue's URL on the bound forge.
  The other is the forge's own issue-to-pull-request link (on Gitea, the
  issue timeline). The skip is recorded once on the audit trail as
  `sdlc:adoption_skipped`, with the pull request's number. Only an open pull
  request holds its issue. The issue is offered again once that pull request
  is no longer open, whether it closed without merging or merged. A merged
  pull request's closing reference therefore never suppresses a reopened
  issue.
- A delivery whose pull request is closed without merging now ends its attempt
  as `superseded` (go-quicbaas#1054). Before, the review gate read the closed
  pull request as a refusal and the runner started another worker round. A
  resumed attempt initialized a worker the same way. Once the rounds ran out,
  the task parked with a question for the owner. Now both paths conclude the
  task `superseded`: it completes with no further round and no question for
  the owner, and one comment on the issue. The task cannot be readmitted. The
  trigger label is removed, and adding it back adopts the issue as a new
  task. On 2026-09-23 task
  3a58725f ran another turn against its closed PR #1052.

- Codex turns no longer count cached prompt tokens twice. codex's
  `input_tokens` already includes `cached_input_tokens`, and the ledger
  carried both whole (#1058).
- opencode turns report their token usage. The ACP `session/prompt` result
  carries it, and it was discarded whenever the answer streamed as
  notifications, which is every opencode turn (#1058).
- The direct Ollama backend (`prompt_eval_count` / `eval_count`) and the
  API inference backends (the provider's `usage`) report the tokens their
  servers publish. A response with no counts is still "reported nothing", not
  a measured zero (#1058).
- Consumption ledger entries keep cache-read and cache-write tokens in their
  own fields instead of folding them into input, so a cached turn can be
  priced. Totals, and therefore every quota window, are unchanged (#1058).
- The Cost page's drill-down names projects instead of listing their ids, and
  the breadcrumb names the project it opened. The spend report carries
  `children[].name` and `project_name` on every transport, and
  `cache_read_tokens` / `cache_write_tokens` beside input and output (#1058).
- Negative counts from a producer are repaired one dimension at a time, before
  any are summed or subtracted, and the record is marked repaired. Output 50
  with reasoning -50 no longer becomes a clean zero, and input 100 with cached
  -20 no longer becomes a 120-token prompt.
- The Cost page breadcrumb takes its project name from every accepted report
  and clears it on a tenant switch, so another tenant's project name is never
  left on screen.

- MCP refuses a spend cap, window size or breaker threshold that is not a
  whole number with a typed error naming the field, instead of reading it as
  zero and so removing the cap (#1058).

- Repaired token accounting (a negative count clamped to zero) is not
  priced. A cost-settings read that fails records the turn's electricity cost
  as unknown instead of working it from the configuration. The Cost page's
  settings panel clears its form and disables Save across a tenant switch. A
  caller may read or replace only its own tenant's cost settings, unless it
  is of the system tenant (#1058).
- An unpooled turn is billed only when it is identified as local inference
  (billing `local`). A cloud CLI on the host's own login bills unknown
  (`unpooled`) instead of its list price. A turn that reported zero tokens is
  a measurement, not missing coverage (#1058).

- A provider-qualified model name (`ollama/review-q8:latest`, as opencode
  reports it) is ledgered instead of refused, and workflow control-loop turns
  carry their job kind (#1058).
- A turn whose backend reported no usage is marked unmeasured and counted
  as missing price and billing coverage, so a subtotal over it reads as a
  floor rather than complete. A tenant's re-price of a model now also applies
  to the model's declared aliases (`opus`) (#1058).
- The control plane's codex backend runs `codex exec --json`, so its turns
  carry usage, and a turn on codex's default model is recorded under the
  model its config.toml pins (or `codex-cli-default`) instead of being
  refused by the ledger. A codex turn that fails, including one that failed
  after an assistant message, is ledgered as a failure under that model with
  the usage codex reported. Tenant price overrides inherit only aliases declared
  under the same engine (#1058).
- MCP `agent_account_create` / `agent_account_update` refuse a malformed
  `billing` argument with a typed error instead of reading it as "not
  configured", which on an update erased the saved billing (#1058).

- A `task:blocked` issue is out of the Software Factory's reach. Triage passes
  it over (audited `sdlc:triage_skipped reason=held`), the verdict writer
  re-reads the issue and refuses to write to one held since it was listed, and
  the task source does not adopt one even when it also carries `task:ready`.
  The binding's `blocked` and `escalated` labels hold an issue against triage
  too. An escalated issue is no longer re-judged when a comment arrives or the
  head moves; it returns to triage only when a person removes the label.
  The triage backstop had judged go-quicbaas#1058 ready, relabelled it, and the
  adopted task was charged an attempt the worker rightly refused (#1060).

- **An agent restart no longer charges the work it cut off** (go-quicbaas#1064).
  Stopping `quicbaas-agent` closed a live worker's stream mid-prompt; the turn
  came back `Internal` ("container: agent stream closed") and the job was charged
  as a failure of the work, so every routine agent restart spent an attempt.
  - The control plane classifies a Prompt the agent stopped serving —
    `Unavailable`, or `Canceled` on a stream it did not cancel itself — as the new
    `agent_interrupted` environment fault: refunded and requeued. It is never
    charged: the third consecutive interruption blocks the task for a person,
    as every requeueing class does, but that attempt is refunded as well. The
    job's error and its attribution log line name the agent's host.
  - The agent drains before it closes anything: from the first moment of `Stop`
    it refuses new spawns (`Unavailable`), lets in-flight prompts finish within
    its shutdown grace, and reports a turn that fails while it drains as
    `Unavailable` rather than `Internal`.
  - The packaged and rendered systemd units set `KillMode=mixed`, so SIGTERM
    reaches the daemon alone and the `docker run` clients behind live workers are
    not killed before the drain starts.
  - A worker's container stream that closes without the worker's own exit is
    transport loss, drain or no drain: the agent now reads the container's exit
    status from the runtime before tearing it down (`ContainerStreamClosedError`
    carries it), and a close with no status — the container was killed, the
    pipe cut — or the runtime's own failure (125) is reported `Unavailable` and
    refunded. The same rule classifies a turn whose backend ran in-process.
  - A worker process that exits non-zero while its agent is healthy is still
    `Internal` and still charged.

- **Every integration-tagged package compiles again, and `make vet-integration` holds all of them.** `pkg/backup`, `pkg/server` and `pkg/storage/file` had rotted under the integration tag and were excluded from the gate; the exclusion list is gone. `pkg/server`'s unit-only test files now carry the package's `!integration` constraint, so the helpers they share no longer vanish under the tag, and the two lifecycle files that asserted a local storage engine, index manager and Raft node the server no longer hosts were deleted (the unit tier covers what remains). The in-process integration suites set the SPIFFE trust domain first-boot requires, so they boot again (go-quicbaas#690).
- **`test/integration/agent_runtime` compiles and is vetted.** It configures the daemon with certificate material (`pkg/testutil/agentcert`, shared with `pkg/fleet`'s tests) instead of the removed enrollment token, the dead `legacy_enrollment_token` tag is gone, and `agent_runtime` is in the vet tag set so the suite cannot rot unseen again (go-quicbaas#733).
- **The integration tree and the QUIC SDK tests reserve ports instead of drawing and releasing them.** `allocPortBundle`, nine Raft-port helpers and the QUIC connection-refused test now go through `netport`; the unused `freeLocalAddr` is deleted (go-quicbaas#721).

- **`sdlc bind` refuses a context repository the worker could not clone, naming it.** A context repository is now checked against `sdlc.repo_hosts` like the project's own, so an `http://` URL — which the forge token is never sent over, leaving a private repository uncloneable ("could not read Username") — is refused at bind with the reason and the `https://`/`ssh://` alternatives, instead of failing three attempts later inside the worker. An `ssh://` context repository on a host other than the project's ssh host is refused too, because the spawn pins only that host's key (go-quicbaas#770).
- **A failed verification command's record and the escalation name its exit status.** The `sdlc:verification` record carries `exit_code=`, and the escalation heads each failed command's lines with `` `make lint` exited 2: `` rather than a bare "failed", so the owner comment says which command refused the change and how (go-quicbaas#773).

- A task's `created_by` is the authenticated principal that created it,
  stamped by the server in `CreateTask`. It is not a request field, so a
  caller cannot name someone else. Every task created through the SDK, the
  UI or the CLI used to show "Created by —". A task a poller adopts from a
  forge issue has no principal, so it still carries none (#862).
- A secret version's `created_by` is the authenticated principal that wrote
  it. The memory, KV and encrypted backends record it on every version they
  create, whether by store, rotate, re-encrypt or rollback. A rollback is
  credited to whoever rolled back, not to the author of the version it
  copies. `ListSecretVersions` and `GetSecretVersion` return it on every
  transport (#862).

- **Projects: the storage tier is settable from every transport** (#913). The
  ephemeral workspace tier (#899) lived on the project record and was honoured
  by both sandbox spawn paths, but no client could set it. `CreateProject`,
  `UpdateProject` and the project read shape now carry `workspace_tier`,
  `workspace_tmpfs_mb` and `container_memory_mb` flat over REST, gRPC
  (`api/proto/project.proto`), QUIC, MCP (`project_create` / `project_update`),
  Unix and the embedded transport, plus the TypeScript SDK and the CLI
  (`--workspace-tier`, `--workspace-tmpfs-mb`, `--container-memory-mb`). On an
  update the two sizes are presence-based like the quotas: absent leaves the
  stored size alone, `0` clears it. The project service validates the merged
  storage on create and update, so an unrecognized tier is refused with the
  same `InputValidationError` on every transport.

- **SDLC: a session whose container is gone is no longer reported as a failed git command** (#932).
  When the runtime refused an exec because the container had stopped
  (`container … is not running`, `cannot exec in a stopped container`, podman's
  `container state improper`), `ExecContainerRuntime.Exec` returned the runtime
  CLI's exit status as though the command had run. The checkout then reported
  `checkout: git clone … exited 128: <docker's message>`, which looks exactly like
  a real clone failure, and the checkout probe read the refusal as "not a
  repository". The runtime now answers `ContainerNotRunningError`, and the
  checkout and pre-flight answer `SessionContainerGoneError`, which names the
  session, the container and the runtime's own message. The job's evidence line
  says the container was gone and does not print the git command. A genuine
  non-zero git exit is still a `CheckoutCommandError`. The runner still parks the
  task as a workspace fault, with no attempt charged.

- A task says why it stopped. The task representation on REST, gRPC, the
  embedded transport and the Go and TypeScript SDKs now carries
  `charged_attempts`, `effective_budget`, `fault_class` and `fault_origin`
  (derived by the server on every read, never stored), plus
  `conclusion_reason` and `block_fault_class` on gRPC and the SDKs. The
  counters and the block triple (`attempts`, `environment_faults`,
  `question_attempts`, `conclusion_reason`, `block_kind`, `blocked_reason`,
  `block_fault_class`) are always present on the JSON representation instead of
  disappearing when zero (#947).
- The Tasks page and the task detail page badge why a task stopped: an
  environment fault (naming its class), a failure of the work, a lost node, or
  a park awaiting an owner ruling, so the four no longer all read `failed` or
  `blocked`. Charged attempts and the budget come from the server, so a
  question refunded by the engine is no longer counted against the budget on
  the page (#947).

- **The jobs listing now names the forge issue behind every row, on every
  page.** `JobStatus` gained `source` — the origin of the TASK the job is an
  attempt at, in the task's own `{kind, ref, url}` shape — and
  `ListJobsPage` fills it for the page it answers, memoised per task. The
  Jobs view's `#N` chip read this from `orchestratorStore.tasks`, which since
  the listings became server-paged holds ONE page of twenty-five tasks: the
  chip rendered for whichever jobs happened to have their task on that page
  and blanked for the rest, which on page 2 of jobs is nearly every row. No
  task filter could express "the tasks behind these jobs", so the view had no
  second request to fall back on either. The chip now reads the row it is
  rendering, and needs no tasks loaded at all.

- The projection runs **after the page is cut**, which is the one thing
  `ListJobsPage` does beyond its unpaged twin plus `ApplyPage`: a tenant with
  two thousand jobs names nearly as many tasks, and resolving them all to
  answer a page of twenty-five would make the page cost the collection. It is
  memoised by task, so a task's whole attempt history costs one task read. A
  task that cannot be read leaves the row with no source rather than failing
  the page — the same rule `runner` follows on the sessions listing.

- The field is carried by **every** transport: REST (and the QUIC and Unix
  transports that delegate to it), the embedded transport (on `JobSummary` and
  on `GetJobStatus`'s `JobStatus`), the MCP `quicbaas_orchestrator_list_jobs`
  and `quicbaas_orchestrator_get_job_status` tools (which omit the key
  entirely when the job's task records no origin, so "no issue" reads
  differently from "blank issue"), the Go SDK, the TypeScript SDK, and
  gRPC — `OrchestratorJobSummary`
  and `OrchestratorGetJobStatusResponse` gained a `source` of the same
  `TaskSource` message a task already carries. `GetJobStatus` fills it
  alongside the rest of the task provenance, so the detail read and the
  listing agree.

- The gRPC listing takes no page fields, so it now reads the PAGED verb with
  a nil page: that is the verb the projection lives in, and a nil page cuts
  nothing and orders by started_at descending — the order the unpaged listing
  already sorted itself into. Same jobs, same order, with the source on them.
  Answering the whole listing costs one task read per DISTINCT task in it, on
  a call that already materialises every job the tenant owns; the request's
  `task_id` narrows the jobs before the projection runs, so a consumer that
  wants to pay less asks for less.

- **`barrier enable-encryption --transport rest` works, and `--tenant`
  migrates that tenant.** The go-qrdb wire mount
  `POST /v1/barrier/enable-encryption` was bound to the quicbaas `/api/v1`
  handler, so go-qrdb's REST transport — the client behind the CLI verb and
  `Security().Barrier().BarrierEnableEncryption` — could not drive it: the
  handler required `target_strategy` where go-qrdb sends `strategy`
  (`validation error: target_strategy is required`), answered `204` where the
  client decodes `{status, scope}` (a JSON EOF even on success), and silently
  dropped the body `tenant_id`, so a tenant migration ran against the SYSTEM
  barrier. The mount now has its own handler that speaks go-qrdb's wire
  verbatim: `strategy`, body `tenant_id` as the scope (empty = system), and
  `200 {"status":"migration_started","scope":"system"|"tenant"}`. It
  authorizes the scope the body selects: `seal:enable_encryption` against the
  system tenant, or `tenant_barrier:enable_encryption` against the named
  tenant. The decision is the embedded qrdb node's own authorizer, so role
  grants and a platform app token's `scp` scopes are both honoured. A tenant
  admin can migrate its own barrier, but not the system barrier or another
  tenant's. The route is registered identity-gated, and the
  service still binds a tenant-scoped migration to the caller's own tenant
  (#990).
- **`POST /api/v1/barrier/enable-encryption` rejects a body `tenant_id`.**
  The route's scope is its path — the system barrier — and it used to drop a
  body `tenant_id` silently and migrate the system barrier anyway. It now
  answers `400` without touching the barrier; per-tenant migrations use
  `/api/v1/tenants/{tenant_id}/barrier/enable-encryption` (#990).

- **A worker session whose pooled provider account rotates under it now
  resumes its conversation instead of losing the round.** A session
  materializes its provider credential once, at spawn, and never re-reads it,
  so a host refresh, an OAuth renewal or a rewritten account secret left every
  open session presenting a credential the provider had stopped honouring. The
  next prompt died in about 2.5 s as `api_error`, the runner refunded the
  attempt and re-dispatched, and the round's work was done over in a fresh job
  (three review rounds lost in one day: #965, #980, #982).

  Before every prompt the SDLC runner now asks whether the credential its
  session holds is still the account's (`SessionAccountFreshness`). Every copy
  of an account's material carries a **generation** — stamped into an inline
  envelope by the write that stores it, or the version of a referenced
  account's secret — recorded on the session before its container starts,
  carried to and back from fleet hosts on the released credential and the spawn
  response, and compared against the account's authority rather than a
  metadata mirror. A left-behind session is replaced before the turn is spent:
  its work is pushed, it is closed, and a new session is spawned on the same
  branch, in the same workspace and round, with no attempt charged.

- **An account whose login the provider rejects leaves the pool and asks for a re-login.** Before this, a codex `401 ... sign in again` failed the turn as `codex (8591 bytes of stderr withheld)`, the account stayed `active`, and every review dispatch walked into the same refusal every five minutes. The backend that ran the CLI now recognises a rejected login (401, expired or already-used refresh token, "sign in again", "Please run /login") and sends the verdict across the daemon wire. The control plane puts the account in `error` with a `re-login needed:` last error, and the inbox asks for a re-login. The SDLC worker rolls onto another account, the attempt is refunded (`account_auth_rejected`), and a spawn fails over to the next Agent.

- A command the engine runs in a session's container — a review's or
  triage's checkout, a delivery's verification and publish — now runs on the
  fleet agent that holds that container, over a new authenticated,
  tenant-scoped `AgentRuntime.ExecSession` RPC (bounded output cut on a rune
  boundary and carried as bytes, so non-UTF-8 output survives; deadline),
  instead of on the daemon's own container runtime, which does not know it.
- The first workspace pin is stored strictly: a refused write closes the
  session and parks the job (`WorkspacePinPersistError`) rather than
  proceeding with a pin no durable record holds.

- An operation on an existing remote session (prompt, status, exec, close) is
  routed to the agent that holds it or fails with
  `SessionHostUnavailableError`; it no longer falls back to the local backend,
  whose session-not-found closed the record while the remote container ran on.
  Heartbeat freshness now decides only where a NEW session is placed.
- A job's workspace pin is persisted when its first spawn returns, not at the
  next state transition, so a crash during checkout cannot lose it.

- A pinned spawn whose agent resolved (heartbeat still fresh) and then never
  answered is `WorkspaceAgentUnavailableError` and parks, instead of an
  ordinary unreachable-agent requeue that let the next attempt clone afresh
  elsewhere.

- A workspace spec directory — the forge token, in plaintext — no longer
  outlives its session on disk: every host removes all of them at startup,
  before it accepts a spawn, since no session survives a restart; and the
  token's in-memory copy is zeroed once written or sent.

- The fleet resolver no longer dispatches to an agent whose last heartbeat is
  older than `orchestration.heartbeat_timeout`. A crashed agent kept its
  "running" status and received work until it was deregistered by hand; every
  review routed to it failed on a refused connection.

- **A review is not started when its reviewer has no usable account.** The dispatcher now asks whether the seat's Agent can draw any usable pooled account before it creates a review job. When every account is errored, revoked or over budget, the review is held: no job is created, the account's Needs-you item says what to fix, and the next sweep dispatches the review once an account is usable. Previously a dead codex login produced a failing review job every five minutes.

- **A context repository edited onto a project after `sdlc bind` is checked before the worker clones it.** Bind was the only place a project's repositories met `sdlc.repo_hosts`, so a context repository added with `project update` afterwards — an `http://` URL, an `ssh://` one on a host other than the project's, a host off the allowlist — or an allowlist that shrank under a bound project, reached the worker and failed its clone. Every runner now repeats the bind check when it opens a workspace, and a refusal parks the task for an operator, naming the repository, with no attempt charged (go-quicbaas#770).

- A ruling that readmits a task now hands its issue back to the factory:
  the trigger label goes on and the park labels come off. The first attempt
  after a park re-reads the issue, so the worker sees the ruling.
- The MCP orchestrator task, job and attention tools honour `tenant_id`, and
  fall back to the caller's binding, as REST does. Before this,
  `attention_list` and `attention_resolve` refused calls with "invalid
  tenant_id" even when a tenant was passed.
- A running job's heartbeat reads its task under the job's own tenant, so a
  task blocked elsewhere now ends its job.
- Needs-you no longer reports a tenant with no per-tenant barrier as
  "Your barrier is sealed". qrdb answers that tenant `sealed: true,
  initialized: false`, and the alert now needs both flags.
- `GET /api/v1/tenants/{tenant_id}/barrier/status` answers from the
  embedded qrdb node again. It used to return 501. The co-hosted go-xkms
  module no longer mounts its host-inert `/api/v1/tenants/` routes, which
  collided with quicbaas's under a differently named wildcard. The
  module-overlap test now compares route shapes, not spellings.

- **KMS key rotation fires exactly once on a cluster.** The cryptoperiod scan
  (PCI DSS 3.6) ran on its own timer on every node with no leader check or
  claim, so a cluster rotated each due key once per node. It is now the
  `kms.rotation` scheduler system job: cluster-wide, dispatched by the leader
  only, with each firing arbitrated by the firing claim. The standalone timer
  loop (`KMSRotationScheduler`) is gone. Rotation policy semantics are
  unchanged; `KMSRotationScanInterval` must now be a whole number of seconds.
  The scheduler gains `RegisterSystemJob` — platform-declared jobs under
  reserved IDs (at or above `SystemJobIDFloor`), installed idempotently on every
  node and re-armed after a failed run.

- **Review and triage jobs take a fleet slot in the admission plan.** The plan
  counted fleet load through the project-budget rule, which leaves review and
  triage jobs out, while the fleet capacity check counted them because they
  run a container. The plan now counts through `JobLease.ClaimsWorker`, the
  fleet check's own predicate, so it no longer hands out slots the check then
  refuses. They remain off the project budget; a dormant job is off both.

- **A Claude worker with no model named no longer runs on Sonnet.** The
  `claude` ACP backend in `quicbaas agent serve`, the embedded agent and the
  daemon's in-process orchestration was built with an empty default model,
  which hands the choice to Claude Code — and Claude Code's own default is
  `claude-sonnet-5`, below the Opus floor for coding work. An SDLC binding
  that left `worker.model` empty therefore ran every task on the utility
  tier without saying so. Each of those backends now defaults to
  `DefaultClaudeModel` (go-quicbaas#1012).

- **A restart no longer dispatches a second job for a task whose job it just resumed.** The task dispatcher started with the engine, so its first sweep ran before job recovery had re-acquired the resumed jobs' leases. It saw each task naming a job that "holds no live lease", released the task back to the queue as stranded, and later dispatched a second job that superseded the resumed one, throwing its in-flight review or turn away. This happened on every restart. The dispatcher now starts as the last startup step, after `recover_jobs` (go-quicbaas#1064).

- **Triage never hands a tracking checklist to a worker.** The charter has a new check, ahead of "scoped to one pull request": an issue that tracks other work — child issues, checkboxes over several changes, or a body that calls itself a tracker or epic — is `not-actionable`, left for a person, with a one-line reason. Two "Release readiness" trackers (go-blockstore#75, go-frost#30) whose own bodies said "This is a tracking checklist, not work" had been marked ready, and both workers stopped on owner questions.

### Testing

- **Every first-boot refusal is mutation-verified at its source (#60).** The
  earlier tests stubbed the IAM seam, so they showed that the caller refuses a
  `NoAdministratorError` but not that one is ever produced. Reverting the
  producer to warn-and-carry-on left the suite green. A fresh-install fixture
  (`pkg/server/first_boot_fresh_install_test.go`) now reaches the producer on
  a real node where no first-boot has run. It can also stop qrdb's own
  first-boot after the built-in roles are written and before the admin user
  is created. Each of these mutations now fails a test:
  - the refusal reverted to a warning
  - a role-name resolver that never resolves
  - completion inferred from qrdb's own artifacts
  - the undelivered-bundle guard disabled

## [0.12.0-alpha] - 2026-09-23

Takes the stack to go-xkms v0.17.0-alpha. Its endorse-01 fix (go-xkms#634)
lets a TPM without a manufacturer EK certificate enroll an IDevID, and the
cluster CA passphrase is now held in protected memory. Following go-xkms, the
FIDO2 MCP tools take the login key as `email`.

### Breaking

- **The FIDO2 MCP tools take the login key as `email`.** go-xkms v0.17
  removed the `username` wire alias (go-xkms#628), so the SDK's MCP
  transport, which forwards the go-xkms request unchanged, sends only
  `email`. `xkms.fido2.beginRegistration`, `beginAuthentication` and
  `finishAuthentication` required `username` and would have refused every
  SDK call. Their schemas and handlers now use `email`, and a regression
  test drives them with SDK-serialized requests. **Breaking** for any other
  MCP client that still sends `username`.

### Added

- **`cache.CacheManager.Done()` and `kms.KeyCache.Done()` report when a
  manager's background cleanup goroutine has exited.** Each channel is closed
  only when that goroutine exits, and `Close` waits for it, so an open channel
  means the goroutine is still running. A cache manager with no L1 TTL starts
  no goroutine, and its `Done()` is closed from the start.
  `CacheManager.Close` now waits on that channel instead of a WaitGroup.

- **A FIPS-activated process refuses an unapproved DEK algorithm instead of
  using it.** ChaCha20-Poly1305 stays a data-encryption-key option, and FIPS
  activation is what takes it away (owner ruling 8): `kms.defaults.algorithm`
  is refused at startup, and `CreateDEK` / `RotateDEK` are refused at the
  call, both with a typed `*fips.AEADNotApprovedError` naming the operation,
  the algorithm and the approved set. Nothing is silently substituted — a
  deployment that asked for ChaCha20 and got AES without being told would hold
  a key its configuration does not describe.
- **SHA-256 is selectable for consistent-hash placement.** blake2b remains the
  ring default — placing a key decides which node owns it, which is not a
  cryptographic security function — and `hash.Select` now resolves a
  configured name ("blake2b", "sha256", "fnv1a") to its function, with a typed
  `*hash.UnknownAlgorithmError` for anything else so a ring is never built
  with a hash other than the one that was asked for.
- **`make test-fips-conformance`** runs login, envelope encryption, the DEK
  gate, placement hashing and config validation under `GODEBUG=fips140=only`,
  where the module refuses unapproved algorithms rather than deprioritizing
  them.

### Changed

- A job waiting in `reviewing` no longer holds one of its project's
  `max_concurrency` slots (go-quicbaas#978, owner ruling 2026-09-22). The
  quota now bounds only the states that bear a worker — initializing,
  executing, validating, re-delegating and completing. A runner declares its
  worker-free states with `JobStateSpec.OffProjectBudget`; the sdlc runner
  declares reviewing, cleanup and escalating. The envelope moves the job's
  lease off the budget on entering such a state and back on through the
  project's admission on leaving it. A review or CI round asked for while the
  project is full **waits** for a slot, and is queued ahead of new work
  (`JobLease.AwaitingSlot`), rather than failing. The lease, the one job per
  task, and the stall detector's bounds are unchanged. On the burn-in fleet two
  jobs parked on CI and codex review held both of go-quicbaas's slots, and
  the next ready task sat pending while no worker ran anywhere.

- `sdlc.ForgeFactory` and `sdlc.NewForgeBackend` take the node's
  `sdlc.ForgeTransport` as a third argument; a zero value takes the defaults.

- **go-xkms v0.17.0-alpha.** It carries the endorse-01 fix (go-xkms#634): an
  EK certificate issued for a TPM with no manufacturer EK certificate now
  records the TPM's tcg-at-tpmManufacturer code where a later enroll-01
  reads it. Before this, every IDevID enrollment of such a TPM failed with
  `500 Failed to sign TCG-CSR-IDEVID`. The endorse-01 client asserts the
  code from `TPM_PT_MANUFACTURER`; the server validates it and holds it to
  any code the account's EAB binds. The release also brings the go-xkms
  compat cleanups and the protected-memory batches (go-xkms#587).

### Fixed

- The Software Factory worker image carries `cryptsetup`, and
  `make test-worker-image` asserts it. go-luks2's unit tier runs LUKS2
  conformance tests against the reference implementation and fails them by
  design when the binary is absent, so every go-luks2 delivery failed
  verification regardless of the change (#1003).

- **`TestServer_Shutdown_Orphaned{Cache,KMS}Manager_IsReleased` no longer
  flake (#1019).** The old tests counted goroutines across the whole process
  that were sitting in the cleanup frame. The count missed a goroutine that
  had been created but not yet scheduled. Parallel tests starting and stopping
  their own managers also changed it. Each test now watches the `Done()`
  channel of the one manager it orphans.

- An approved pull request that conflicts with its base is now sent back to
  the worker as a rebase round on the same branch. Before this, the merge was
  retried until the attempts ran out and the attempt was charged as a failure
  of the work. Gitea answers "Please try again later" both while it checks a
  pull request and when the pull request conflicts, so the merge is still
  retried within its bound. When the bound is spent, a pull request that is
  still not mergeable on the approved head is reported as
  `MergeConflictError`. The runner then prompts the worker (`merge_conflict`)
  to rebase onto the latest base, keep both sides' intent and re-run
  verification. The new head is reviewed again, and the round counts against
  `max_review_rounds`, so a pull request that keeps conflicting still
  escalates. Measured on go-truststrap#64 (2026-09-22); go-quicbaas#1007.

- **A reviewer reply that stated no verdict no longer throws the whole review
  away.** Measured on the burn-in fleet (2026-09-22, PR #983, review job
  `c64bd251`): the reviewer had read the entire diff and ended its turn on a
  progress note — "I'm finishing the checks around forge mergeability" — with
  no `SDLC-REVIEW:` declaration. The review runner refused it, failed the job
  and closed the session, and the review sweep then spawned a fresh container
  to re-read the same change from nothing. When a reply carries no declaration
  at all, the **same** reviewer session is now prompted once more — "Your
  reply stated no verdict. Finish your checks and end with the `SDLC-REVIEW:`
  declaration and findings." — audited as `sdlc:review_reprompted` and
  counting as neither a review round nor a new review job. The reminder
  reaches the same *conversation*: the codex exec transport now resumes the
  thread its first turn started (`codex exec resume <thread> -`), so the
  reviewer still holds the charter, the change and its own analysis. The
  reminder runs under a real deadline, `ReviewTurnTimeout` (one hour), and a
  reviewer that never answers it is cancelled, failing the job with
  `ReviewRepromptTimeoutError`. A second declaration-less reply is
  refused exactly as before, as are the two refusals that are not a missing
  declaration: an unknown code, and a declaration with nothing above it.

- **Envelope field encryption no longer fails closed on a FIPS-activated
  host.** The AES-128 path built its AEAD with `cipher.NewGCM` and supplied
  its own nonce, which the Go Cryptographic Module refuses under
  `GODEBUG=fips140=only` ("use of GCM with arbitrary IVs is not allowed"), so
  every encrypted field failed on exactly the regulated hosts the FIPS build
  exists for. It now uses `cipher.NewGCMWithRandomNonce`, the approved
  construction, which prepends the same 12-byte nonce to the same
  ciphertext — fields written by either form interoperate and no migration is
  needed.

- **A slow forge no longer fails work that succeeded, or charges the task for
  it** (go-quicbaas#1034). Every Gitea call ran under one 30-second client
  timeout; under CI load a triage listing, a review read and a squash merge
  missed it — and the merge had landed, so the job was recorded failed on a
  change that was on `main`. A create-PR that timed out after Gitea opened the
  pull request would have been refused as a duplicate on retry.
  - Per-call deadlines: reads `sdlc.forge.read_timeout` (30s), light writes
    `write_timeout` (1m), merge and create-PR `heavy_write_timeout` (5m).
  - Unanswered reads (timeout, dropped connection, 502/503/504) are retried up
    to `read_attempts` (3) with backoff from `retry_backoff` (1s); exhaustion is
    a typed `ForgeRetriesExhaustedError`. A status the forge itself returned is
    final.
  - Writes are never blindly repeated. An unanswered merge re-reads the pull
    request (merged is success; open and mergeable goes to the bounded merge
    retry). `CreatePullRequest` adopts the open pull request for the same
    head -> base from the same repository (a fork's same-named branch is
    never adopted; `ForgePullRequest.HeadRepo` carries the source) — before creating, after an unanswered create, and on Gitea's
    409 duplicate refusal. Idempotent, read-back-verified writes (labels,
    status, close) are replayed; the rest surface
    `ForgeWriteUnconfirmedError`. One table, `giteaWritePolicies`, holds every
    write's policy.
  - A job that ends on a forge that did not answer is classified
    `forge_unreachable`: refunded and requeued under the consecutive-fault
    bound instead of charged to the work.

- **The cluster CA passphrase is sealed at the composition root.** go-xkms
  v0.17 holds `clustercasdk.KeyProtection.Passphrase` as a `*secure.Secret`.
  `Server.clusterCAKeyProtection` now seals `ca_key_passphrase` into an
  enclave, and when protected memory is refused it fails the cluster CA
  (`ClusterCAPassphraseError`) instead of running with passphrase
  protection off.

## [0.11.1-alpha] - 2026-09-22

Fixes two defects that make v0.11.0-alpha unusable as a composition root. A
v0.11.0-alpha CLI cannot unseal a node over REST, and no identity whose role
holds a go-xkms permission (`keys:read`, `keys:write`, `keys:update`,
`ssh:use`) can log in. Downstream consumers, go-trusted-platform first among
them, should take this release rather than v0.11.0-alpha. It also moves every
`github.com/jeremyhahn/*` stack module to its latest tag (go-xkms
v0.16.0-alpha, go-quicraft v0.13.1-alpha, go-frost v0.3.0-alpha), makes a
failed `Server.Start()` release everything it had built, and ships the
filterable, faceted list surfaces with a contrast-tested web UI palette.

### Breaking

- **`GET /api/v1/barrier/recovery/status` answers `has_keys`, not
  `has_recovery_keys`** (#993). The REST body now matches go-qrdb's
  `BarrierHasRecoveryKeysResponse`. The TypeScript SDK field is renamed to
  match. gRPC and MCP keep `has_recovery_keys`. See Fixed.
- **Barrier credentials are base64 on the REST wire** (#989). The barrier
  REST request types are aliases of go-qrdb's, where a credential is `[]byte`.
  A client that builds the JSON body itself must base64-encode
  `secret`/`passphrase`; the TypeScript SDK's fields for them now carry
  base64. The Go SDK encodes `[]byte` automatically. Shamir share fields
  stay plain strings. See Changed and Fixed.

### Security

- **On every return path, not only the successful one, the credential slice a
  barrier request field holds is wiped.** `encoding/json` populates earlier fields before it reports
  a later field's type error, so a body carrying a well-formed `secret` and a
  malformed `threshold` left the plaintext on the heap — as did every
  validation branch that answered 400 between the decode and the service call.
  The per-tenant `barrier/unseal` route never wiped its `key` at all.
  `defer secure.Wipe(req.Secret)` could not cover either, because `defer`
  evaluates its arguments immediately and captures the nil slice that exists
  before the decode runs. The cleanup is now registered before the decode and
  reads the field through a pointer, so it zeroes whatever the decode actually
  produced. The guarantee is stated narrowly on purpose: it covers that slice
  and every alias of it, and not an allocation `encoding/json` made and then
  dropped — a duplicate JSON key that re-assigns the field, or the decoder's
  scratch buffer on a malformed value. Those are unreferenced and collected but
  never zeroized, and nothing in this package can zeroize them; go-qrdb states
  the same limit for the encode side.

### Added

- **The `Start()`-failure cleanup contract is stated where embedded callers
  read it** — `Server.Start`, `Server.Shutdown`, the Go SDK (`sdk/go/doc.go`,
  `sdk/go/README.md`), `docs/go-sdk/api.md` and `docs/composition/user.md`:
  `Start` does not unwind, so a non-nil error from it MUST be followed by
  `Shutdown`, and the deferred `Shutdown` therefore belongs immediately after
  `NewServer` rather than after a successful `Start`. Every embedded-server
  example is updated to that ordering, and the two in-tree embedded callers
  (`cmd/quicbaas`) now follow it.

#### Every list endpoint can be filtered, faceted and drilled into

Paging (#968) made the listings answerable; it did not make them
**askable**. A page of twenty-five jobs newest-first is not how an operator
finds the two that agent-3 failed, and the Tasks view could not answer "what
is this daemon working on" at all — a task record names no agent.

Every orchestrator listing now takes the narrowings its view offers, and every
list response carries the counts a filter bar renders beside each choice:

- **tasks** — `statuses`, `project_id`, `agent_id`, `job_id` (plus the
  existing `auto_spawn`), and `sort=attempts` for "which tasks have burned the
  most attempts";
- **jobs** — `agent_id` beside the existing `task_id`, `runner`, `project_id`,
  `statuses` and `job_ids`, and `sort=agent_id`;
- **sessions** — `project_id`, `job_id`, `runner` and `agent_id` beside
  `backend` and `status`, and `sort=runner`;
- **agents** — `status` and `backend`, where `backend` is MEMBERSHIP: a daemon
  serving claude, codex and opencode from one record matches all three;
- **workflows** — `project_id`, `mode`; **projects** — `autonomous`;
  **accounts** — `provider`, `status`.

`agent_id` on tasks and `runner`/`agent_id` on sessions name something the
record does not carry: they live on the attempt's job, and the daemon resolves
them in ONE pass over the tenant's jobs rather than one read per row.

**The counts are standard faceted search**, and the order of operations is the
contract: search, THEN count, THEN narrow. Selecting `statuses=blocked` leaves
the counts beside `pending` and `completed` intact, so an operator can change
their mind without clearing the filter first — `total` is what was selected,
`facets` is what each other choice would yield. A listing the server did not
page carries no counts: an internal sweep renders no filter bar and must not
pay for one.

**An unknown filter value still matches nothing rather than failing** — an
agent id may legitimately name no record — with two deliberate exceptions that
are now `400` with a typed error: a `statuses` value outside the state enum,
and a `sort` field outside the allow-list. A state the engine does not have
cannot be a question about this tenant's records, and answering "there are
none" would report the caller's typo as a fact.

Wired across REST, MCP, the embedded transport, the Go SDK (client + REST
transport) and the TypeScript SDK, with the facets under `facets` in every
envelope. `Task.agent_id` is derived on read and zeroed on write, like
`Account.Default`: it is the job's fact, and a copy persisted on the task
would be stale for every attempt after it.

#### Faceted filters, a visible sort affordance, and a pager at both ends of every list

- **Every list page can now be narrowed by the things it is made of.** The
  deployed Tasks and Jobs pages offered a handful of chips — All /
  Auto-spawned / Queued, Active / Completed / Failed — and no way at all to
  ask for one project's blocked tasks or one agent's failed jobs, which is
  the question an operator actually arrives with. `FilterBar`
  (`cmd/quicbaas/frontend/src/components/core/FilterBar.svelte`) renders one
  chip group per facet, each chip carrying the COUNT of records behind it, so
  "how many jobs failed" is answered before anything is clicked. Tasks narrow
  by status, dispatch, project and agent; jobs by state, runner, project and
  agent; sessions by status, backend, role, project and agent; workflows by
  mode and project; the fleet by status and backend; projects by dispatch;
  accounts by status and provider.
- Status on Tasks and state on Jobs are MULTI-select, because the endpoints
  take `statuses` and "pending or blocked" is one question rather than two
  lists to reconcile by eye. A bounded vocabulary renders as chips; an
  unbounded one — a project, an agent — renders as a picker, because a chip
  per project is a thousand chips.
- **The counts come from the answer and degrade rather than disappear.** A
  listing's `facets` member is counted over the searched set BEFORE its own
  filters, which is what makes a count useful: it says what picking a value
  would do. A daemon that sends no `facets` gets the declared vocabulary
  without counts, and a value the server counts that this build never
  declared is still offered — a state added server-side does not become
  unaskable until the UI is rebuilt.
- **The pager renders at the top of every table as well as the bottom**, from
  one piece of state, with the `1–25 of 1,987` label and the rows-per-page
  selector at the top. A pager only under twenty-five rows is below the fold
  on every laptop in the building, which is how a paged table gets reported
  as having no pagination at all.
- **A sortable header says so.** Every sortable column carries a sort icon —
  neutral when unsorted, an arrow when sorting — with a hover state and a
  "Sort by …" tooltip; an unsortable header carries none, which is how the
  two are told apart without clicking.
- **A narrowed list is a link.** Filters join page, size, sort and search in
  the route hash under the table's own key —
  `#/tasks?tasks_status=pending,blocked&tasks_project=<id>` — so a filtered
  view can be pasted into an issue. `routeTasks(projectId)` now builds
  `?tasks_project=`, the table's own facet, rather than the parallel
  `?project=` grammar it used to invent; the chip that shows the narrowing is
  the control that clears it.
- **Drill-down.** Ids are links: a task's project opens that project's tasks,
  its agent opens the agent, its session and job ids open the record. A
  detail page's Back returns to the list AS IT WAS LEFT — narrowed, sorted,
  on the operator's page — rather than to a bare route that throws away the
  filters they used to get there.

#### The TypeScript SDK spells every listing's own filters

- `TaskPageParams` gains `agent_id` and `job_id`, `JobPageParams` gains
  `agent_id`, `SessionPageParams` gains `project_id`, `job_id`, `runner` and
  `agent_id`, and `AccountPageParams` gains `status`. The workflows and
  projects listings get `WorkflowPageParams` (`project_id`, `mode`) and
  `ProjectPageParams` (`autonomous`) instead of sharing the bare `PageParams`
  and silently dropping anything a caller passed.
- `PageResult` gains `facets` — the per-field count of the matched set —
  ABSENT rather than empty when the endpoint counted nothing, because "nobody
  counted" and "every value has none" are different answers. `adoptFacets` is
  exported for a consumer normalising its own fetch.

### Changed

- **The barrier REST request shapes are now type ALIASES of the go-qrdb
  transport types, not local copies of them.** The stack is pre-v1 with
  exactly one wire format, and `go-qrdb/sdk/go/transport` is where it is
  written down; a mirror of those structs is a second copy of one contract
  that drifts in silence, which is how the defect above shipped. A field
  renamed or retyped upstream is now a compile error here.
- **A barrier credential is base64 on the REST wire, on every client.** A
  request whose credential is not well-formed base64 is refused with 400 and
  never reaches the barrier. That is the whole of the protection and it is
  stated narrowly on purpose: a raw credential that happens to be valid base64
  — `password` is one — decodes into DIFFERENT bytes and is used as the
  credential with no complaint, so a client must encode rather than rely on
  being told off. The TypeScript SDK's `secret` / `passphrase` fields are
  documented and tested as base64 accordingly, matching the byte-slice
  convention the rest of that SDK already follows. Share fields (`share`,
  `shares`, `keys`) are unchanged: a Shamir share is already a printable
  encoding and go-qrdb keeps it a `string`.

#### A real design system for the web UI, and status pills that don't wash out

- **A single, contrast-tested palette drives every colour token.** The old
  theme blocks picked lightness/chroma by eye and it showed: solid
  `badge-success` measured 3.4:1 white-on-green in light theme, the dark
  theme never declared `*-content` colours for its semantic tokens at all
  (daisyUI's auto-derived contrast was the only thing standing between a
  badge and invisible text), and the `/25`–`/60` muted-text opacity
  modifiers used across ~40 view files true-blended to well under 4.5:1 in
  BOTH themes. `cmd/quicbaas/frontend/src/lib/theme/tokens.ts` is now the
  palette of record — every base surface, every semantic solid fill, and
  every StatusBadge tone, as hex, for both themes — and
  `test/themeContrast.test.ts` grades all 55 foreground/background pairs
  against WCAG AA on every run. `src/app.css` carries the same values
  restated as `oklch()` (daisyUI needs the CSS-variable form; a comment at
  the top of each file points at the other). The four `text-base-content/NN`
  opacity tiers now resolve to two dedicated, AA-passing tokens via a CSS
  override, so every existing call site is fixed without a 40-file edit.
- **StatusBadge renders a soft tinted pill, not a saturated fill.** A pale
  (light theme) or deep (dark theme) tint of the status's tone sits behind
  the text; the text is the SAME tone's deep or vivid colour, never white
  stamped over a colour that may or may not have enough contrast to carry
  it. Proper padding (`px-2.5 py-1`, `rounded-full`) replaces the cramped
  `badge-sm` that produced the "no padding" complaint on the Jobs State
  column. One tone table, `STATUS_TONES`, covers job states, task statuses,
  session states and agent statuses; `AgentFleet`'s hand-rolled
  `badge-xs {success|error|ghost}` switch is gone in favour of the same
  component every other list uses.
- **FilterBar stops chips from one facet bleeding into the next.** Each
  field now renders inside its own bordered row instead of every field's
  chips sharing one flex-wrap run — wrapping happens within a field, never
  across two. A field whose vocabulary exceeds 8 values (the job lifecycle
  is 13 states) shows the first 8 plus a "+N more" disclosure; a value the
  operator has actually selected is never among the ones hidden by it. The
  "Filtered by" row above the groups is now a calm tinted chip in the
  primary tone instead of a solid `badge-primary` block. The URL grammar,
  the loader contract, and every existing `data-testid` are unchanged —
  `FilterBar.test.ts`, `DataTable.test.ts`, `JobsView.test.ts`,
  `TasksView.test.ts` and `SessionList.test.ts` pass without modification.
- Job states gained explicit tones instead of falling through to `info`:
  `validating`/`reviewing` read as active work (same tone as
  `executing`/`assigning`); `initializing`/`decomposing`/`scheduling` and
  `completing`/`cleanup` read as informational setup/wind-down phases.

- **Every `github.com/jeremyhahn/*` stack module is on its latest tag** (#1002), in
  both `go.mod` and `sdk/go/go.mod`:

  | Module | From | To |
  | --- | --- | --- |
  | `go-xkms`, `go-xkms/sdk/go`, `go-xkms/xkey` | v0.14.0-alpha | v0.16.0-alpha |
  | `go-quicraft` | v0.11.0-alpha | v0.13.1-alpha |
  | `go-frost` | v0.1.8-alpha | v0.3.0-alpha |

  `go-qrdb` (and `sdk/go`) v0.19.0-alpha, `go-enclave` v0.5.0-alpha,
  `go-auth` v0.2.0-alpha, `go-codec` v1.4.0, `go-objstore` v0.3.0-alpha,
  `go-signal` v0.2.0-alpha, `go-libsignal` v0.2.0-alpha and
  `go-truststrap` v0.4.0-alpha were already the latest tags. `golang.org/x`
  modules moved with them (`crypto` v0.57.0, `sys` v0.48.0, `text` v0.42.0,
  `sync` v0.23.0, `term` v0.46.0, `mod` v0.41.0).

  Two go-xkms API changes are absorbed:

  - `KeyConfig.Password` is now a `SecretValue` rather than a string. The CA
    root-key password resolved from `ca.root_key_password` is moved into the
    key config by custody transfer, so the plaintext no longer passes through
    a Go string and the `SA1019` suppression is gone (`pkg/server/lifecycle.go`).
  - go-xkms's REST CA contract gained `CRL(ctx)`, the read-current-CRL verb
    behind its `GET /ca/crl`. `xkmsCAServicer` implements it over
    `TrustedCA.CRL`, wrapping failures in `XKMSCAOperationError`
    (`pkg/api/rest/xkms_ca_servicer.go`). QuicBaaS does not yet route a
    `GET /api/v1/xkms/ca/crl`; `POST` (force-regenerate) is unchanged.

### Fixed

- **A failed `Server.Start()` no longer strands the resources it had already
  built.** `Shutdown` now reaches the two whose owner may never exist after a
  partial start — the cache manager, created in `startService` before the
  service facade that closes it, and the qrdb audit sink plus seal strategy,
  created before the node they are injected into. Previously a `Shutdown`
  following a failed `Start` skipped all three, because each was guarded on
  the owner that the failure had prevented from being built, leaving a
  cleanup goroutine, an open audit file and a TPM session behind. The
  facade-owned path is untouched, so a successful boot tears down exactly as
  before.

- **Recovered tenant databases are now closed on shutdown.** `startDatabases`
  builds a qrdb `Manager`, and `Manager.OpenAll` opens every tenant database
  found on disk — but the manager was a local variable handed to a
  `DatabaseService` and on to the facade, and the facade's `Close` never
  reached it. Nothing did. So a `Start` that failed at any step after
  `startDatabases`, *and equally a `Start` that fully succeeded*, left a
  directory of open stores that no teardown path could close. The `Server`
  now takes ownership of the manager the moment it is built — before
  `OpenAll` opens the first database, so the window in which a handle exists
  without an owner is empty — and `Shutdown` closes it after the facade,
  whose `DatabaseService` routes into it.

- **A failed messaging start no longer orphans its notification hub.**
  `PushService.Start` launches the hub goroutine before its readiness wait,
  and both ways that wait can fail — a cancelled context, and a hub that
  never came up — returned with the goroutine still running and its context
  uncancelled. It was unreachable afterwards by construction: `Stop` returns
  immediately while `running` is false, and `running` is only set on success,
  while `Server.startMessaging` assigns `s.messagingService` only after
  `Start` returns, so `Shutdown` saw a nil field. `Start` now unwinds itself
  on both paths, cancelling the hub's context and *joining* the goroutine, so
  the hub is provably gone by the time the caller has the error and no
  teardown call is needed at all.

- **The job scheduler can no longer outlive the shutdown that stopped it.**
  The service facade started its `SchedulerEngine` from a goroutine, so a
  teardown that ran before that goroutine was scheduled — exactly what a
  `Shutdown` after a failed `Start` does — called `Stop` on an engine that
  was not running yet, was told "not running", and then watched the queued
  `Start` bring a poll loop up against storage the same teardown had already
  closed. The builder now starts the engine synchronously (`Start` launches
  its own loop and returns, so nothing is deferred by doing so), and
  `SchedulerEngine.Stop` is terminal even when it arrives before the matching
  `Start`, so a late `Start` refuses instead of resurrecting the loop. The
  error `Stop` returns for a not-running engine is unchanged; only the
  recorded state is.

- **The data-plane barrier's sealing strategies now have an owner.**
  `buildDataPlaneBarrierService` returned the pebble seal sub-store as its
  only `io.Closer`, so the strategies it built alongside were released by
  nobody: not the caller, which stores that closer and nothing else; not the
  barrier, which does not own its strategies; and not `stopQRDBNode`, whose
  `Server.sealStrategy` is a *different* instance from a separate build call.
  With a hardware seal strategy configured and node sealing disabled, that
  orphan holds an open TPM backend — and the `SealingStrategy` contract is
  that closing the strategy is what releases it — so a `Start` that failed
  after this point, and equally one that fully succeeded, left the TPM open
  for the life of the process. The builder now returns a single
  `dataPlaneBarrierResources` closer owning both the strategies and the
  store, every construction-error path releases what it had already opened,
  and `Shutdown` nils the field so a second call cannot re-close it.

- **The KMS manager is now closed on shutdown, so its key-material cache
  stops leaking a goroutine.** With `kms.cache.enabled` (the default),
  `startKMS` builds a `KMSService` whose `KeyCache` runs a cleanup goroutine
  for as long as the manager exists — and nothing downstream ever closed it:
  the service facade's `Close` does not, `MemoryCryptoManager.Close` is a
  no-op, and catalog's `KMSDEKProvider` only borrows the reference. The
  goroutine therefore survived a *clean* `Start`/`Shutdown` cycle as readily
  as a failed one. `Server.Shutdown` now closes the manager last, after the
  facade and the catalog workers that use it have stopped. Teardown is
  otherwise unchanged: `XKMSBackend.Close` is a documented no-op because xkms
  lifecycle is global, so this cannot pull the CA's shared key storage out
  from under anything.

- **`barrier unseal --transport rest` can unseal a node again** (#989). go-qrdb
  v0.19.0-alpha (adopted in #963) retyped every barrier credential from
  `string` to wipeable `[]byte`, which makes `secret` a BASE64 string in the
  JSON body its REST transport sends. This repository's REST handlers kept
  decoding those fields as `string`, so the barrier was asked to decrypt with
  the base64 TEXT of the passphrase. Measured on the burn-in node
  (2026-09-22): a v0.11.0-alpha CLI answered
  `quicraft/seal: unseal failed (strategy=passphrase): quicraft/seal:
  decryption failed` against a node the pre-#963 CLI unsealed with the same
  passphrase. Every credential-bearing barrier request on the REST surface —
  `barrier initialize` / `unseal` / `shamir/initialize` /
  `enable-encryption`, and the per-tenant `barrier/init` /
  `barrier/enable-encryption` — now decodes the credential as `[]byte`,
  matching go-qrdb field for field (#988).

- **A `systemd --user` agent no longer dies with the deploy's SSH
  session.** A per-user systemd manager belongs to its user's login
  sessions unless that user lingers, so `agent deploy --systemd auto` on
  a remote agent host reported `Online At: 2026-09-22T01:53:08Z` for an agent that was
  killed the moment the deploy disconnected — every later probe started a
  fresh manager, enrolled, and was stopped ten seconds later, while the
  fleet registry still showed `running` from the last heartbeat and a
  review routed there failed with `connection refused` on port 9091. The
  installer now reads `loginctl show-user <user> -p Linger` after writing
  the unit and enables lingering over `sudo -n` before starting it,
  failing with `LingerNotEnabledError` — naming `sudo loginctl
  enable-linger <user>` — when it cannot. `--wait-online` also verifies
  after closing the SSH session, and requires the agent's own runtime
  port to accept a connection before reporting it online.

#### An agent's detail page lists what ran on THAT agent

- The Sessions and Jobs panels of `#/agents/{id}` sieved the store's
  collection by BACKEND: every session on `claude`, whichever host it ran on.
  Two agents sharing a backend — the normal case — each showed the other's
  work. Both panels now ask the server for `agent_id`, paged, which is a
  filter the listings have and this page was not using.

#### BREAKING: `GET /api/v1/barrier/recovery/status` renames its response field to `has_keys` (#993)

- **A barrier that HAS recovery keys no longer reports that it has none.**
  The route answered `{"has_recovery_keys": true}`, but the canonical client
  of that route — go-qrdb's REST transport — decodes the body into
  `transport.BarrierHasRecoveryKeysResponse`, whose field is tagged
  `has_keys`. The key never matched, so
  `Security().Barrier().BarrierHasRecoveryKeys(...)` returned `false` for a
  barrier holding recovery keys: a wrong answer on a disaster-recovery
  precondition, not an error, which is the failure mode that gets acted on.
  The handler now emits `has_keys`.
- The gRPC and MCP surfaces keep `has_recovery_keys`. The barrier is
  go-qrdb's, and go-qrdb spells this bit per transport — `has_keys` in its
  REST response type, `has_recovery_keys` in its MCP tool output and in the
  protobuf field — so each quicbaas transport serves the format its own
  upstream client reads, rather than one route emitting both keys.
- The TypeScript SDK's `BarrierHasRecoveryKeysResponse` field is renamed to
  `has_keys` to match the REST body it mirrors. Callers reading
  `status.has_recovery_keys` from `barrier.recoveryStatus()` read
  `status.has_keys` instead.

- **An identity whose role carries a go-xkms permission can log in again** (#1002, go-xkms#618).
  go-qrdb v0.19.0-alpha removed the implicit self-scope, so a permission
  registered without a declared scope is refused, and
  `rbac.ListPermissions` fails on the *first* unscoped permission an
  identity holds. go-xkms v0.14.0-alpha and v0.15.0-alpha contributed
  `keys:read`, `keys:update`, `keys:write` and `ssh:use` with no scope, and
  token issuance calls `ListPermissions`, so every login for a role holding
  one of them failed with `permission: no scope declared for keys:read`.
  go-xkms v0.16.0-alpha (go-xkms#617, PR #618) declares all four
  `PermissionScopeSelf`, the reach they had before go-qrdb#504, so no
  deployment's authorization outcome changes. Fixed by the dependency bump
  below. `pkg/server/xkms_permission_scope_test.go` pins it from this side:
  the composed xkms vocabulary resolves a scope for `keys:read`, an identity
  holding it obtains a bearer whose `scp` carries it, and an identity
  holding an unrelated registered-but-unscoped permission still gets no
  token at all.

- The embedded UI's entry page is served `Cache-Control: no-cache` and its
  content-hashed assets `public, max-age=31536000, immutable`. The bundle
  carries no modification times, so browsers received no cache directive at
  all and heuristically kept `index.html`, which names the asset hashes; after
  a deploy the operator's browser ran the previous bundle for hours and read
  the new features as missing (2026-09-22).

### Testing

- **The cleanup contract is verified in both tiers, split by what each tier
  can actually run.** The unit half,
  `pkg/server/start_partial_failure_cleanup_test.go`, owns the RELEASE
  property: for every resource whose intended owner may never be built,
  `Shutdown` closes it and drops it. Each test hands the `Server` the orphan
  directly and calls `Shutdown`; **none of them calls `Start`**, and every
  server comes from a helper that clears both the pebble backend and the data
  directory, so the file runs entirely in memory as the Unit Test Contract
  requires. The data-plane barrier's own assembly is asserted there too,
  through a `newSealStoreFn` seam that substitutes an in-memory seal store —
  the same package-level-function-variable pattern `newCacheManagerFn` and
  `newSecretsMgr` already use.

  That split is forced rather than chosen: **a full `Server.Start()` cannot
  run in memory.** The embedded qrdb node refuses an empty Raft `DataDir`
  while the vector subsystem is compiled in, and `buildDataPlaneBarrierService`
  opens a pebble seal sub-store for any non-empty `Storage.DataDir`, ignoring
  `Storage.Backend` entirely. So every test that drives a real `Start` lives
  in `test/integration/lifecycle/`, which asserts the two things only a real
  boot over a real store can show: that a mid-`Start()` failure really lands
  in the window where the orphan exists, and that `Shutdown` afterwards joins
  the background goroutines and returns the OS handles — proved by goroutine
  frames, which cross the package boundary that unexported fields do not, and
  by re-recovering the seeded pebble database. It drives its failure from
  configuration rather than a seam, which is also the truer test: an embedded
  caller's `Start` fails that way, not by a swapped function pointer.

  Every assertion in both tiers was confirmed to fail with its fix reverted.

## [0.11.0-alpha] - 2026-09-22

MINOR, and **breaking for anything that implements or wraps a barrier
servicer**. go-trusted-platform needs `TPMFixedProperties.ManufacturerCode` and
this repository is its only sanctioned path to it, so the stack moves to
go-xkms v0.14.0-alpha and the go-qrdb v0.19.0-alpha it carries; barrier
credentials become wipeable bytes on the way through, and every contributed
permission now declares its own tenancy scope without overwriting anybody
else's. The rest of the release is the software factory: every list surface
becomes one paged, sortable, searchable table, and a dozen orchestration
defects that stranded work mid-flight are fixed.

### Breaking

- **Barrier servicer credentials are `[]byte`, not `string`.**
  `BarrierServicer.{BarrierInitialize,BarrierUnseal,BarrierInitializeShamir}`
  and `TenantBarrierServicer.TenantBarrierInit` now take `[]byte`, matching the
  go-qrdb request fields beneath them (go-qrdb#184). **Anything that implements
  or wraps either interface must change, test doubles included.** The caller
  owns the slice and may wipe it the moment the call returns; nothing below the
  seam retains it. A double that retains it does not read back zeros — against
  a protected buffer it faults, because the buffer is unmapped when the caller
  destroys it. `DatabaseServicer.Drop` takes a `context.Context`. See the
  Changed entry below for the full adoption.

### Added

- **Every orchestrator list endpoint pages, sorts and searches.** Jobs,
  tasks, sessions, agents, workflows, projects and accounts each answered
  with their whole collection: the burn-in tenant's job list is ~2,000
  records and the UI loaded all of them on every visit, which the browser
  could not render. All seven now take the same `limit` (25 by default,
  capped at 100), `offset`, `sort=<field>[:desc]` over a documented
  allow-list, and `q` case-insensitive substring search, and answer with
  `total` / `limit` / `offset` / `next_offset` beside the records key they
  always used — so a consumer that ignores paging reads the response
  unchanged. A sort field an endpoint does not serve is a 400 naming the
  field and the allow-list rather than a silently unordered answer, and
  `next_offset` is absent on the last page. The jobs listing also gained the
  `statuses`, `runner` and `project_id` filters it had no way to express;
  every filter composes with the search and the page. One `Page` request,
  one `PageResult` envelope and one `ApplyPage` serve all seven from
  `pkg/orchestration`, reached over REST, QUIC, Unix, MCP and the embedded
  transport, with `page.Params` / `page.Envelope` on the Go SDK's list
  requests and responses. Contract:
  `docs/software-factory/api.md#list-paging-sorting-and-search`.

- **Every table in the web UI is now one paged, sortable, searchable table.**
  No list surface paged: each of twenty-odd views rendered its own `<table>`
  over the whole collection with whatever search and sort somebody wrote that
  day, so the burn-in tenant's ~2,000 jobs went into the DOM in full before the
  Jobs page painted, and an operator met different controls on every page. The
  new `DataTable` renders 25 rows at a time with a 25/50/100 selector, a
  first/previous/next/last pager reading "1–25 of 1,987", three-state sorting
  on the columns a view declares, and a search box debounced at 250 ms over
  the columns it declares searchable — all keyboard-reachable, with the
  current page, size, sort and search kept in the route hash so a reload or a
  shared link lands where it was left. A view hands it either a collection or
  a loader; a loader answering an envelope with `total` puts the table in
  server mode and it asks for each page, and an answer without one is paged
  locally, so the UI works on both sides of the orchestrator list endpoints
  growing `limit`/`offset`/`sort`/`q`.

- **`reviewer.reasoning_effort` on the project binding.** For a codex
  reviewer it becomes `-c model_reasoning_effort=…` (`minimal`, `low`,
  `medium`, `high`, `xhigh`), validated at bind time; empty keeps the
  backend's default. A fleet generating reviews by the dozen while its
  pipelines are brought up runs at medium and turns it up per project later.

- **Two list filters a paged consumer cannot work without.** `job_ids` on
  `GET /api/v1/orchestrator/jobs` narrows the listing to the jobs a caller
  names, so a page of tasks resolves the jobs its rows point at in ONE request
  rather than by listing the tenant or asking once per row; `auto_spawn` on
  `GET /api/v1/orchestrator/tasks` is the dispatch-mode filter the Tasks view
  offers, tri-state so that "queued only" and "no preference" stay different
  questions. Both are honoured on REST, the embedded transport and the Go SDK;
  `job_ids` is also an argument of the `quicbaas_orchestrator_list_jobs` MCP
  tool. A non-boolean `auto_spawn` is a 400 naming the parameter.

- **`sdlc:verification` audit event per verification command** — its name,
  whether it passed, its output size and its first line of stderr — so a
  job that dies at verification says what make said. Until now the job
  carried the turn, the checkout and the teardown but not that.

### Changed

- **Adopt go-xkms v0.14.0-alpha and the go-qrdb v0.19.0-alpha it carries**
  (#960, closing #822, #830 and #831). go-xkms v0.14.0-alpha requires go-qrdb
  v0.19.0-alpha, so minimal version selection moves qrdb, go-enclave
  (v0.5.0-alpha) and go-quicraft (v0.11.0-alpha) forward with it. The pieces
  below are consequences of that one bump and could not land separately: the
  tree does not compile with any subset of them applied.

  **Barrier credentials are wipeable bytes through this repository too**
  (#822, go-qrdb#184). `BarrierServicer.{BarrierInitialize,BarrierUnseal,
  BarrierInitializeShamir}` and `TenantBarrierServicer.TenantBarrierInit` take
  `[]byte` instead of `string`, matching the qrdb request fields underneath
  them. **This is a breaking change for anything that implements or wraps
  either interface**, including test doubles. The caller owns the slice and
  may wipe it the moment the call returns; nothing below the seam retains it.

  `passphraseString` in `cmd/quicbaas` is **deleted** rather than documented as
  residue — the CLI now hands the protected buffer's bytes straight to the
  request instead of converting to a Go string first. That is a statement
  about what the REQUEST HOLDS, not about what a transport writes on the
  wire: MCP still renders the credential as plaintext at its documented
  exception boundary, and this daemon's own gRPC/REST/MCP credential fields
  are still strings (#962). The end-to-end "never a plain string anywhere"
  guarantee holds for the CLI against an embedded or in-process node;
  `docs/barrier/cli.md` states the qualification in full.

  **A double that retains the slice does not read zeros — it faults.** The
  CLI's buffer is mlocked and guard-paged and is destroyed when the command
  returns, so a kept slice header points at an unmapped page;
  `TestBarrierInit_Success` segfaulted inside `fmt` while formatting its
  assertion. Doubles `bytes.Clone` what they assert on, and a credential that
  reached protected memory can only be compared from inside the callback that
  received it. This is stricter than go-qrdb#184's "reads back as zeros",
  which describes its own in-process doubles.

  **Where the residue really is.** Each of this repository's own transports
  still declares its credential field as a string — `string secret` in
  `api/proto/barrier.proto`, the JSON request DTOs on REST, and the MCP tool
  argument. The plaintext therefore exists as an unwipeable Go string before
  the handler sees it. The handlers convert at the edge and wipe what they
  made, which narrows the window rather than closing it. MCP is go-qrdb's
  documented exception and cannot be closed at all; the gRPC and REST ones are
  a wire change this release does not take, tracked as #962.

  **An unusable barrier passphrase is now an error** (#830, go-qrdb#429).
  `BootstrapSystemConfig.Passphrase` is a `*secure.Buffer`, and
  `runBootstrapSystem` fails loudly when the operator's passphrase cannot be
  moved into protected memory. It must not fall through: `BootstrapSystem`
  would otherwise bring up a `StrategyNone` barrier that reports itself
  unsealed, leaving an operator who asked for a passphrase barrier with
  plaintext at rest and nothing said about it. An absent passphrase stays
  legitimate, since a hardware or KMS strategy supplies no operator secret.

  **Three interface additions carried through the proxies.**
  `user.UserServicer.RemoveCertBinding` is the only way to unenroll a
  certificate, so `qrdbUserServicerProxy` forwards it;
  `service.KVServicer.ListAll` is qrdb's named bypass of the internal-key
  discovery guard, gated by `sealedKVServicerProxy` exactly as `List` is; and
  `apimodule.ServiceModule.RegisterQUIC` joins the module registration hooks.
  `DatabaseServicer.Drop` takes a context (#831).

  **Every contributed permission now declares its tenancy scope — and only
  its own** (go-qrdb#504). qrdb removed the `ScopeSelf` default for an
  unregistered permission: resolution now FAILS outright rather than silently
  applying the weakest check in the vocabulary. That reaches production code,
  not just tests — this repository's own vocabulary (`attestation:verify`,
  `sdlc:bind`, `agent_accounts:materialize` and the rest) and every permission
  derived by `pkg/apimodule` would have been refused by the authorizer despite
  valid role grants.

  `permission.Register` declares `PermissionScopeSelf` for each of this
  repository's own contributions, which is the reach they already had
  implicitly; the field is typed with a local `scope` whose zero value is
  `scopeUnstated`, so an omission is detectable — a field typed
  `qrdbsdk.PermissionScope` could not tell self-scope-by-decision from
  self-scope-by-omission, since that is qrdb's zero value.

  `pkg/apimodule` declares a scope **only for a permission this module is the
  first to name**. Most of its derived vocabulary is qrdb's own, and
  `RegisterPermissionScope` overwrites: declaring the whole derived set
  self-scope would have downgraded `credentials:*` from `ScopeCross` and the
  `secrets:*` / `objstore:*` / `tenant_barrier:*` families from
  `ScopeTenantOnly`, handing a system-tenant identity — via the system-tenant
  rule that lifts self-scope across every tenant — exactly the cross-tenant
  reach those declarations withhold, including per-tenant barrier key custody.
  A regression test asserts each of those families keeps its upstream scope
  after module registration, and another asserts no derived permission is left
  undeclared. `pkg/iam`'s PEP test declares one for its own synthetic
  `widgets:*` pair.

  **MCP barrier credentials cross as plaintext, explicitly.** An MCP tool
  argument is JSON and Go renders a `[]byte` as **base64**, so passing the
  newly byte-typed `Secret` straight into the argument map sent `"cHc="` where
  the daemon expects `"pw"` — an existing barrier could not be unsealed with
  its real passphrase over that transport. `sdk/go/transport/mcp` gains a
  single `secretArg` conversion mirroring go-qrdb's own, and the test asserts
  what the SERVER received rather than that the call returned nil. This is
  MCP's documented exception to the wipeable-credential contract, not a
  regression of it.

### Fixed

- **A worker reply that never read the prompt no longer costs the task a
  round and an attempt.** A persistent worker session can hold a turn's worth
  of its own — a background task armed two turns earlier — and answer THAT
  when a review round arrives. Measured on the burn-in fleet (2026-09-22):
  451ms, one text block, no tool use, nothing changed, and the runner took
  the "claimed work on an unchanged tree" path, so the job failed, the attempt
  was charged, and the task lost its pull-request adoption state and a review
  round to a reply that never addressed the prompt. A turn that declared no
  stop, used no tool, changed no file and came back inside
  `NonAnswerTurnBound` is now re-prompted once with the same prompt plus one
  line saying the previous reply did not address it, audited as
  `sdlc:non_answer_reprompted`, counting as neither a new round nor a new
  attempt. The second consecutive one is charged exactly as before.

- **A fresh job whose pull request was already open gets a worker for its
  round.** Such a job never spawned one — `resumeReview` sent it straight to
  the gate — and when the gate asked for a round (a review's findings, a
  settled red pipeline) the turn was refused as "there is no worker session
  to prompt", the job failed, and the task was re-dispatched into the same
  refusal (go-quicbaas#53, 2026-09-21). A requested round now spawns the
  worker through `initializing`, as a resumed run always did.

- **A triage or review job no longer consumes a worker slot.** The lease
  store's rule is that every reader counts a lease through
  `CountsAgainstBudget`, which honours the off-budget flag triage and review
  jobs carry — but the admission plan, the count the dispatcher actually
  uses, counted `Live` leases instead, project-wide and fleet-wide. A project
  whose backlog was being triaged ran at half its quota for the whole pass:
  measured on a freshly onboarded project (2026-09-21), "inflight=2 slots=0"
  against a quota of 2 with one worker running beside a 50-issue NPU triage
  pass. Both counts now go through the lease's own rule.

- `quicbaas agent deploy` now verifies the target's SSH host key against the
  pin its own help text told operators to add. The command documented
  `quicbaas ssh known-hosts add` as the production path, but never read the
  known-hosts store: every deploy failed with `invalid spec
  field=ssh_host_key: host-key verification is required`, leaving
  `--ssh-insecure-host-key` as the only working route. The deploy now resolves
  the pin through the same SDK SSH client the `ssh known-hosts` commands use,
  under the same scope/owner as `--ssh-key-scope` / `--ssh-key-owner`, and
  accepts a presented key only when its algorithm and SHA256 fingerprint match
  a pin — several pins for one host (key rotation) all count. An unpinned host
  fails before the dial with the `known-hosts add` command that fixes it; a
  host whose key does not match fails with both fingerprints named.

- **A failed verification command is no longer mistaken for a vanished
  container.** The exec path read any stderr containing "not found" as the
  runtime saying the container was gone; a `make build` whose compiler
  diagnostics said "not found" was therefore reported as a missing
  container, the job — which had just fixed a review finding on go-quicbaas
  PR #970 — was failed and charged, and the round was lost (2026-09-21).
  Only the runtime's own phrasing ("No such container", "no such object",
  "Error response from daemon: not found") names a missing container now;
  a command's exit status and output are the command's answer.

- **A duplicate triage job is refused at StartJob, not recorded as a failure.**
  A runner whose jobs are per-subject singletons (triage, review) acquires
  its lease inside the run, so starting a second job on a subject already in
  flight used to succeed, create the job, and fail it minutes later with
  "job lease: held by another job" — the triage backstop produced one such
  failed job every fifteen minutes for as long as a project's pass outran
  its interval. StartJob now applies the store's own admission rule to the
  subject's live lease and refuses synchronously, which is the answer the
  scheduler's "already running" branch was written for.

- **Verification feedback names the failure.** The bounded tail alone showed
  a worker a bare trailing `FAIL`, because `go test -v` prints tens of
  thousands of PASS lines after the failing package (three rounds on
  go-quicbaas#62). The lines that name a failure — `--- FAIL`, `FAIL`,
  `panic:`, a compiler's `# pkg` header and its `file.go:line:col:`
  diagnostics, `make: ***` — are now gathered from the whole output, up to
  200 of them, ahead of the tail.
- **Two unit tests no longer read host state.** One refused a correct
  isolated credential mount whenever `HOME` was an ancestor of the temp
  dir (the worker image sets `HOME=/tmp`); one required a docker or podman
  binary on `PATH`. The first now names the leak it means (the operator's
  own credential directory); the second supplies the engine it needs. Both
  were trunk-red inside the factory's own worker image, so no go-quicbaas
  delivery could pass `make test` there.

- **A worker session whose context is full is replaced, not failed.** In
  print mode Claude Code cannot compact; after a long delivery turn the
  round's re-prompt was refused as `blocking_limit` — which the CLI itself
  files under `context_limit` — and the attempt was failed and refunded,
  then re-run from scratch into the same wall (go-quicbaas #51, #965). The
  runner now commits and pushes what the dead session held, records the
  head, spawns a fresh session on the same branch with a note saying why, and
  goes on with the same round and findings; once per round. `blocking_limit`
  and `rapid_refill_breaker` leave the refunded (environmental) set.

- **A session now says which role it played.** Session records carry no role,
  and a worker's transcript discussing "the review's findings" reads exactly
  like a reviewer's — the owner read one and concluded the wrong model was
  reviewing code. The session list and session detail now show a Role badge
  (`worker`, `reviewer`, `triage`, or the runner's own name) taken from the
  runner of the session's job, with the backend and model beside it. A session
  that belongs to no job, or to a job nobody has read, shows no badge rather
  than a guess.

- **A worker prompt can no longer hang forever behind a slow handshake.** The
  stream-json open started one goroutine to wait for the agent's init record,
  another to drain the handshake reply, and every prompt started one more per
  line — each returned to its caller on a timeout while the goroutine it had
  started was still reading. A handshake whose API calls were being retried
  for four minutes outlived the two-minute drain bound, the first prompt's
  reader then raced it on the same scanner, and the prompt's own `result` went
  to a channel nobody read: two go-quicbaas jobs held their slots for an hour
  (2026-09-21). One reader per session now feeds one channel, the session
  counts the replies still owed, and a prompt settles them before it writes.

- **A readmitted attempt now reads the issue again.** The worker's prompt was
  `Task.Description`, rendered once when the issue was adopted, so an attempt
  readmitted after a park was handed the discussion as it stood on adoption
  day — and never saw the comment that unparked it. That comment is the whole
  mechanism: needs-info is answered on the issue, an operator repair is posted
  on the issue, a ruling is given on the issue, and then the task is
  readmitted. Measured on go-truststrap#24 (2026-09-21): the template the
  worker had asked for was posted verbatim, the task readmitted, and attempt 3
  spent three review rounds insisting the file did not exist. Every attempt
  after the first, and every resumed run, now renders the contract from the
  forge at each turn; a forge that cannot be read leaves the adopted contract
  in place and is audited as `sdlc:contract_stale`.

- **A pull request with a red pipeline and no review no longer waits for a
  review that cannot come.** The gate reported "0 of 1 approvals" before it
  looked at the checks, and the review sweep dispatches no reviewer until
  the checks are green — so a settled red sat in `reviewing` until the stall
  detector ended the job (go-quicbaas PR #971, 2026-09-21). A settled red is
  now reported ahead of the approval count, which is what sends it to the
  worker as a CI-red round; checks that have not finished still wait behind
  the approvals. The delivery runner's `executing`, `validating` and
  `reviewing` states also carry idle bounds sized to the work (2 h / 2 h /
  4 h) instead of the engine's default.

- **"Already satisfied" no longer strands work on an unpublished branch.**
  A worker that reads its checkout and finds the change present is right
  about the checkout — but on a resumed attempt the checkout is the
  attempt's own branch, carrying what an earlier attempt wrote and pushed
  and never got to publish. The task was completed as satisfied with the
  code unmerged on a branch no pull request named (go-quicbaas#51,
  2026-09-21: three attempts of work, closed by the fourth). When the branch
  is ahead of its base and no pull request is open, the satisfied verdict
  now sends the branch through verification and publication like any other
  turn's work; `sdlc:satisfied_on_branch` records it.

- **A skipped CI job no longer blocks review and merge forever.** Gitea
  Actions posts a job behind a false `if:` as its own `skipped` state; the
  forge adapter read every unrecognised state as "still running", so the
  gate reported the head as unfinished on every sweep. go-quicbaas's Docker
  job is skipped on every pull request: PR #970 sat fully green for an hour
  with no reviewer dispatched (2026-09-21). `skipped` is now a finished
  check with its own status, passed over by both gates — neither red nor
  green — and never triaged as a failure; a head whose every check was
  skipped is "no check covers this head", not clear.

- **A task the engine dispatches reads `in_progress` while its job runs, not
  `pending`.** `ClaimTask` is the edge an *agent* takes, so a job the engine
  spawned for a task claimed nothing and the task stayed queued for the whole
  life of its attempt: measured on the burn-in node, a task adopted at 02:13:49
  and merged at 02:28:06 read `pending` for those fourteen minutes and went
  straight to `completed` (go-truststrap#14, 2026-09-21). `Task.Status` is what
  the API, `orchestrator task get`, the task list and the label reconciler all
  read, so a busy hour showed every running delivery as queued, the reconciler
  reported `LabelReconcileUndecidable` three times per delivery on evidence that
  was wrong about the world, and a fourteen-minute-old *pending* task is also
  the signature of a stranded binding — a healthy run and a real stall were
  indistinguishable by the record. The spawn claim now takes the task
  `pending -> in_progress` with the job as the claimant, through the same
  transition table every other edge is checked against, in the same
  version-checked write that records the job; a claim given back returns the
  task to the queue, and a conclusion still moves it to
  `completed`/`failed`/`blocked` (go-quicbaas#966).

- **The web UI no longer presents the first 25 records as the whole
  collection.** The orchestrator list endpoints started paging and defaulting
  to 25 records, and the TypeScript SDK's list methods took no paging
  parameters and threw the envelope away — so every table in the UI would have
  shown one page, labelled it "25 of 25", and offered no way to the rest. The
  SDK grew a paged verb per listing (`listJobsPage`, `listTasksPage`,
  `listSessionsPage`, `listAgentsPage`, `listWorkflowsPage`,
  `listProjectsPage`, `listAccountsPage`) returning the server's envelope —
  items, `total`, `limit`, `offset`, `next_offset` — behind one params type and
  one result type shared by every resource. The Jobs, Tasks, Sessions and
  Workflows tables now ask the daemon for each page, and their filters, sorts
  and searches go with the request instead of narrowing the rows in hand: a
  filter applied to a page of twenty-five reports a total it cannot know and
  hides the matches sitting on page two. Sorting offers only the fields the
  endpoint orders by; a column it cannot sort no longer pretends to. A 200 that
  is not a listing is a typed error rather than an empty table, and a failed
  read no longer invites the operator to "create their first one".

- **A session says which role it played, on every page.** The Role badge
  resolved a session's role by finding its job in the job list the store
  happened to hold; the sessions listing carried no `job_id` at all, so the
  badge was blank for every row, and once the jobs endpoint paged there would
  have been no list to find the job in either. The listing now carries the job
  AND the runner that drove it — resolved server-side for the page being
  answered, memoised per job — and the badge reads that one field. A session
  belonging to no job, or to one no longer on record, shows no badge rather
  than a guess. The model beside it was dropped by the REST client's field
  mapping and is carried now too.

- **Opening a session from page two of the Sessions table finds it.** The
  session detail route looked the routed id up in the list the store held, and
  a paged list holds twenty-five — so a row opened from a later page answered
  "Session not found" for a session that plainly exists. The route now reads
  the cache first and asks the server once when it misses.

- Triage names the case it kept missing: an issue whose own body asks the
  owner to rule, decide or choose between options is `needs-info`, never
  `ready`, however clearly it recommends one option. On 2026-09-21 the triage
  model marked two owner-ruling issues ready and the factory adopted one as
  work before an operator caught it.

- **A failed verification's output no longer sinks the next prompt.** The
  whole stdout of `make test` / `make lint` — megabytes on a large project —
  was handed back to the worker as round findings; the CLI's context guard
  refused the prompt (`blocking_limit`), and a fresh session got
  `prompt_too_long` from the API on its first turn. Every go-quicbaas attempt
  that failed verification died there (2026-09-21). The evidence is now the
  output's last 16 KiB (`VerificationEvidenceBytes`), whole lines, with the
  omission stated; the full output stays on the job's verification record.

- The software-factory worker image now runs a project's own `make build` and
  `make test`: it carries `rsync` (the frontend embed), GNU `grep` (the
  Makefile's checks use `--include`, `--exclude-dir` and `-E`, which busybox
  grep rejects; under busybox the `InsecureSkipVerify` allowlist check passed
  without running), and no longer sets `NODE_ENV=production`, under which
  `npm ci` omitted devDependencies and the TypeScript SDK build failed on a
  missing `tsc` (go-quicbaas #966). `make test-worker-image` probes all three,
  and the allowlist check itself uses `-E` rather than PCRE. It also carries
  `pkgconf`, `gtk+3.0-dev` and `webkit2gtk-4.1-dev`, the packages CI's Build
  job installs so `make build` can link the client's embedded desktop GUI;
  without them `build-cli` failed its pkg-config guard in every worker round.

- **A worker can build a project that depends on private Go modules.** The
  worker image's Go asked the public proxy for `github.com/<owner>/<repo>`
  and was told it did not exist, so verification failed before the change
  compiled; measured on go-quicbaas#53 as three review rounds of one
  dependency-resolution failure and an escalation. The binding's new
  `modules.rewrite_prefix` puts `GOPRIVATE` and a git `insteadOf` rewrite to
  the project's own forge remote in the worker's environment — over ssh, with
  the key and host key the container already holds, so nothing secret travels
  in it. A project naming no prefix is untouched.

- **A large worker reply no longer fails the delivery at the wire.** gRPC's
  default 4 MiB receive limit applied between the daemon and its agent
  daemon; one Prompt reply carrying a 35-minute delivery turn on go-quicbaas
  measured 16.9 MB and was refused with `ResourceExhausted` after the whole
  turn had been paid for — then charged to the work and re-dispatched into
  the same wall. Both sides now bound a message at 64 MiB
  (`orchestration.RemoteACPMaxMessageBytes`).

## [0.10.0-alpha] - 2026-09-21

MINOR: consumers must build with Go 1.27.0 — both modules, the images and CI
now declare it, and the Software Factory worker image ships it. The rest is
the factory learning to run on a small local model: triage measures the
repository facts itself, sets aside replies that are not verdicts, bounds how
often it re-asks, and says on its audit line what each turn actually did.
Reviewed changes stop deadlocking on comment verdicts, the unblock sweep runs,
and a merge re-judges the backlog it may have unblocked.

### Added

- **`--codex-reasoning-effort`**, defaulting to `medium`. The codex backend
  previously ran at whatever the installed CLI defaulted to, which was stated
  nowhere. Code review is the one role whose output is a GATE: a shallower pass
  does not fail visibly, it approves what it should have caught. The depth a
  review reasons at is now a deployment decision an operator can read and
  change.

- **`deployments/inference/vllm-cuda/`**, the compose file for serving the
  triage model on a CUDA card. It carries the two flags whose absence is
  invisible until a real job runs: without `--enable-auto-tool-choice` and
  `--tool-call-parser`, vLLM serves plain completions perfectly well and
  answers every agentic turn with a 400. The parser must also match the
  model's chat template — Qwen3.8 emits XML-form tool calls, so `qwen3_xml`
  rather than `hermes`, and a parser that disagrees yields zero tool calls
  rather than an error.

- **Triage measures the repository facts itself.** The file paths and
  backticked identifiers an issue names are probed with `git ls-files` and
  `git grep` in the session's checkout before the model is prompted, and the
  answers go into the prompt as a "Repository facts" section measured at the
  head being judged. A frontier model would have run those commands; the NPU
  model never did — `tool_uses=0` on every triage turn of 2026-09-21 while it
  wrote "I have examined the code" — so its already-done verdicts were
  ungrounded by construction. The deterministic half of the check is now done
  in Go for every rung; the judgement stays with the model.

### Changed

- **Go 1.27.0 across the module, the images and CI.** Go 1.27.0 has been the
  portfolio standard since 2026-09-01 and this repository was still declaring
  1.26.7 everywhere — including the Software Factory worker image, which ships
  ONE toolchain under `GOTOOLCHAIN=local`. A factory project that had already
  moved to 1.27 (go-luks2, PR #202) could therefore not be built, tested or
  reviewed by the factory at all. Both `go.mod` files, the Makefile's
  `GO_VERSION`, every Dockerfile base, the integration `go.work` stubs and the
  four workflow pins now say 1.27.0, and golangci-lint moves to v2.13.2, the
  first release that lints a 1.27 module and the version the fleet's ci-runner
  image bakes.

- **An OpenVINO turn now says what it did.** Every command the tool loop ran
  is reported as a `tool_use` block ahead of the answer, and an answer forced
  on the final, tool-less round carries the stop reason `tool_budget_spent`
  instead of `end_turn`. The triage audit line records both. Before, a turn
  that ran twelve commands and then gave a 27-byte answer was
  indistinguishable from one that answered from the prompt alone, which is
  why the NPU's give-ups on go-luks2 could not be told from its judgements.

- **The reviewer charter no longer tells the reviewer to withhold a verdict.**
  It defined `comment` as "deciding it needs something you do not have" and
  closed with "if you cannot reach a verdict, say why and declare `comment`".
  A thorough reviewer can nearly always name something it could not confirm,
  so that made `comment` the default outcome — and a comment satisfies no
  gate, so the change waits forever and every later round is blocked too.
  Observed three times on clean changes: on go-luks2 #196 the reviewer read
  all 21 files and found no defect, and on #200 it traced every caller with
  Serena, found "no actionable code defects", and declared `comment` because a
  changelog fragment referenced a companion issue in another repository that
  it could not open.

  `comment` is now reserved for a change that could not be judged at all — an
  explicit draft, or a diff the reviewer could not read. An unverifiable
  detail is recorded as a caveat inside an approval, or, when the change
  *asserts* the thing that cannot be confirmed, as an actionable
  `request-changes` naming what to remove or prove. The rigour is unchanged:
  the reviewer is not told to approve anything it thinks is wrong, and the
  gate still requires an independent approval over green checks.

- **A spent tool-call budget now asks the model to conclude instead of failing
  the turn.** The agentic loop withdraws its tools for one final round and says
  the budget is gone, so the turn ends in the judgement a human triager makes
  when their time box expires. Measured cause: a triage turn read the CI
  workflow, `go.mod`, the upstream module versions and the implementation —
  every call on point — and then returned nothing because the budget ended
  mid-investigation. A model that is asked outright for a conclusion and still
  produces nothing is reported exactly as before; no partial text is promoted
  to an answer.

- **Triage is told it has not read the other issues.** The duplicate
  candidates reach the prompt as number and title only, and a small model
  filled the gap by inventing what the other issue "already addresses" —
  go-luks2#141 (a coverage gate) was declared a duplicate of #195 (a
  filesystem probe) twice running, on the strength of both mentioning CI.
  The charter and the candidate list now say the bodies are unread, that a
  shared area is not the same work, that a prerequisite is not a duplicate
  of what it precedes, and that when the titles alone do not settle it the
  issue is judged on its own.

- **Triage stops asking after two unusable replies at one head.** A reply set
  aside leaves no mark on the issue, so the issue is a candidate again on
  every pass — and a model that fails an issue the same way each time was
  asked every fifteen minutes for as long as the head stood. The runner now
  counts set-asides per issue and default-branch head, skips the issue after
  two (audited as `sdlc:triage_skipped`), and asks again only when the head
  moves or somebody comments, both of which change what the model is shown.

### Fixed

- **A parked issue was parked for ever, so every project ran out of work.** A
  triage verdict is an answer about a *tree* — "blocked on another change",
  "the prerequisite has not landed", "not actionable yet" — and the only thing
  that could reopen one was a person commenting on the issue. Nothing about the
  repository changing reopened anything, so a backlog the factory parked stayed
  parked however much the code moved underneath it. Measured: 23 of 23 open
  issues across two bound projects sat `factory:escalated` / `needs-info` /
  `blocked`, every verdict predating the day's fixes, while triage woke every
  fifteen minutes, found nothing, and slept.

  Every verdict now records the commit it was formed against, and a parked
  issue is re-judged when the project's default branch has moved since — which
  is exactly the event that makes "blocked on another change" wrong. A verdict
  carrying no commit is re-examinable, so a backlog parked by an older build
  gets one fresh reading.

- **A triage job recorded neither its backend nor its model**, so the queue
  showed rows that could not tell an operator whether a sweep was about to
  spend a local GPU turn or a frontier-model one. Both are now set when the
  job is started.

- **A merge no longer re-asks a question a person owes.** `needs-info` names a
  specific thing only a person can supply, so movement in the repository says
  nothing about it; reopening those on every merge spent a model turn per
  parked issue to reach the same verdict again, which on a parked backlog is
  most of the fleet's triage cost. Only `not-actionable` and escalated
  verdicts — the ones that are answers about a tree — are reopened by a merge.

- **A verdict now replaces the previous disposition instead of stacking on
  it.** Each disposition only ever added its label, so an issue judged
  needs-info after being escalated carried both: two contradictory answers,
  with no way for an operator to tell which was current. Six of eleven open
  go-luks2 issues were in that state after a single re-triage pass.

- **A commit status was treated as proof that a head had been reviewed.** The
  review floor decided "has this head been judged" from the presence of a
  status under the reviewer's context. A status is only a *projection* of a
  verdict, and the two disagree whenever a review declines to judge — the
  reviewer publishes a status, records no verdict, and the head then reads as
  reviewed forever while the gate correctly still wants a review for it.
  Nothing could ever dispatch one. Three finished, green changes on go-luks2
  were stranded exactly that way.

  The floor now asks the forge for the verdict, using the same
  `forgeReviewVerdicts` map the gate reduces reviews with, so "judged" means
  the same thing in both places. The two questions are separated: a *pending*
  status means a reviewer is at work and a second must not be started; whether
  the head was *judged* is answered by an approval or a request for changes
  bound to that head. A comment is neither.

  It costs one review listing per open pull request, paid before the answer is
  known. That is a deliberate trade: one forge read against a change that can
  never merge.

- **A review that declined to judge deadlocked its pull request permanently.**
  A `comment` verdict published a `pending` commit status, on the sound
  reasoning that it decides nothing and so must not go green. But pending is
  the shape of a review still *running*, and the review floor deliberately
  skips any head already carrying a status under the reviewer's context so that
  an in-flight review is never given a duplicate reviewer. A finished review
  that left pending behind therefore blocked the merge gate **and** the
  backstop that exists to recover the gate: nothing could re-review that head,
  ever. Measured on go-luks2 #202 — the round-2 commit answered the round-1
  finding, CI went green, and it then waited indefinitely on a review no code
  path could dispatch.

  The fix is in the floor, not the mapping. `pending` is the only status that
  means "no verdict yet", which is exactly what a comment leaves behind — it
  binds onto no review record, so the gate correctly still wants a review and
  the floor must still be able to dispatch one. The floor now treats a
  `pending` reviewer status older than the job stall bound as abandoned rather
  than in flight, sharing the engine's own "the agent is presumed gone" answer
  rather than being a second, independently drifting number. An undated pending
  status is never stale, so a forge that reports no timestamp does not cause a
  re-dispatch on every pass. `error` is mapped alongside `comment` for the same
  reason: a review that produced no verdict is owed another attempt.

- **The reviewer's own commit status decided whether the head was reviewable.**
  Both dispatch paths ask "is this head green enough to review" by evaluating
  every status on the head — including the one the reviewer itself publishes
  there. That is circular: it asks a review to be green before it has run.
  While the floor short-circuited on status presence the question never
  arose, so the fault was latent; making a stale pending status reviewable
  exposed it immediately, and mapping a comment to `failure` would have
  re-created the same deadlock in a different colour. The two dispatch sites
  now exclude the reviewer's context, which is what the sweep's own
  documentation already promised ("every *other* check"). The merge gate still
  counts it, because there a failed review is exactly what should hold a
  change back.

- **The reviewer was told to verify acceptance criteria and never given them.**
  Its charter says to check the change against the issue it closes; the review
  prompt carried the pull request's title, body and file list but not the
  issue, and the reviewer's container holds no forge credential — so every
  attempt to fetch one came back 404. The effect was not a worse review but
  **no verdict at all**: on go-luks2 #196 the reviewer read all 21 changed
  files, found no defect, and still declined to approve, because it could not
  confirm the change closed the issue. A change with nothing wrong with it
  could not merge.

  The issue and its comments are now read on the control plane, where the
  forge token works, and rendered into the prompt. The comments matter as much
  as the body: an owner's ruling on a question the worker raised lives in a
  comment, and a reviewer judging against the body alone contradicts decisions
  already made. Both are bounded so a long discussion cannot crowd out the
  diff, and the bound keeps the newest comments, because a ruling supersedes
  the question it answers.

  When the issue cannot be read the prompt says so, names why, and tells the
  reviewer to judge the code anyway and mark conformance unverified — a
  missing input must not become a refused review.

- **Serena could not read Go in the worker image, so every review lost symbol
  and reference lookup.** solidlsp composes its platform id as
  `<os>-<libc>-<arch>` whenever the libc is not glibc, and reads the libc from
  Python's `platform.libc_ver()` — which only ever detects glibc. On this musl
  image it returns `""`, producing `linux--x64`, which is not a member of the
  `PlatformId` enum and raises. `linux-musl-x64` is a member; nothing was
  missing but the detection.

  It broke Go even though nothing about Go asks for a platform: resolving any
  language server walks every `LanguageServerId` and *imports* every
  language-server module to compare classes, and the TypeScript module
  evaluates the platform id at import time. So starting the **Go** server
  imported the TypeScript module and died there. The reviewer then reported it
  could not complete the review and returned a verdict that decides nothing.

- **The image gate probed a handshake, not a lookup**, which is why it stayed
  green throughout. It started serena against a project root holding no code,
  so no language server was ever resolved — and resolving one was exactly
  where the failure lay. The gate now builds a Go module and resolves a symbol
  in it.

- **A routine session lookup logged up to six warnings.** The spawn server
  finds which backend owns a session by asking each one in turn until one
  answers, so every backend that does not hold it reports a miss — six of them
  on a daemon serving seven backends, for a lookup that then succeeds. At WARN
  that filled `agent.out` with `acp_backend: status session miss` for every
  healthy openvino and vllm turn, which is how a real fault becomes invisible.
  The diagnostic is unchanged and now emitted at debug; a miss is only
  interesting once every backend has missed, and the server already reports
  that as `NotFound`.

- **A re-triage now says why it is one.** An issue triage has already judged
  is judged again only because somebody spoke after that verdict — and what
  they said is the answer to it: the fact needs-info asked for, or the ruling
  an escalation waited on. The discussion was rendered flat, so a small model
  read the old verdict's "blocked on an owner ruling" over the ruling posted
  directly beneath it; measured on go-luks2#12 on the NPU (2026-09-21), which
  re-asked for a ruling the thread already carried. The rendered discussion now
  opens by naming triage's last verdict, marks every comment after it as the
  answer, and the charter says a ruling given there is settled. (Landed in
  `8f1ce591`, whose message wrongly describes it as a gofmt change.)

- **A triage reply the binary cannot read is no longer posted as a verdict.**
  An undeclared or unreadable reply, a verdict carrying no evidence, and a
  duplicate that names the issue itself or an issue the pass never listed are
  now set aside: audited as `sdlc:triage_unusable`, written nowhere on the
  forge, and judged again on the next pass. Before, each was posted as
  "triage declared a verdict this binary cannot act on" with the escalated
  label — and that comment then became triage's last word, so the issue was
  frozen until a person spoke. Measured on go-luks2 on the NPU (2026-09-21):
  one pass posted a self-referencing duplicate with a misspelt marker, two
  27-byte not-actionables with no evidence, and a duplicate of an unrelated
  issue. Those are a small model running out of rounds, not findings about
  the work.

- **The unblock sweep was never run.** It was written, documented and tested —
  a pass that re-examines every blocked task, checks the condition it parked
  on, and returns the ones whose condition has cleared through the engine's
  readmission verb — and nothing anywhere constructed it. So a task that
  blocked on a checkable condition stayed blocked however completely that
  condition cleared, and the only thing that ever returned one to the queue was
  a person. A fleet parks tasks faster than a person clears them, which is how
  every project ends up with nothing runnable: eight blocked tasks stood across
  two projects, the oldest from 09-09.

  It had no tenant-wide entry point either, which is the mechanical reason it
  could not be mounted beside the other backstops. It now has one, shaped like
  the review floor's, and runs at boot and on a ten-minute ticker — slower than
  the review floor because the latency it bounds is cheaper: a finished change
  waiting to merge costs more than a task whose blocker cleared a few minutes
  ago.

  It is wired to the engine's **service**, not its store. Only the service
  announces a readmission, and that announcement is what takes
  `factory:blocked` back off the issue — a sweep wired to the store would
  return the task to the queue while the issue still said it was blocked.
  `NewUnblockSweeper` refuses the store by name for exactly this reason.

- **The worker image's Go toolchain was unreachable to every command the
  factory ran.** The agent execs tools as `sh -lc`, and a login shell sources
  `/etc/profile`, whose first line on the base image unconditionally overwrites
  `PATH` — discarding the `ENV PATH` that put `/usr/local/go/bin` on it.
  Measured on the image: `sh -c "command -v go"` resolved it, `sh -lc` did not.
  A `/etc/profile.d` entry now restores it, asserted at build time.

  The symptom was nothing like the cause. No missing-toolchain error was
  reported anywhere: Serena's Go language server simply failed to start, the
  reviewer lost symbol and reference lookup and returned a `comment` verdict
  saying it could not complete the review, and because a comment is neither an
  approval nor a request for changes the gate stayed at
  `insufficient_approvals`. The delivery job then waited in `reviewing` for a
  verdict that could never change and the stall detector ended it thirty
  minutes later, logging `job stalled` — which points at the agent. Five jobs
  died that way.

- **The image gate probed a shell the factory never uses**, which is why it
  stayed green throughout. Its checks ran under `sh -euc`, not a login shell,
  so they asserted a `PATH` production never saw and certified a toolchain that
  no real invocation could reach. Every probe now runs `sh -lec`.

## [0.9.2-alpha] - 2026-09-16

PATCH: a dependency migration and a second inference backend. No consumer's
code has to change to take either.

THE REASON TO TAKE THIS ONE IS go-xkms v0.13.0-alpha, which carries the xKey
unlock-convergence fix that downstream projects are waiting on.

### Added

- **A `vllm` backend, registered alongside `ollama` rather than instead of it.**
  Both stay available, so moving a project between runtimes is an edit to its
  binding — and moving back is the same edit.

  vLLM is preferred for throughput because ollama does not batch: measured on
  one fleet at a flat 21 triage turns/min at concurrency 1, 4, 8 and 16 alike,
  with time-to-first-token degrading linearly to 45 s, while vLLM reached 268.7
  turns/min at concurrency 16 with a 1.3 s TTFT. Most of that gap is the
  cross-request prefix cache: with project-stable content first, vLLM gained
  4.5× at concurrency 16 against ollama's 1.06×.

  The three OpenAI-compatible agent endpoints — OVMS, ollama and vLLM — are now
  registered by one loop over their data rather than three near-identical
  blocks. They differ only in route and address.

  Unquantised weights are deliberately NOT recommended: a 4-bit 27B scored
  16/16 on the triage cases at both 6k and 20k tokens, which BF16 cannot beat,
  and BF16 costs an entire 96 GB card.

### Changed

- **go-xkms bumped to v0.13.0-alpha**, which unblocks consumers waiting on the
  xKey unlock-convergence fix.

  It is not a mechanical bump. v0.13 deleted the SDK's re-export of the storage
  layer's database surface — key-value stores, engines, watches, leases,
  indexes, time series — on the grounds that go-xkms does not ship that layer
  and must not expose it. The types are now imported from go-qrdb's own SDK
  directly, which is what this project's SDK-boundary rule said to do anyway.

  `BackendTypeThreshold` is gone and deliberately not replaced by a local
  constant: upstream removed it because the threshold backend did not do
  threshold cryptography, and re-adding the name here would restore exactly
  that misrepresentation. A configuration naming it is now refused as an
  unknown backend. `BackendTypePhone` is added, matching upstream.

## [0.9.1-alpha] - 2026-09-16

PATCH rather than MINOR: the capabilities this adds are internal seams — a
context limit, a role policy, a second backend shape — that no consumer's code
has to change to take.

WHAT THIS SPAN IS ABOUT IS THROUGHPUT. The factory now runs 30+ repositories
against a fleet of unlike accelerators, and every piece here answers the same
question: how do you keep scarce hardware busy without letting one role starve
another, one endpoint's limits surprise you, or one prompt be prefilled twice.

### Added

- **A portable context limit for served models.** Every model has a prompt
  limit and almost no server will tell you what it is: measured against one
  OpenAI-compatible server, the model endpoints return `id`, `object`,
  `created` and `owned_by`, and the metadata endpoint answers 500. Others
  expose *something* — a `max_model_len`, an `n_ctx`, a `max_input_length` —
  but they do not agree on where or what it is called, so a client that reads
  any one of them works against one server.

  `ContextLimit` establishes the limit by a ladder instead, every rung
  optional: **declared** (`AgentProfile.ContextTokens`, the only rung that can
  be right before the first request), **learned** (a refusal narrows it, which
  costs nothing until something overruns), and **unbounded** (send it and let
  the server decide). The learned bound wins when it is tighter, because the
  server is the authority on its own configuration.

  Deliberately absent: model geometry, KV-cache arithmetic and `config.json`
  parsing — layer and head counts are a transformer-family convention, not a
  universal one — and per-vendor metadata probes, which would each be a guess
  about one server wearing the costume of a general mechanism.


- **A runtime-tunable role policy for scarce accelerators.** A pool answers
  "which profile", which is only half the question: it cannot decide who goes
  FIRST when one place is worth more to one kind of work than another. On a
  fleet with one large accelerator and several small ones, that is the question
  that matters — the large card is where review belongs, and triage would
  happily fill it and starve the thing it was bought for.

  `AgentProfile.Roles` states who a profile is for and on what terms it helps
  everybody else: `prefer` names the role it is held for, `reserve` keeps slots
  empty for that role's *latency*, and `exclusive` refuses everyone else
  outright. Selection is `ProfileResolver.ResolveForRole`, and the two tests are
  separate: capacity is arithmetic about what is running, the policy is a
  statement about what the profile is FOR, and a profile with a free slot can
  still decline so the work spills to the next profile in the pool.

  **Idle capacity is shared, not reserved.** A profile preferred by review does
  not sit empty while triage queues — it yields whatever review is not asking
  for, measured as queued jobs rather than running ones. Reserving
  unconditionally would trade one starvation for another. The policy rides on
  the stored profile record, so retuning the split is an edit rather than a
  redeploy, which matters because the right split depends on a queue that
  changes hourly.

  An unreadable queue admits the work: refusing on a failed read would stop the
  fleet on a storage blip, and the concurrency cap still bounds what starts. A
  profile with no policy behaves exactly as before.

### Changed

- **The triage prompt puts project-stable content first, so a sweep prefills it
  once.** A triage turn is ~94% prefill — 5,600-7,500 tokens in, 24-44 out;
  measured on an 8B, 28.7 s of prefill against 1.9 s of decode — so the only
  optimisation that matters is not prefilling the same tokens twice, and every
  serving runtime in use (llama.cpp, ollama, vLLM, OVMS) caches a prompt PREFIX.

  The previous order defeated that completely: `Issue: #<n>` sat on the third
  line, so two prompts from the same sweep diverged after about forty tokens,
  while the genuinely stable sections — the open-issue list, the verification
  commands, the closing policy — sat at the END where a cache can never reach
  them. They now come first and the issue comes last.

  It is also the better order for the answer, which is why it is not a trade:
  the decisive evidence lands nearest the question, where attention is
  strongest.

  The open-issue list now includes the issue being triaged, because excluding
  it made the list differ per issue. The prompt says so explicitly — a list
  that silently contained the subject would invite the one duplicate verdict
  that is always wrong.

### Fixed

- **A prompt that exceeds the model's context is reported as itself.**
  `PromptTooLongError` names the size sent and the ceiling in force, unwraps to
  its own sentinel so a caller can tell it from a transient fault, and is
  raised locally — without a round trip — once the ceiling is known. It
  previously surfaced as an opaque server error wrapped in whatever the agent
  said next; on one fleet every triage turn failed that way for a day before
  anyone read the raw response body.

## [0.9.0-alpha] - 2026-09-16

MINOR rather than PATCH because this span adds a capability — agent profiles
and pools, a working `openvino` backend, and a node-level triage agent — rather
than only correcting behaviour.

THE THEME IS A LOOP THAT COMPLETES. The previous release could triage, deliver
and review, and in practice it stopped: a not-actionable verdict left an issue
unlabelled and invisible, a readmitted task resumed into a review nobody could
satisfy, and the local-model backend could not spawn a session at all. Each of
those is fixed here with the measurement that found it.

### Added

- **Agent profiles and pools.** `AgentProfile` names one combination of
  *runtime* (claude / codex / opencode / openvino), *model* and *provider
  endpoint* — three independent facts that were previously fused into a single
  backend name. `AgentPool` is an ordered preference list of profiles, and
  `ProfileResolver` picks the first with capacity, so "prefer the local model,
  spill to the metered one" is data rather than a hardcoded fallback. Load
  comes from the same live-lease count the concurrency cap enforces, so
  placement and admission cannot disagree about what "busy" means.


- **A project may name its own triage agent** (`binding.triage`), falling back
  to `worker` when unset. Triage reads and judges and writes no code, so it can
  run on a cheaper or locally hosted model without changing who writes the
  code. The binding table says plainly when it is falling back.

- **An `openvino` agent backend, and a container that can drive an Intel NPU.**
  `pkg/orchestration/openvino_backend.go` runs a real agent loop against an
  OpenVINO Model Server — completion, tool calls executed in the session's
  container, results fed back — offering exactly one tool, `run_command`.
  `deployments/inference/openvino-npu/Dockerfile` adds the Intel NPU user-mode
  driver to `openvino/model_server`, which ships the NPU plugin but no
  level-zero and therefore cannot enumerate the device at all. Measured on the
  burn-in fleet with `Qwen3-8B-int4-cw-ov`: 98% NPU utilisation with the GPU at
  0%, so reading work stops competing with reviews for the card. The agent
  daemon registers it from `--openvino-url` / `--openvino-model`; unset leaves
  it unregistered rather than pointing at a guess.

  It is a backend rather than another provider config on the ACP exec path
  because that was tried first and cannot work: OVMS answers *"Only function
  tools are supported"* to codex, which advertises its shell and patch tools as
  custom types and offers no switch to change them.

- **Triage can close an issue whose work is already on the default branch,
  when the project allows it.** `ProjectBinding.TriageMayClose` is off by
  default and the charter still tells the agent not to ask unless the project
  has enabled it — a label is reversible and carries no social weight, and
  closing somebody's issue does. Closing requires BOTH the binding's consent
  and an explicit `SDLC-TRIAGE-CLOSE: already-done` marker on the verdict, so
  enabling the feature cannot retroactively close what an earlier pass judged,
  and a not-actionable that named no reason is never closed. Only that one
  reason closes: a model inventing its own justification cannot act on it. The
  evidence comment is posted first, so a crash between the two leaves an open
  issue carrying the reasoning rather than a closed one saying nothing.

- **A node-level default triage agent**, `sdlc.triage_backend` /
  `sdlc.triage_model`. Triage re-reads every open issue on every bound project
  on every sweep and writes no code, so it is both the highest-volume job the
  factory runs and the one least in need of a frontier model. Its only fallback
  was the project's WORKER, so a fleet that wrote its code with a frontier model
  also re-read its entire backlog with one. The fallback is now three rungs,
  most specific first: the binding's own `triage`, the node's default, the
  project's worker. A rung is taken only if it names a BACKEND — a model with no
  backend is not a selection, and treating it as one spawns the wrong runtime
  carrying the right model name. Both keys ship EMPTY, which keeps the previous
  behaviour exactly for an install with no locally served model.

### Fixed

- **A triaged issue always leaves in a state somebody can find.** A
  `not_actionable` verdict commented and stopped, leaving the issue open with no
  factory label at all — and because the newest comment was then triage's own,
  the candidate rule skipped it on every later pass. The issue was invisible to
  the factory and unmarked for a person: nobody was waiting on it and nothing
  would look at it again. Measured on a burn-in project: five issues in exactly
  that state, zero issues carrying the trigger label anywhere in the fleet, and
  34 hours during which the backstop ran every 15 minutes, found no candidate
  and reported a clean pass every time.

  Not-actionable now escalates when it does not close, and `escalated` joins
  `needs-info` as a label triage re-reads once somebody replies. Both verdicts
  are REQUESTS — one for a missing fact, one for a ruling — and the answer
  arrives as a comment. A closed issue is not also escalated.

- **A re-adopted issue no longer races a rival branch against its own open pull
  request.** A delivery is keyed by task and a task is terminal, so an issue
  whose first task ended is adopted again as a new task with a fresh delivery
  that knows nothing of the pull request the old one opened. The branch name is
  planned from the issue, so it is the same name; the remote branch still
  carries the old commits; and the new attempt cut its branch from the base
  instead. Every push was then refused — `! [rejected] (non-fast-forward)` —
  and each refusal was charged to the *work*, so the task spent its whole
  attempt budget failing at something the work had nothing to do with. That
  made re-labelling an orphaned issue not merely useless but harmful. A
  delivery holding no pull request now adopts one already open on its branch,
  takes that pull request's head as its own, and goes to review instead of
  working again.

- **A spawn whose credential directory did not mount is refused instead of
  started blind.** A pooled account's files must be keyed under
  `CredentialDirSpec.Rel` — `materializeAccountFiles` writes each relative path
  verbatim and the backend mounts `<account-home>/<Rel>`. Files stored at the
  root produced no mount, yet the backend still set the CLI's `HomeEnv`,
  pointing it at a container path nothing had mounted. codex answered
  `CODEX_HOME points to "/home/agent/.codex", but that path does not exist`,
  produced no turn, and the runner reported only `(9882 bytes of stderr
  withheld)`. Every review on the burn-in fleet failed that way for hours while
  the account read `active` and the credential resolved.
- **Agent-daemon backends log again.** `ACPBackend.SetLogger` was never called
  in `agent serve`, so every backend's logger was nil and its diagnostics — the
  evidence withheld from the error string — were discarded. That is why the
  fault above took hours to see rather than minutes.


- **A task no longer abandons the pull request it opened.** A delivery is keyed
  by task, so it outlives the attempt that created it — but every attempt ran
  the worker regardless. When an attempt ended for a reason that was not the
  work's fault *after* its pull request was opened, the next attempt was handed
  a workspace with that branch checked out; the worker read the tree, found the
  change already present and reported `satisfied`, exactly as its contract
  says; and the conclusion seam completed the task as `already_satisfied` on
  the premise that "the work was already present, so there is nothing to
  merge". That premise holds for a stale issue and is false here — the pull
  request was still open, and completing the task left it with nobody to merge
  it, ever. Three of the burn-in fleet's nine open pull requests were stranded
  that way, two carrying review verdicts nobody would act on and one approved
  and gate-cleared. An attempt whose task already has an open, unmerged pull
  request now resumes it — straight to the review state, worker not re-run —
  and the forge is asked rather than the delivery record, so a pull request
  merged or closed by a person since is not reviewed again.

- **The `openvino` backend can actually run a session.** Five faults stood
  between naming the backend and a working turn, each visible only once the one
  before it was fixed:

  - The registration was deleted alongside the model-named backend it replaced,
    while `--openvino-url` and `--openvino-model` kept populating the config —
    flags accepted, backend constructed from nothing.
  - It was handed no container runtime. It is not a CLI: it drives a remote
    model over HTTP and execs its tool INSIDE a container of its own, so it
    holds the runtime directly rather than being given one at spawn. Without it
    every sandboxed spawn was refused, which on a required-policy daemon is
    every spawn.
  - `Spawn` returned a session with no `ContainerID`, so the control plane saw
    an uncontainerized session and refused it while the container ran on the
    host. Empty stays a real answer for an unsandboxed session.
  - The keep-alive lost its arguments: the runtime maps only `Entrypoint[0]`
    onto `--entrypoint`, so a bare `tail` read EOF, exited, and auto-remove took
    the container away — about a second after the spawn reported an id.
  - The spawn's environment did not travel, so the container had no agent socket
    and no pinned host key and cloned nothing.

  `HasContainerRuntime` makes the wiring provable: a backend missing its runtime
  is indistinguishable from a working one until the first spawn.

- **A served model needs a usable prompt length.** OVMS generates a default
  graph when the model directory has none, and that default takes the NPU
  plugin's 1024-token limit — smaller than the triage charter alone, so every
  turn failed before an issue was attached. `deployments/inference/openvino-npu/`
  now carries the graph, with the measured result that the key is
  `MAX_PROMPT_LEN` (unprefixed) in `plugin_config`: the field spelling is
  refused at load, and the `NPUW_LLM_`-prefixed spelling loads and changes
  nothing. 20,009 prompt tokens accepted where 1,109 previously failed.

- **A task readmitted onto a refused head gets a worker, not a second review.**
  The runner's "a round was requested" flag lives for one job. A task readmitted
  after its job ended arrived with the flag clear and a pull request whose
  CURRENT head a reviewer had already refused, so the run resumed into review —
  asking for the identical verdict on the identical tree with no worker running
  to address it. It surfaced as "there is no worker session to prompt", one
  attempt at a time, until the budget was gone, leaving the pull request open,
  refused and unattended. Reproduced by readmitting a real task: three attempts
  spent in 91 seconds.

  `Delivery.HeadRefusal` is the durable form of the flag — it reads the newest
  review BINDING to the current head, so a second reviewer's later approval
  still wins — and the question is asked AFTER the pull request is adopted,
  because a re-adopted issue learns its head and its reviews during that
  adoption.

- **The reviewer's objection survives the job that received it.** Round findings
  came from the job's memory and this run's feedback, and a readmitted task has
  neither. The worker was handed the bare issue contract, read a branch that
  already held the work, correctly answered that the implementation was already
  there, and was charged a failure for producing no changes — while the
  reviewer's objection reached nobody. The delivery is now the third and durable
  source, and the round is numbered from the refusal.

### Removed

- **The `qwen` backend.** It was the codex runtime driving a qwen model at an
  ollama endpoint, registered under the model's name with the endpoint baked
  into its argv — so one codex registration could reach exactly one provider
  and a second provider needed a second "backend". It is now expressible as
  profiles over the runtimes that already exist. `QwenProviderName` and
  `QwenProviderConfigArgs` are superseded by `AgentProfile.SpawnArgs`.

## [0.8.0-alpha] - 2026-09-14

MINOR rather than PATCH because this span adds a capability rather than
repairing one: the **Software Factory** — an issue-driven delivery loop that
adopts a labelled forge issue as a task, runs a sandboxed agent against a real
checkout, opens a pull request, waits for CI, obtains an independent peer
review and merges on a cleared gate. Pre-1.0 that is also where breakage
lives (release-versioning.md §1), and this span carries some: `pkg/sdlc` and
the orchestration seams changed shape, `AgentRoleSpec` lost its ad-hoc system
prompt, and the SDK's `TaskArtifact` was corrected to the artifact the server
actually sends — a field-level break for any caller that read `Ref` as a
string.

Proven end to end on the burn-in fleet the day this was cut: a worker took an
issue to a pull request, CI went green, an independent reviewer approved it
with a substantive read of the diff, the gate cleared on one independent
approval, and the change merged thirteen seconds later — with the
changes-requested path exercised too, a worker re-engaging on a rejected head
and the reviewer judging the new one.

### Added

- **`Project.DefaultWorkflow`** — the tenant-scoped workflow a Task under the
  project auto-spawns into (empty = never). A set-but-unknown name is refused
  on create and update by consulting the same registry the orchestrator
  serves from.
- **`Project.Git.Author`, `Project.Git.Signing`, `Project.Git.SSHKey`** — the
  commit identity, signing policy and access key of a project's git
  workspace, on the workspace record where they belong. `Signing` is the one
  `orchestration.CommitSigning` type (the `service.SigningPolicy` it replaces
  is gone); `GitProvisioner.CommitForProject` records a commit under the
  project's identity and policy, and `ProjectGit.AccessKey()` falls back to
  the signing key when no separate SSH key is named. All three ride every
  transport (REST, gRPC, MCP, embedded, and the Unix/QUIC delegations), the Go
  and TypeScript SDKs, and `quicbaas project create|update`.

- **`TaskSource` + poller** — `RegisterTaskSource(kind, source)`; the server
  sweeps every registered source against every project with a
  `DefaultWorkflow` on `orchestration.sweep_interval` and creates
  auto-spawning tasks. Re-polling is idempotent through the task store's
  guarded source index; a `TaskSourceUnavailableError` is reported once per
  outage.
- **`JobLifecycleHooks`** — five moments (`Prepare`, `Reviewable`,
  `Complete`, `Discard`, `Blocked`), registered with `RegisterJobHooks` and
  selected per workflow by `WorkflowSettings.Hooks`. `Prepare` returns the
  directory every session is spawned into; `Discard` runs on a detached
  context bounded by `orchestration.stage_timeouts.cleanup`. A hook error
  fails the job with `failure_class: hook`. `JobStatus.stage` and a `stage`
  `JobEvent` report each moment on every transport (REST, gRPC, MCP,
  embedded, Unix/QUIC, Go and TypeScript SDKs, CLI).
- **`ReviewCriterion.phase`** — `validating` (default) or `reviewing`;
  reviewing-phase criteria, when present, are the review.
- **Bound-task mode** — a job started as an attempt at a Task
  (`JobConfig.TaskID`) binds its work items to that Task, re-delegates
  straight back to `executing` on a request for changes, and escalates
  through the `Blocked` hook when `max_iterations` is reached.
- **`orchestration.stage_timeouts`** (`prepare`, `reviewable`, `complete`,
  `cleanup`, `blocked`) and **`orchestration.sweep_interval`** configuration.
- **`worker_spawn.go`** — the spawn environment every session the control
  loop spawns (worker, lead, reviewer) passes through: `acceptEdits` grant,
  `orchestration.agent_config_dir` as `CLAUDE_CONFIG_DIR`, and `AccountAuto`
  on pooled-account backends, so a spawn never runs on the daemon host's
  ambient identity (#577).

- **`POST /api/v1/tenants/{tenant_id}/roles/reconcile`** — rewrites the
  tenant's built-in roles from the running build's definitions: go-qrdb
  reconciles `BuiltInRoles()` **plus `OwnerRole()`**, so `owner` is
  re-permissioned with the other six. Wired on
  REST, gRPC, QUIC, MCP, Unix, the embedded transport, the Go SDK, the
  TypeScript SDK, the CLI (`quicbaas iam role reconcile`) and the UI; no
  transport answers "not supported". It maps to each transport's own
  role-create permission — `tenants:create` on REST (and therefore QUIC),
  `roles:create` on gRPC (and therefore Unix) and MCP — rather than minting a
  `roles:reconcile` verb, which would be absent from every role seeded before
  it existed, leaving nobody holding the grant needed to repair exactly that
  absence.
- **A startup sweep.** `Server.reconcileTenantBuiltInRoles` runs at the tail
  of IAM initialization, after module permission registration (built-in roles
  resolve through the process-global permission registry at CALL time), over
  every tenant plus the system tenant. One log line per tenant per CHANGED
  role; a converged tenant logs nothing and writes nothing. Non-fatal.
- **`BuiltInRoleReconciler`**, deliberately NOT part of `RoleStorage`: the
  built-in definitions are go-qrdb's, so only a qrdb-backed storage can
  honour the contract and any other is refused with
  `ErrRoleReconcileUnsupported` rather than reconciled against a set this
  repo invented.
- **`retired_permissions` is surfaced** on role list and get — it was being
  dropped in `transportRoleToIAM` — through both SDKs, `quicbaas iam role
  get`, and the UI roles table as warning badges beside a Reconcile Roles
  action.

- **`JobRunner` — the seam that lets a module own a Job's state sequence
  while the engine keeps the envelope.** `pkg/orchestration/job_runner.go`
  declares `JobRunner{Name, States, Validate, Run}`, the optional
  `JobResumer{ResumeState}`, `JobStateSpec{State, Label, SessionBacked,
  IdleThreshold}` and a registry (`RegisterJobRunner` / `LookupJobRunner` /
  `JobRunners` / `KnownJobStates`) with typed refusals
  (`JobRunnerRegistrationError`, `JobRunnerAlreadyRegisteredError`,
  `UnknownJobRunnerError`). `ControlLoop` — a lead agent decomposing a
  description into a DAG of work items — is registered as the `workflow`
  runner; it is one shape of job, not the shape of every job. A runner
  declares its states so the stall detector's thresholds and the UI's
  stepper can read them instead of keeping their own copy.
- **`Runner` on `JobConfig`, `JobStatus` and `StartJobRequest`** across
  proto, REST, gRPC, MCP, the embedded transport, the Go SDK client, the
  TypeScript SDK and `quicbaas orchestrator run --runner`. Empty means the
  `workflow` runner, so every existing caller is unchanged.

- **`trunk-based`** — github-flow plus the direct-push carve-out the handbook
  permits (`software/conventions/sdlc.md` §2) for documentation and CI
  configuration. Carved-out changes still work on their own signed branch;
  what the carve-out removes is the pull request and its review round.
  `NewTrunkBased(labels...)` builds one with a different carve-out.
- **`gitflow`** — `feature/<n>-<slug>` off `develop` landing there as a merge
  commit; a `hotfix`-labelled issue cuts `hotfix/<n>-<slug>` from the release
  line and back-merges it into `develop` through `PostMerge`. Release
  branches (cutting, tagging, the double back-merge) are out of scope and
  filed as #597 rather than registered as half a strategy.

- **`Runner` on the Task.** `Task.Runner` records the `JobRunner` that drives
  an attempt at the task, resolved when the task is created and never empty
  afterwards, so a task requeued after a failed attempt is re-dispatched by
  the runner that ran it. It is set from `CreateTaskRequest.Runner` and
  `TaskSourceSpec.Runner` — a module supplying work its own runner drives
  says so on the spec — and carried across proto, REST, gRPC, MCP, the
  embedded transport, the Go SDK client and the TypeScript SDK. Empty
  resolves to the engine's own `workflow` runner, so every existing caller
  is unchanged; a name nothing registered is refused with
  `UnknownJobRunnerError` before a task exists.
- **`Task.Routing{Backend, HostAffinity, GpuRequired}`** — the placement
  hints a dispatch reads, now typed and persisted on the record rather than
  only living on the request that created it, so a requeue dispatches under
  the same constraints as the first attempt. `CreateTaskRequest` gains
  `host_affinity` on the proto, gRPC, MCP and Go SDK surfaces, which
  previously carried only `backend` and `gpu_required`.
- **`Task.DispatchReason`** — why the last dispatch produced no job, written
  to the record through the store's compare-and-swap when a spawn is
  refused and cleared when one succeeds. A pending task now says what it is
  waiting for instead of the reason living only in an error the caller
  discarded.
- **Auto-spawn under a module's runner needs no fleet agent.** A task whose
  runner is a module's is dispatched with no agent registered, no backend
  and no project workflow: the runner spawns its own sessions and the job's
  lease is the capacity check. The lead-driven `workflow` runner is
  unchanged — it still needs a matching online agent (backend → gpu →
  host_affinity) and the project's default workflow, and still refuses
  without either.

- **`Project.Autonomous` — the one switch that turns autonomous development
  on.** It gates the task-source poller and the new task dispatcher; the
  SDLC module's `Bind` sets it. `quicbaas project create|update
  --autonomous` and the field are on every transport and both SDKs.
- **`Project.ContextRepos` — the repositories the worker clones beside the
  project.** `ContextRepo{Name, RepoURL, Ref}`, validated by
  `ValidateContextRepos` (one path segment, no `.`/`..`, no separator or
  NUL, no two repositories claiming one directory, none occupying the
  project's own directory), set with `quicbaas project create|update
  --context-repo name=handbook,repo_url=…,ref=main`. The daemon puts the
  list in the workspace spec it hands the worker's container; the container
  clones each entry beside the project checkout, so `../handbook/...`
  resolves for the worker exactly as it does on a host.
- **The task dispatcher** (`pkg/orchestration/task_dispatcher.go`): per
  autonomous project it lists pending Tasks, counts live job leases, and
  starts `MaxConcurrency − inflight` of the eligible ones through
  `TaskSpawner`, ordered by `Priority` descending then `CreatedAt` then ID.
  A Task it declines carries the answer on the record — **`Task.DispatchReason`**
  ("project at capacity", "deferred until …", "attempt budget exhausted",
  "spawn refused: …"), written only when it changed and cleared on a
  successful dispatch. `Server.NudgeProject` sweeps the poller first, then
  the dispatcher, so a verified webhook delivery turns into a running job in
  one call.
- **The poller's adoption cap**: `TaskSourcePoller.sweepProject` adopts at
  most `MaxConcurrency − inflight − pendingUndispatched` specs, so a
  project's queue stops filling with work nothing will start for hours. The
  job lease store remains the actual boundary.
- `docs/agent-orchestration/autonomy-and-dispatch.md` documents the switch,
  the dispatcher, the workspace spec and the container entrypoint contract.

- **`GET /api/v1/orchestrator/runners`** — every registered `JobRunner` and
  the ordered, non-terminal states it declares, with each state's label and
  whether an agent session backs it. The runner registry landed without an
  endpoint; this is it. Registry data, not tenant data, so no tenant is
  derived — but still gated on the orchestrator service being present,
  because a node that runs no orchestrator drives no jobs, and all three
  transports gate on the same condition. It reads `orchestrator:status`, the
  permission reading the job already requires, rather than minting a new
  action in a resource family go-qrdb owns. Reachable on REST, the embedded
  transport, MCP (`quicbaas_orchestrator_list_runners`), the Go SDK, the
  TypeScript SDK and the Wails desktop binding. **gRPC, QUIC and Unix are not
  wired** — they need a new RPC and regenerated stubs; tracked as issue #606.
- **`GET /api/v1/sdlc/forges`** — which forge adapters this build carries, so
  a caller can offer an SCM selection that is true of the node it is talking
  to. REST and the TypeScript REST client only; the Go SDK, the embedded
  transport, MCP, the Wails binding and the CLI do not carry it (also #606).
- **The Projects dialogs edit the whole record.** Create and edit share one
  field component so they cannot drift apart, and now carry the git commit
  author, the signing policy (switch, algorithm, KMS key name/scope/owner),
  the ssh access-key reference, `default_workflow`, and an **Autonomous
  development** section: the `autonomous` switch, `quotas.max_concurrency`,
  and `context_repos[]` rows. The field mapping and the presence-based update
  diff are a unit-testable module rather than DOM logic, and validation
  mirrors the server's own fail-closed rules so a refusal is shown before the
  round trip.
- **The SDLC binding is edited in place**, in the project's own edit dialog —
  SCM, strategy, trigger label, worker backend/model, verification commands,
  review policy and max review rounds. The dialog reads the module's three
  answers apart the way the handler writes them: `503` = the module is not
  running on this node (section absent, no capability probe made), `404` =
  running and unbound, `200` = bound. An SCM whose adapter this build does
  not carry is shown **disabled with the reason**, never hidden.

- **The `sdlc` JobRunner** (`pkg/sdlc/runner.go`) — the SDLC module now owns
  the SHAPE of an issue-driven job, over the engine's envelope. States:
  `initializing → executing → validating → reviewing → (re-delegating →
  executing | completing) → cleanup → completed`, with `escalating → failed`.
  There is **no `decomposing`, `scheduling` or `assigning` state**: an issue
  is not a DAG, so nothing decomposes it, nothing assigns it to a fleet, and
  the job spawns **exactly one** persistent worker session — prompted with
  `Task.Description`, the issue contract, **verbatim**. The loop this replaces
  handed the worker an LLM's paraphrase framed "Execute the following task".
- The runner implements `orchestration.JobResumer`: a job interrupted in
  `completing` resumes there, because `Complete` is bound to the reviewed head
  and idempotent; everything earlier restarts at `initializing`, where
  `Prepare` continues the branch the attempt already pushed.
- **`sdlc.worker.image`** on the project binding (all transports, both SDKs,
  the CLI): the container image the worker session runs in. Naming one
  requires the sandbox — the image's entrypoint is what clones the project and
  its `context_repos` from the workspace spec the runner mounts.
- **`sdlc.checkout_root`** (default `/workspace`): the path INSIDE the
  container the workspace spec names, for a worker image that lays its
  filesystem out differently.
- `orchestration.MaterializeWorkspaceSpecIn` writes the spec directory under a
  caller-named parent. The mount policy is deny-by-default and the OS
  temporary directory is admitted by nothing, so the runner writes the spec
  beside the attempt's checkout, under the operator's projects root.
- `orchestration.NewJobRun`, `JobRun.SetWorkDir`, `JobRun.SetIteration` and
  `JobRun.NextIteration`: the minimum a runner living in another package needs
  to be built, positioned and driven without booting a daemon.

- **A Task can be deleted, on every transport.** `DeleteTask` existed only on
  the store (`pkg/orchestration/task_store.go`), reachable from no service, no
  route, no SDK and no CLI, so `DELETE /api/v1/orchestrator/tasks/{id}`
  answered `405 method not allowed`. The consequence was not cosmetic: a task
  holds its source's reservation, so 26 dead tasks left over from a live run
  kept `jeremyhahn/go-truststrap#25` permanently unadoptable — every poller
  sweep answered `ErrTaskSourceAlreadyAdopted` and no re-run was possible.

  `AgentService.DeleteTask(ctx, tenant, task)` now wraps the store verb with
  the one guard the store cannot make: a task a job holds a **live** job lease
  on is refused with a typed `TaskLeasedError` naming the job and node
  (409 over REST/QUIC, `FailedPrecondition` over gRPC/Unix). A released or
  stale lease is no obstacle. The store's existing cascade does the rest —
  record, claim mark, artifact payloads and the **source reservation**, so the
  issue the task was adopted from can be adopted again.

  Reachable from REST, QUIC, gRPC, Unix, MCP
  (`quicbaas_orchestrator_task_delete`), the embedded transport, the Go SDK
  (`Orchestrator().DeleteTask`), the TypeScript SDK
  (`orchestrator.deleteTask`) and the CLI
  (`quicbaas orchestrator task delete <taskID>`).

  **Job bookkeeping is not rewritten.** A job record's `task_id` states what
  the job was an attempt at, which deleting the task does not change; erasing
  it would falsify the account of work that ran, and nothing dispatches from a
  concluded job's `task_id`. The live-lease guard is what keeps a *running*
  job's task from being deleted out from under it.

  Authorized as `orchestrator:task_create` — the task-record write verb, of
  which a delete is the inverse. go-qrdb owns the `orchestrator:*` vocabulary
  and carries no separate delete action for the family; inventing one here
  would fork the single-PDP vocabulary.

- **A Software Factory worker image**, `deployments/agents/software-factory-worker/`,
  built by `make build-worker-image` as
  `quicbaas-software-factory-worker:<VERSION>` — the value a project binding's
  `worker.image` names. It carries the claude-code agent, git, ssh-keygen (git's
  `gpg.format=ssh` signing invokes it), make, a C toolchain and the Go toolchain
  the projects pin, and no secret of any kind. Its `/etc/passwd` carries the uid
  the ACP spawn runs it as, because musl resolves users from that file alone and
  ssh-keygen refuses to start without an entry — so an image without one could
  not sign a single commit. `make test-worker-image` builds it and proves it can
  produce and verify a signed commit as that uid.

- **A containerized CLI session — `spawnContainerCLI`.** A CLI-mode backend can
  now honour `required` instead of only refusing it. It speaks exactly the
  protocol `spawnCLI` speaks — Claude Code's
  `--print --input-format stream-json --output-format stream-json` — to the
  agent CLI running as the **command of a container** rather than as a child of
  the daemon. The argument vector comes from the same `cliArgs` and the opening
  exchange from the same `openStreamJSON`, so a session cannot behave
  differently because it was sandboxed. The provider credential travels as
  container ENV through the runtime's private 0600 `--env-file` (never a
  mounted file, never argv); the workspace is bind-mounted at `/workspace` from
  a path the mount policy authorized; the network is the daemon's configured
  `--sandbox-network`; the container runs as the daemon's uid; and the session
  carries the `ContainerID` the sdlc runner needs to run the checkout,
  verification and publish inside the sandbox. Persistent and one-shot requests
  both containerize — sandboxing is a property of the policy, not of the
  caller's session-persistence preference — and a sandboxed CLI session resumes
  into a fresh container.

  Both sandboxed paths now build their spec through one `sandboxSpec`, so a
  change to the isolation cannot reach one protocol and miss the other. A
  containerized agent that stops answering is reported as
  `ContainerStreamClosedError`, which names the container and image and
  deliberately carries no exit code: the `docker run` process belongs to the
  runtime, and a fabricated `0` would read as success.

  Documented in `docs/agent-orchestration/sandbox.md`.

- `forge.ssh_host_key` travels on every surface the binding's other forge
  fields do: REST, gRPC (`ForgeConfig.ssh_host_key`, field 9), MCP, the Go SDK,
  the TypeScript SDK, `quicbaas sdlc binding` and the Projects binding dialog.
- [docs/sdlc/binding.md](../docs/sdlc/binding.md) — the binding's `forge:`
  fields and the ssh checkout contract in full.

- **A consumption ledger is now the single authority for what a pooled
  provider account has spent, and two credential-release paths refuse an
  account that is over its cap.** Before this the orchestration cost tracker
  REPORTED a token budget (ok / warning at 80% / exceeded) and nothing acted on
  the report: a live paid credential was materialized to a worker with no spend
  cap at all, so a runaway or compromised worker could spend without limit and
  the first evidence was the invoice.

  `pkg/orchestration/account_ledger.go` is an append-only record written under
  the store's guarded create, keyed by a turn identity minted when the turn is
  PLANNED. It is not a counter, deliberately: the counters are
  read-modify-write, so two hosts recording turns for one account both read the
  same total, both write their own sum, and one turn's tokens vanish. That is
  tolerable for an advisory budget and is not tolerable for the number a limit
  decision is made against.

  Every entry is written to two keyspaces over one record — an attribution
  plane keyed by `tenant/project/task/job/session/round`, so a roll-up at any
  level is a prefix scan, and a quota plane keyed by account and hour bucket,
  so a window read costs what the WINDOW is worth rather than what the
  account's history is worth. The quota plane is written first, so a partial
  write leaves spend visible to the LIMIT and missing from the INVOICE and
  never the reverse: over-refusing is recoverable, silent overspend is not.

- **`AccountSpendPolicy` on the account record: sliding quota windows and a
  circuit breaker.** An allowance belongs to the thing that is billed, and a
  provider meters a login, which is what an `Account` is. Windows are sliding
  (`[now-Size, now)`) because that is how the plans this models actually meter;
  a tumbling window would hand back a full allowance the instant a boundary
  passed, which is the burst the provider is metering against.

  The breaker is DERIVED from the ledger's failure entries rather than kept, so
  there is no second record for two hosts to contest. "Tripped" means exactly:
  at least `FailureThreshold` failures in the window AND no success since the
  most recent failure. The one thing that cannot be derived — which host gets
  the half-open trial — is a guarded create released by a guarded delete.

  The policy is validated at the WRITE. By the time the gate reads a malformed
  one, the choice is between refusing an account the operator believes is
  capped and admitting one they believe is metered, and both are wrong.

- **`SpendAuthority` is asked by both release paths**: `accountResolver.Resolve`
  for an in-process spawn and `AccountService.MaterializeAccountCredential` for
  a remote agent daemon. Both ask BEFORE the credential envelope is resolved,
  so a refused release never renews an `oauth_refresh` account — a provider
  round trip and a rotation of live secret material — on behalf of work that is
  about to be refused anyway.

  It fails closed and never with a number: a path that cannot read the ledger
  returns an error and no admission, because a gate that admitted when it could
  not see would open exactly when the store is in trouble. A read failure is
  never reported as a refusal either — an operator told "the cap is spent"
  would raise a limit that was never reached.

- **Two new environment fault classes** — `account_quota_exhausted` and
  `account_breaker_tripped` — so a refusal is charged to nobody's attempt
  budget and waits exactly as long as the condition lasts. Neither parks on
  first sight: a window frees up and a breaker retries, so putting a human in
  front of either would be putting them in front of a condition that resolves
  itself. `Task.DispatchReason` now carries the engine's own explanation for
  any refusal it can classify rather than the error's sentence, and the forge
  comment renders a `**Cause:**` line from `FaultClassMeaning`, so a reader
  sees "the account's configured spend cap for the window is spent" instead of
  the generic "the task waits on an external condition".

- **`GET /api/v1/orchestrator/sessions/{id}/history` — a session's
  conversation, paged.** The events endpoint serves the raw log (every
  fragment, thought, presence change and file operation) in the shape a live
  attacher needs. This serves what an operator opened the page to read: who
  said what, which tools ran, and what each answer cost, with a streaming
  answer folded into ONE assistant turn and every page boundary falling between
  turns. It is a projection of the same event log, not a second store.

  Wired on every transport as `GetSessionConversation` — REST, gRPC (a unary
  `OrchestratorService` RPC rather than a stream read to its end, so a caller
  can resume from a cursor), QUIC (via REST), Unix (via gRPC), MCP
  (`quicbaas_orchestrator_session_conversation`), the in-process embedded
  transport, the Go SDK and the TypeScript SDK. Permission `orchestrator:status`,
  the existing family.

  It is named for what it returns rather than for the route it is reached on:
  the SDK already has a `GetSessionHistory` that pages the raw EVENT log, and
  two verbs called history returning two different shapes would be worse than
  one verb whose name does not match its URL.

- **Token usage on the transcript.** A turn's cost was recorded only in the
  cost ledger, keyed by turn and account, so answering "what did this reply
  cost" meant joining two stores. A non-streaming turn now carries it on the
  aggregate assistant chunk and a streaming turn on the `turn_completed` event
  that closes it — the first moment the count exists.

- **A documented cap on persisted turn text, and a retention bound per
  session.** Text fields are clipped to `MaxSessionEventTextBytes` (64 KiB) on
  a rune boundary, with the dropped byte count recorded on the payload and a
  visible marker in the stored text; tool arguments over
  `MaxSessionEventArgsBytes` (16 KiB) are replaced with a marker object,
  because structured input cannot be clipped mid-value and stay parseable.
  Retention keeps the last `DefaultSessionRetentionTurns` (200) turns per
  session, configurable deployment-wide and per tenant via
  `orchestration.session_history`; a tenant set to zero keeps everything.
  Retention prunes WHOLE TURNS — half a turn would show an answer with no
  question above it — and deleting a session now deletes its transcript with
  it.

- **A transcript that cannot be fetched says so.** The web UI's history fetch
  swallowed every error, so an unreachable conversation and an empty one
  rendered as the same blank timeline. That is why this fault survived as long
  as it did; the session page now distinguishes the two.

- **`GET /api/v1/orchestrator/cost` — one scope of the consumption ledger,
  rolled up.** The ledger has recorded every worker turn since #785, and
  nothing could read it: `/orchestrator/cost`, `/orchestrator/usage` and
  `/projects/{id}/cost` were all unregistered, so the tokens an account was
  actually charged reached no operator on any transport.

  `orchestration.ReadSpendReport` is a projection over
  `ConsumptionLedger.Rollup` plus the account's own `AccountSpendPolicy` — the
  same two records the credential-release gate judges, so a dashboard and a
  refusal cannot disagree about one account. It returns the scope's tokens in
  and out, the turn outcomes, the drill-down to the level below, the accounts
  that paid with their live quota windows and breaker verdict, and the
  engine/model breakdown.

  ONE VERB FOR EVERY LEVEL, because the ledger's attribution chain is a PATH —
  `tenant/project/task/job/session/round` — and a project's spend and a job's
  spend are the same prefix scan at two depths. Four routes over one scan would
  be four places for a drill-down's arithmetic to stop agreeing with itself.

  Wired on every transport as `GetSpendReport`: REST, gRPC (a unary
  `OrchestratorService` RPC, projected field by field), QUIC (via REST), Unix
  (via gRPC), MCP (`quicbaas_orchestrator_cost`), the in-process embedded
  transport, the Go SDK, the TypeScript SDK and the Wails desktop binding.
  Permission `orchestrator:status` — the existing orchestrator read family, not
  a new one.

- **A scope may address the unattributed subtree.** A job that belongs to no
  task is filed under the ledger's no-value sentinel, and a roll-up has always
  reported it as its own row. It could not be OPENED: the sentinel was refused
  as a scope value along with entity ids. It is now accepted for a READ, which
  is unambiguous precisely because the write side still refuses it as an entity
  id — no real project, task, job or session can bear it. Exported as
  `orchestration.SpendUnattributed`, `orchestrator.SpendUnattributed` (Go SDK)
  and `SPEND_UNATTRIBUTED` (TypeScript SDK). Without it a reportable subtree
  was not addressable, and a job with no task had spend no scope could name.

- **The job record now says who ran the attempt, which attempt it was, and
  what it left behind.** `JobStatus` carries a provenance block
  (`pkg/orchestration/job_provenance.go`), on the existing job shapes across
  REST, gRPC and MCP — no new routes:

  - `agent_id` — the **fleet agent** the work was dispatched to, captured at
    spawn from the resolved backend's registration and recorded by
    `JobRun.Spawn`. It is not `node`: that is the daemon whose control loop
    drove the job, and the two differ whenever the work runs anywhere but the
    control plane, which is the normal case.
  - `stages[]` — every lifecycle moment entered, with the instant it was
    entered at. The stage events already said this as prose in an audit line;
    a duration is arithmetic over this list. A repeated moment is recorded
    again, because a job that reviewed, sent work back and reviewed again
    entered `reviewable` twice.
  - `verification[]` — the last validator pipeline's results. Runners now
    verify through `JobRun.Verify`, which runs the pipeline **and** records
    what it said, rather than each runner calling `RunPipeline` and keeping
    the answer to itself.
  - `attempts[]`, `attempt_budget`, `terminal_reason`, `readmit_allowed`,
    `delivery` — the TASK's facts, laid over a copy of the status when it is
    read. Derived rather than persisted: a copy taken when the job last wrote
    its status would be stale for every attempt after it.

  `delivery` is read from the Task **artifacts** a runner published, under
  names `pkg/orchestration` owns (`pull_request`, `head`, `reviews`), so the
  engine never imports the module that produced them and a generic job page
  works for a runner it has never heard of. `pkg/sdlc` now publishes its
  review rounds alongside the pull request and head it already published.

- **`Task.ConclusionReason` is persisted.** `applyConclusion` decided why a
  task stopped and told the observers (#790); the reason is now on the record
  too, and cleared by a requeue. A reader hours later has no conclusion event
  to consult, and re-deriving the reason from the resting status cannot tell
  an `abandoned` attempt from an operator's hold — the two differ only in what
  produced them.

- **`docs/design/prompt-sets.md`** — the approved design for making the
  Software Factory's prompts editable, versioned, per-tenant and per-project
  data instead of Go constants, cross-linked from
  `docs/design/orchestration-remaining-work.md`. It is deleted when the
  feature ships and `docs/software-factory/prompt-sets.md` becomes its
  as-built description.

- **QuicBaaS can review its own pull requests.** The merge gate
  (`pkg/sdlc/gate.go`) could already read a verdict and decide on it; it could
  not write one. `ForgeBackend` gains `SubmitReview`, `SetCommitStatus` and
  `ListPullRequestFiles`, all implemented for Gitea and declared through
  `Capabilities()` (`SubmitReviews`, `CommitStatuses`) so call sites branch on
  what a platform can do rather than on which platform it is. The signatures
  carry the module's own vocabulary — `ReviewVerdict`, `CheckStatus` — and
  never a forge's wire strings, so a GitHub or GitLab adapter writes one
  mapping table and nothing above it changes.

  A `review` job runner is registered beside `workflow` and `sdlc`, dispatched
  from the forge webhook on pull-request events. It selects the reviewer from
  **project configuration** (`ProjectBinding.Reviewer`) and never by parsing
  labels out of a payload; spawns one containerised reviewer session with a
  checkout of the head and **no signing agent**; reads the verdict from a
  structured declaration rather than from prose; posts it bound to the head it
  judged; writes the commit status that makes it enforceable by branch
  protection; and records `EvaluateReviewGate`'s answer rather than deciding
  the merge a second time. The reviewer acts through its **own** forge token,
  so a change cannot approve itself by configuration accident.

  Nine production failures of the shell automation this replaces are now Go
  tests that fail without their fix: a draft may not be approved; a COMMENT
  must not dedup a head for ever; an unlabelled pull request must not crash
  the reviewer; a relabel must not overwrite a standing rejection; the
  changed-file list must paginate; an empty verdict is not a verdict; a
  rejection must make the gate red on the run that files it; a rejection is
  not order-dependent; a stale verdict must not gate a new head.

- **Binding a project now onboards its repository, and a conformance verb says
  when it has drifted.** QuicBaaS is the sole orchestrator: on 2026-09-12 every
  orchestration workflow was deleted from eight repositories, and the
  architectural requirement behind that is absolute — nothing the factory needs
  may be a file committed to the repository it drives. The system this replaces
  failed exactly there, shipping a 75KB review engine copied into every repo, so
  fixes reached one repository and silently missed eighteen.

  Three holes stood between "a repository exists" and "QuicBaaS is driving it".
  `ForgeBackend.EnsureWebhook` was implemented, read-back-verified, and **called
  by nothing** — webhooks were configured by hand. Labels were hand-created per
  repository, and a missing one is a *silent* orchestration failure: the label
  write is refused, the ending never displays, and nobody is told the repository
  was never set up. And nothing answered "is this project correctly onboarded?".

  `pkg/sdlc/onboarding.go` closes all three. `Bind` now provisions the
  repository's webhook and the label vocabulary the binding declares — from the
  binding record, writing to the forge's own configuration and committing
  nothing — and `Unbind` removes the delivery. Provisioning is idempotent, so
  onboarding twenty-eight repositories is a loop nobody has to keep notes about,
  and re-running it repairs a webhook somebody deleted by hand. Labels are
  **never** renamed, recoloured or removed: they carry the history of every pull
  request that ever wore one.

  Two new verbs carry it across every transport. `Onboard` provisions and is the
  explicit repair; `Conformance` reports and changes nothing, naming each failure
  distinctly with its subject and its fix — `webhook_missing`,
  `webhook_inactive`, `webhook_misdirected`, `webhook_events_missing`,
  `label_missing`, `stale_workflow`, `protection_missing`,
  `protection_context_missing`, plus `check_unsupported` for a platform that
  cannot answer and `check_failed` for a read that did not. A pass whose reads
  failed is non-conformant, because reporting an outage as a clean bill of health
  is how a fleet dashboard lies. `quicbaas sdlc conformance <project>` exits
  non-zero when the project is not conformant, so it can gate a script — which
  is the point: the company already owned `conformance.sh`,
  `review-workflow-drift.sh` and `check-workflow-outputs.py`, three well-built
  instruments wired to nothing, and a check nobody runs is indistinguishable from
  a check that does not exist.

  `ForgeBackend` gains a `ForgeOnboarding` half — `Labels`, `EnsureLabels`,
  `Webhooks`, `DeleteWebhook`, `RepoFiles`, `BranchProtection` — stated in terms
  every target platform has, with `ForgeCapabilities.BranchProtectionContexts`
  carrying the one real difference. Which paths count as stale orchestration is
  QuicBaaS's policy on the binding, not a concept an adapter has to invent.

- **Every hand-over of a pooled provider credential takes a delivery lease,
  and the session reaper withdraws it.** The subscription OAuth credential has to
  exist inside the agent container — the CLI dials the provider itself and a
  request proxy was ruled out — but it no longer has to be DURABLE. Each
  hand-over now takes a grant scoped to `(tenant, project, job, account)`, with a
  one-hour default TTL (`orchestration.account_delivery_ttl`), audited on
  issuance, and revoked when the session that asked for it ends.

  It composes the account pool rather than replacing any of it: selection,
  status, cooldown, the usage-limit classifier, the sliding-window quota, the
  breaker, the OAuth refresher and rotation are untouched. It composes
  `pkg/lease.LeaseManager` rather than leasing separately, so a delivery grant
  sits in the same keyspace as every other lease, is listed by the same
  `ListLeases` and revoked by the same `RevokeLease`.

  **The lease governs delivery, not the credential's lifetime.**
  `AccountCredential.ExpiresAt` and the RFC 6749 refresh grant remain
  authoritative for how long the token works. A lapsing grant does not shorten a
  token the refresher would have kept alive; a refreshed token does not extend a
  grant. What a revoked grant stops is the NEXT delivery. Grants are therefore
  renewable with no renewal cap — the bound is the session's conclusion, and
  capping renewals would cut a long job off at an arbitrary multiple of the TTL.

- **`MaterializeAccountCredential` is the enforcement point, and the daemon
  presents its grant so there is something to enforce on.** The verb now takes
  `job_id` and `lease_id`. An absent lease is a first delivery and is governed by
  the checks that already existed; a presented lease is a REFRESH of a copy the
  caller holds, and a revoked, expired or wrongly-scoped one is refused from the
  lease store whatever the caller believes. `pkg/fleet`'s read-through cache
  records the grant each copy was released under and presents it on every
  refresh — without that, every refresh would look like a first delivery and
  revocation would be unenforceable.

  A daemon leaves `job_id` EMPTY, deliberately: its credential cache is keyed by
  account, so one release serves every job on that host and a grant naming one of
  them would be false — and a later refresh validated against it would then be
  refused its own copy. An in-process resolution names its job and gets a
  job-scoped grant.

  The limit is stated deliberately: revoking one delivery stops the host holding
  that copy from replacing it. It does not disable the account — that is
  `AccountStatusRevoked`'s job.

- **The daemon reports the grant back, which is what makes a REMOTE session's
  credential revocable at all.** The control plane issues the grant when it
  releases the credential, but the release happens inside the daemon's account
  resolution, so the control plane cannot tell which session the grant belongs to
  — only the daemon can. `AccountCredentialLeaser` is therefore split: the
  one-verb `AccountDeliveryGrantor` is what a resolution needs, and it has two
  honest implementations — the control plane's, which CREATES the grant in the
  lease store, and `pkg/fleet`'s, which REPORTS the one the control plane already
  issued. A daemon holds no lease store, so requiring it to implement `Validate`
  and `Revoke` would have forced a stub.

  The grant now travels `ResolvedAccountCredential.LeaseID` ->
  `Session.CredentialLeaseID` -> `SpawnSessionResponse.credential_lease_id` ->
  `SessionRecord.CredentialLeaseIDs`. Before this the remote grant stopped at the
  daemon's cache: no session record named it, so no conclusion withdrew it, and a
  remote session's provider credential was leased and then un-revocable — which
  is worse than not leasing it, because the grant claimed a governance it did not
  have and merely aged out on its TTL.

- **A SHARED grant is withdrawn by its last holder, not by the first session to
  end.** A daemon's grant is per account on that host, so two concurrent sessions
  there are served under one grant. Withdrawing it on the first conclusion would
  refuse the other session's next refresh and break a job nobody ended. So
  `concludeBackend` asks the durable session records who else is still being
  served under each grant (`credentialLeasesHeldElsewhere`) and withdraws only
  what nothing live still holds. A `closed` or `error` record is not a holder: it
  has no process to refresh with, and a resume re-resolves and takes its own
  grant. A store that cannot answer the scan FAILS the conclusion rather than
  revoking on the assumption nobody else holds it — the conclusion is retryable,
  a broken running session is not.

  "Revoked on session close" therefore reads, precisely: revoked once no live
  session is still being served under it.

- **`SessionRecord.CredentialLeaseIDs`, on the DURABLE record.** Every route a
  session can end by now withdraws its grants, including the routes with nothing
  left in memory — the node restarted, the job failed, the daemon left the fleet
  — because `session_reconcile.go` concludes those from the store alone.
  `concludeBackend`'s revocation failure is RETURNED rather than logged: a
  session whose grant could not be withdrawn is not concluded, so the next pass
  retries the whole teardown. Marking it closed is the one outcome nothing can
  repair, because a closed record is never revisited. Revocation is idempotent,
  so the retry converges. A rotation withdraws the grant it supersedes and
  records the replacement in the same step; a spawn that resolved an account and
  then failed to dispatch withdraws its own grant, which is the only revocation
  the backend owns.

- **No credential material reaches a lease record, a log line or an audit
  event.** A grant's metadata is identifiers only — kind, tenant, account,
  provider, project, job, agent — and the audit trail names which GRANT a login
  was released under, never the login. Pinned by
  `TestAccountCredentialLeaser_NoSecretInLeaseOrAudit` and
  `TestMaterialize_AuditNamesTheGrantAndNeverTheCredential`.

- **`make check-local-keygen`** — `scripts/localkeygen` fails the build on any
  `ecdsa`/`rsa`/`ed25519.GenerateKey`, `x509.CreateCertificate` or
  `x509.CreateCertificateRequest` in non-test `pkg/`, `cmd/` or `sdk/` code. It
  is a prerequisite of `make test` and the four tag-variant test targets.

  The gate is worth as much as the refactor: six local `GenerateKey` calls
  accumulated across three packages with nothing in the build objecting, and
  without this the next one lands the same way. Resolution is syntactic (no build
  tags, no module loading, runs on a tree that does not compile), and a site with
  no alternative waives itself in place with `// local-keygen-ok: <reason>` —
  an empty reason is not a waiver. `pkg/signal`'s two Signal-protocol X3DH key
  generations carry the only waivers outside the generator; whether that material
  belongs under go-xkms custody is left as an open question rather than decided
  here.

- **`pkg/testutil/xkmsca`** — a real, in-memory go-xkms CA for tests, so a
  package that needs one stops mocking it. Two mocked CAs have now hidden
  production defects in this stack; a mock cannot detect either, and this costs
  nothing to build. It offers the CA directly (`New`, `NewUninitialized`), the
  same CA behind the transport interface (`NewCAService`, for code that consumes
  `xkmstransport.CAService`), and faults on individual methods
  (`WithoutCABundle`, `SignCSRErr`, `SuppressChain`) so an error path is
  exercised by a real CA refusing one thing rather than by a fake agreeing to
  everything.

- `ForgeBackend.ListOpenPullRequests` resolves a commit to the open pull requests
  it heads, because a pipeline delivery — a commit status, a check run, a workflow
  job — names a commit and not a pull request on every forge the module speaks to.
  Whole and paged: a capped page would answer "no pull request has this head" for
  a busy repository, and the change whose CI just passed would never be reviewed.

- **`ReviewSweeper` — the polling floor under review dispatch**
  (`pkg/sdlc/review_sweep.go`). Per bound project it lists the open pull
  requests and reads each head's commit statuses **once**: a head carrying no
  status under the reviewer's own context, whose other checks have all finished
  green, is handed to the existing `ReviewTrigger.TriggerReview`. It is a second
  trigger for an existing port and not new review logic — green is
  `ChecksGreenForReview`, the same function the delivery path and the merge gate
  call, and whether a review is warranted stays the trigger's decision.

  The absent status is the filter because the forge already holds the answer:
  the review job publishes under its context on every ending it has — a verdict,
  a re-asserted standing verdict, a draft it declined to approve, a head it ran
  out of rounds for — bound to the head it is about and surviving any restart of
  this node. Double-starting stays the engine's to prevent: a delivery and a
  pass that race name the same pull request, so both jobs take the same lease
  subject (`ReviewLeaseSubject`) and exactly one acquires it.

  Cost per pass per bound project: one `GET /pulls`, plus one
  `GET /commits/{sha}/statuses` per open pull request. A genuine candidate costs
  two more calls, because the dispatcher re-reads the pull request and its head
  before starting a job — paid only where a whole model run is about to be
  spent.

- **`ProjectBinding.Discovery` — `poll` | `webhook` | `both`, default `both`**
  (`pkg/sdlc/discovery.go`), the discovery mode from
  `docs/design/autonomous-control-loop.md`. `webhook` makes the pass skip the
  project without a single forge call; `poll` ignores the review half of a
  delivery while still nudging the issue poller; `both` runs the two and cannot
  double-start. The modes are independent rather than a flag in front of one
  code path, and a mode this module does not implement is refused when the
  project is bound rather than discovered later as a project that looks
  configured and finds nothing.

- **`sdlc.review_sweep_interval`** (default 5m). The floor runs on the SDLC
  backstop goroutine beside the triage pass — no third goroutine — on its own
  ticker, with one pass at boot: the deliveries a node missed are exactly the
  ones that arrived while it was down. The two intervals stay separate because a
  triage pass starts a job per bound project where a review pass only reads the
  forge.

- **The Software Factory image now carries both agent CLIs, so it can host a
  reviewer as well as a worker.** `ReviewPolicy.RequireIndependentReviewer`
  refuses an approval from the model family that wrote the code, so a project
  with a `claude` worker needs a reviewer from another family — and
  `backendFamilies` maps `codex` to OpenAI. The image installed
  `@anthropic-ai/claude-code` only, so no image in the fleet could host the
  reviewer the policy demands. It now installs `@openai/codex` alongside it and
  asserts both versions in the same layer.

  **One image for both roles, deliberately.** What the reviewer needs *from the
  image* is what the worker needs — git, a real checkout, the non-root agent
  user, the passwordless `sudo` grant and the workspace contract. A second
  Dockerfile would duplicate every one of those and then drift.
  `ReviewerConfig.Image` stays a separate field so a project may differ; the
  default is that it does not. `deployments/agents/codex` remains the
  standalone single-purpose image and is not the factory's reviewer.

  `make test-worker-image` now asserts `codex` is present, so the image cannot
  regress into hosting only one role.

- **`pkg/labstrings`, the release gate.** It scans every file in the git index
  and fails on a fleet address, a fleet hostname, or a path under the owner's
  home directory or the lab's NFS mount. It runs as a unit test
  — `TestTheTrackedTreeIsPubliclyReleasable` — so `make test` runs it with no
  Makefile target to remember and no target list it can fall off, and resolution
  is textual so it covers Markdown, YAML, Dockerfiles, shell, Python and minified
  JavaScript as readily as Go, on a tree that does not compile.

  A line whose lab value *is* the point waives itself in place with a
  `lab-string-ok: <reason>` comment — the same mechanism `scripts/localkeygen`
  and `scripts/codedsentinel` use, and an empty reason is not a waiver. Whole
  trees, and files that cannot carry a comment, are covered by an explicit
  `DefaultAllowList` where every entry names the classes it accepts and why; an
  entry with no reason fails the gate rather than widening it.

  The scan reads 30 MB of tracked content in about a second because each pattern
  carries a lowercase literal needle that any match must contain, and a
  case-folded substring search settles "there is nothing here" two orders of
  magnitude faster than the patterns themselves. A needle that its own pattern
  does not imply would silently blind the gate, so one test pins that invariant
  against a sample of the values the audit found.

  `docs/release/public-releasability.md` documents the rule, the waiver, the
  allow-list, and how to add a fleet value to the rule set.

- **`orchestration.backend_concurrency` bounds how many jobs run at once on
  each agent backend.** A project quota bounds one project and the fleet quota
  bounds worker slots; neither can express "this GPU serves two things at
  once", which is the only limit a locally hosted model has. It matters most
  for reviews, which are off the project budget by construction so a pull
  request never queues behind the work it unblocks — with the consequence that
  a project's every green, unjudged pull request is reviewed in the same pass.
  Measured on the burn-in fleet: five such reviews landed on one 27B model at
  once, the GPU pinned at 99%, a two-second prompt took 115 seconds, and no
  review finished in 37 minutes. A backend that is absent or mapped to zero is
  unlimited, so a deployment that configures nothing is unchanged.

- **A peer review can run on a locally served Qwen, as an alternative to codex.**
  A new `qwen` agent backend drives the codex binary against an
  OpenAI-compatible endpoint instead of OpenAI, configured entirely on argv, so
  it needs no config file and — unlike codex-on-OpenAI — no credential at all.
  `ModelFamilyQwen` lets the independence rule classify it: the served models
  are tagged `review-bf16` / `review-q8` / `review-q4_K_M`, which carry no
  "qwen" for a prefix rule to find, so the backend name is what identifies them.
  Configure the endpoint with `quicbaas agent serve --ollama-url`.

- **`sdlc.label_reconcile` configuration.** `interval` (default `5m`) is the
  sweep's cadence and `forge_interval` (default `200ms`) the minimum spacing
  between its forge calls. Zero takes the module's default for both; a negative
  value is refused at load. Both are reachable from the environment as
  `QUICBAAS_SDLC_LABEL_RECONCILE_INTERVAL` and
  `QUICBAAS_SDLC_LABEL_RECONCILE_FORGE_INTERVAL`, bound explicitly from
  `SDLCLabelReconcileKeys` on both viper instances that load the daemon —
  `AutomaticEnv` alone does not reach `Unmarshal` for a key absent from the
  config file, so an unbound knob is readable from a file and never from the
  environment. A reflection drift gate fails the suite if a field is ever added
  without a bound key, which is the check that was missing.

- **`sdlc.enabled` and the module's other scalar keys are bound too**
  (`SDLCKeys` / `BindSDLCEnv`, on both viper instances). The module is opt-in, so
  an unbound `enabled` meant an environment-only deployment could set the sweep's
  cadence, have it decoded, and still boot with SDLC off — a worse failure than a
  dropped knob, because every variable that *did* arrive looks like it worked.
  `verification_commands` and `repo_hosts` stay file-only and say so: viper does
  not decode an environment list into a `[]string` reliably through `Unmarshal`,
  and binding them would advertise a reachability that does not hold. A drift gate
  walks the struct and skips nested structs and slices **by type**, so neither
  exemption can quietly swallow a scalar. There is no operator verb: the SDLC module exposes
  none for its other sweeps, and the state this one repairs is by definition
  state nobody noticed.

### Changed

- **Accepting unparseable stdout as a turn now emits a warning naming the
  command, the session and the byte count.** The fallback's *outcome* is
  unchanged and deliberately so: whether the one-shot path may accept
  unparseable stdout as a turn at all is an open behaviour question, and a
  backend whose CLI does not honour `--output-format json` works today because
  of that branch. What was wrong is that taking it left no trace — a result
  truncated by a killed process, or one carrying a number outside `int64`
  (which fails the whole unmarshal), arrived as an ordinary `end_turn` whose
  "answer" was the broken bytes.

  The stdout bytes are **counted, not logged**: stdout is model output from a
  process holding credential material in its environment, and this package does
  not render such buffers into log lines.

- **`TokenUsage.Malformed` reports that a record was repaired on the way in,
  and `recordTurnUsage` logs a warning when it was.** Clamping alone is not
  enough: a record whose every dimension was negative clamps to four zeroes and
  is dropped from the ledger exactly as a turn that genuinely cost nothing is.
  Without a mark the two are the same event to every downstream reader, which
  is the property that made the original defect invisible rather than merely
  wrong.

  Malformedness propagates through `Add`, because the accumulated per-message
  total is what gets billed when a turn's terminal result carries no aggregate.

  A repaired turn is **not** failed. The turn has already produced its answer,
  and usage recording is best-effort by construction — failing it over
  bookkeeping would discard work on account of the record describing it.
  Whether a malformed record should instead fail the turn outright remains open
  and is the owner's call.

- **`TurnFailureEvidence.usageProvesNoTurn` now also requires that the record
  was not repaired.** It proved "no request reached the model" by testing every
  dimension for exactly zero — a test that rejected `{"input_tokens":-5}`
  precisely because `-5` is not `0`. Clamping at the decode boundary takes that
  proof away, since the record now arrives as four zeroes and would read as
  evidence. Without this the repair would manufacture the evidence, and turns
  would be refunded their attempt on exactly the accounting that was refused as
  untrustworthy.

- **`PushService.ListChannels`, `GetChannel` and `Publish` return
  `ErrHubOverloaded` (`ErrResourceExhausted`) when the hub's request queue is
  full**, on paths that previously succeeded. This is separate from the stopped-hub
  fix above and affects a **live, healthy hub under load**: the two calls share
  one refusal path, so a full queue previously produced the same empty list and
  the same not-found as a stopped loop.

  **A caller polling through a transient queue-full will now see failures where
  it saw empty listings.** If you are diagnosing a new burst of
  resource-exhausted errors from the messaging surface under load, this change
  is the cause. Retry on `ErrHubOverloaded`; it is a transient backpressure
  signal, not an assertion about what exists. Treating an empty list as
  authoritative during load was the defect being removed — the answer was
  always wrong, it was merely silent.

  No signatures changed: the REST, gRPC, MCP and unix-socket handlers, and both
  SDK transports, already propagate whatever error they are handed.

- **BREAKING (pre-v1, no migration): workflow definitions are tenant-scoped.**
  The KV key moved from `_orchestration/workflows/<name>` to
  `_orchestration/workflows/<tenant>/<name>`, `WorkflowLoader` takes the
  tenant on every verb (`Register`, `Update`, `Delete`, `Get`, `List`,
  `ListDefinitions`, `LoadFromFile`, `LoadFromDir`, `Rehydrate`), and
  `WorkflowDefinition` carries `tenant_id`. Two tenants may now register the
  same workflow name without colliding; the REST workflow handlers derive the
  tenant exactly as every other orchestrator handler does (query, then token
  claim, then system). Definitions stored under the old key are not read:
  there is one format, and a workflow registered before this change must be
  registered again under its tenant.

- **BREAKING (pre-v1, no migration): `orchestration.TaskSource` is now
  `TaskSourceRef`, and `TaskSourceKind` is an open set.** The provenance
  struct on a Task (`Kind`, `Ref`, `URL`; JSON `source`, unchanged on the
  wire) is renamed so `TaskSource` can name the seam a module supplies work
  through. The engine keeps only the kinds it emits itself (`scheduler`,
  `operator`, `job`); every other kind is declared by the `TaskSource` that
  registers it. The module-specific kind constant the engine previously
  enumerated is gone: a task carrying it is refused until a source declares
  it.
- **`orchestration.Validator` is the artifact-scoped shape; the registry
  holds `ValidatorFunc`.** `ValidatorRegistry.Register` takes a
  `ValidatorFunc(ctx, *JobContext, ReviewCriterion)`, returns a typed error
  on a duplicate kind, and `RunPipeline` takes the `*JobContext`. An
  artifact-scoped `Validator` registers through `ArtifactValidator`. The
  engine's registry carries `agent`, `command` and `policy` at init; a
  workflow criterion naming an unregistered kind is refused at validation.
- **The `command` validator applies the operator allowlist
  `orchestration.verification_commands`** (exact match, zero value refuses
  everything) and runs in the job's prepared directory.

- **BREAKING (pre-v1, no migration): `pkg/sdlc` is the SDLC module of the
  Software Factory and owns no engine.** Its second control loop, lease
  system, reaper, work item, project record and stage machinery
  (`loop.go`, `dispatch*.go`, `coordination*.go`, `supersede*.go`,
  `session_*.go`, `mirror_lease.go`, `mirror_queue.go`, `reap.go`,
  `stall*.go`, `worker*.go`, `types.go`, `domain_store.go`, …) are deleted.
  The module plugs into the engine's four seams: the `forge_issue`
  `TaskSource`, the `forge_review` validator (reviewing phase), the `sdlc`
  `JobLifecycleHooks` on `service.GitProvisioner`. A labelled issue is an
  orchestration Task, each attempt a Job, the worker a Session, and the
  pull request is opened, reviewed and merged by the hooks — all visible
  through Projects / Tasks / Jobs / Sessions. **No canonical `sdlc`
  Workflow:** the owner ruled (2026-09-06) that the pipeline is not a
  Workflow on the control loop, whose one shape is lead-driven
  decomposition; the `JobRunner` seam and the `sdlc` runner follow (Phases
  B/C). Bind registers no workflow and does not set
  `Project.DefaultWorkflow`.
- **Two referencing records replace `SDLCProject` / `WorkItem` /
  `PullRequest` / `Review` / `PipelineRun`:** `ProjectBinding` (per
  Project: forge, review policy, publication, ranking) and `Delivery` (per
  Task: branch, head, pull request, reviews, checks, version). The live
  tenant's old records are deleted and the project re-bound; there is no
  migration.
- **Surface:** REST `GET|PUT|DELETE /api/v1/sdlc/projects/{projectID}/binding`,
  `GET /api/v1/sdlc/tasks/{taskID}/delivery`, `POST /api/v1/sdlc/webhook/{projectID}`
  (HMAC, public); the `/api/v1/sdlc/projects[/{id}[/items[/{itemID}]]]`
  registration and work-item surface is gone. Permission `sdlc:*` shrinks
  to `sdlc:read|bind|unbind`. The service is on every transport
  (`quicbaas.sdlc.v1.SDLCService` on gRPC/Unix, `sdlc_*` MCP tools,
  embedded, REST/QUIC), in the Go SDK (`client.SDLC()`:
  `Bind|Unbind|Binding|Delivery`), the TypeScript SDK (`client.sdlc`) and
  the CLI (`quicbaas sdlc bind|unbind|binding|delivery`).
- **Config split:** `sdlc:` keeps `enabled, repo_hosts, allow_local_repos,
  verification_commands, merge_attempts, surfacing, webhook.max_body,
  issue_page_limit`. The generic knobs
  (`attempt_budget, reap_lease_ttl, stage_timeouts, idle_thresholds,
  dispatch_cap, run_timeout, sweep_interval, agent_config_dir` — the last
  is `orchestration.agent_config_dir`, the one knob the engine puts on
  every session it spawns, and the
  removed `mirror_lease_ttl, queue_capacity, delivery_memory,
  max_webhook_body, stage_event_flush_timeout`) are refused at load by
  name with where each went (`config.RemovedSDLCKeyError`). `companions`
  and `worktree_root` are refused the same way (go-quicbaas#601): the
  daemon materialises no workspace, so neither has a replacement key.
- **Engine additions the module needed:** `AgentRoleSpec.SystemPrompt`
  (a role's standing instruction set, passed to every session of the
  role) and `TaskSourcePoller.SweepProject` (a per-project sweep, the
  module's webhook nudge). `pkg/orchestration` never imports `pkg/sdlc`;
  `pkg/sdlc/import_graph_test.go` pins it.
- **Restart ordering fix:** interrupted jobs are resumed after every
  module has registered its hooks (`Server.recoverOrchestrationJobs`, a
  lifecycle step after `startSDLC`) instead of inside `startOrchestration`.
  A job resumed before the module started ran its `prepare` hook against
  "the module is not running on this node" and failed; the daemon e2e
  `TestSoftwareFactory_KilledWorkerIsResumedOnRestart` pins the fix.
  Re-dispatch of a task the reaper requeued is go-quicbaas#570.
- The module's single-process gate (`ErrSDLCClusterUnsupported`) is gone:
  the module is cluster-capable because the engine is. The module's docs
  move to `docs/sdlc/`.

- Pins: `go-qrdb` / `go-qrdb/sdk/go` `v0.16.2-alpha → v0.16.3-alpha` (the
  release adding the one write path that may rewrite a built-in role) and
  `go-xkms` / `go-xkms/sdk/go` `v0.9.2-alpha → v0.9.5-alpha`, in both
  modules. No `replace` directive is added or left behind.

- **`docs/iam/engineering.md` documents the WebAuthn credential
  administration surface** it previously described as deleted: the three
  verbs, their transports and CLI, the base64url `{credential_id}` contract,
  and the three id outcomes (malformed, truncated, unknown).

- **One name for the area: the Software Factory, and one for the git module:
  the SDLC module.** An older working name for the area survived in 77 places
  across 34 tracked files — doc comments, prose, the orchestrator proto and its
  generated Go, test names and strings, a CI script and two workflow comments.
  Every occurrence is reworded. The one test fixture that changed: the
  tenant-crossing test's user is now `factory-ui@`.

- **`scripts/verify-naming.sh` refuses the retired word in any tracked file**,
  and `make lint` runs it before golangci-lint, so CI's Lint job gates on it.
  There is no allowlist: every tracked file is in scope.

- **The job envelope is `*JobRun`, not `ControlLoop`.**
  `pkg/orchestration/job_run.go`, `job_run_lease.go` (renamed from
  `control_loop_lease.go`) and `job_envelope.go` own everything true of
  every job whatever its shape: the identity, the lease and its heartbeat,
  the status snapshot and its persistence, the event stream, the audit
  trail, the five lifecycle moments, the sessions, the abort path and the
  terminal accounting. `SetState` is the single choke point — heartbeat,
  snapshot and persist, announce, then run the moment the state owns.
  `ControlLoop.RunJob` is `RunFromState`'s dispatch loop and only that;
  `ControlLoop` does not implement `JobRunner`.
- **`launchJob` is the one start path**, fresh or resumed. It mints the job
  ID, loads the Task and Project, resolves a workflow job's definition and
  hook set, registers the job with a status *before* its goroutine exists,
  and runs `execute` — which owns the lease, the heartbeat, the panic
  boundary (`FailureClassPanic`), the terminal status a runner did not
  write, and `Discard` on every exit. `StartJob` and `resumeJob` are both
  this call. `StartJob`'s two-second poll for the loop to publish its job ID
  is deleted.
- **The job lease is acquired BEFORE the `Prepare` hook** (previously
  `Prepare` ran first and the lease was taken inside `initializing`).
  Prepare is the first moment with a side effect outside the daemon — it
  labels an issue — so the capacity gate now runs before anything has
  changed.
- `JobLease.Workflow` is the job's workflow name, or its **runner** when the
  job names no workflow. A lease key for a job with no workflow name is no
  longer degenerate.
- The stall detector examines `RunningJobs() []*JobRun` (`JobRunSource`)
  rather than `RunningLoops() []*ControlLoop`.

- **BREAKING (pre-v1, no migration): one `Strategy` per SDLC replaces the
  `BranchingStrategy` + `MergeStrategy` pair.** A project names one SDLC and
  that strategy owns the branch, its base and target, whether the change is
  reviewed, how it lands and what follows: `Strategy{Name, PlanBranch,
  PlanMerge, PostMerge}`. The old split let a project select gitflow
  branching with a squash merge — a combination no SDLC describes, and one
  that discards the merge commit gitflow's history depends on. On the wire
  and in every SDK, `forge.branching_strategy` and `forge.merge_strategy`
  become `strategy`.
- **Every `BranchPlan` field is honoured.** `Base` and `Target` may differ,
  and the project's default branch is now a DEFAULT the strategy reads
  (`BranchPlan.Resolve`) rather than an override applied behind it — the
  `hooks.go` override that overwrote both refs is deleted. It made every
  plan single-ref and put gitflow out of reach entirely.
  `RequiresPullRequest` and `DeleteAfterMerge` were declared and never read;
  both are now recorded on the `Delivery` at `Prepare` and read by
  `Reviewable` and `Complete`. Branch lifecycle is decided once, on the
  plan, and copied into `MergeSpec.ExpectSourceDeleted`.
- **`ProjectBinding` is the project's autonomous-development
  configuration**, gaining `Strategy`, `Worker{Backend, Model}`,
  `Verification []string` and `MaxReviewRounds` — the settings that lived on
  the deleted canonical Workflow and are SDLC settings, not workflow ones.
  Validation is fail-closed with typed errors on every field.
- `Delivery` gains `Target`, `RequiresPullRequest` and `DeleteAfterMerge`;
  `Base` now means the ref the branch was cut from, and `Target` the ref it
  lands on.
- `sdlc.Workspace.Push` takes a `PushSpec`, whose `RemoteBranch` lets a
  change exempted from review land on the trunk directly. `GitPushRequest`
  gains the matching `RemoteBranch`; the push is still never forced.
- `ForgeIssue` gains `Milestone`, parsed by the Gitea adapter, so a strategy
  can route on it.
- `StrategyNotRegisteredError` loses `Kind` and gains `Available`;
  `ForgeNotRegisteredError` gains `Available`. Both refusals now name what
  the build DOES carry, rather than only what failed.

- **Recovery asks the runner where to restart.** `resumeStateFor(runner,
  interrupted)` consults `JobResumer` and otherwise restarts at the runner's
  first state; `resolveResumeState` loses its `bound` parameter and the
  unexported `boundJobResumer` seam B1 carried is gone. `resumeJob` resolves
  the runner from the persisted status and hands it to `launchJob`.
- `JobConfig.TaskID` keeps its accounting meaning for a workflow job started
  as an attempt at a Task — lease subject and generation, the synchronous
  `concludeAttempt`, the reaper's conclusion, stall membership and
  `JobContext.TaskID`/`Attempt`. Only the work-item mapping went.

- **BREAKING (pre-v1, no migration): `Project.Autonomous` gates the
  task-source poller.** A project that relied on a non-empty
  `DefaultWorkflow` alone to have its work adopted stops adopting; set
  `Autonomous` on it. `DefaultWorkflow` keeps only its original meaning —
  the workflow a Task under the project is auto-spawned into — and gates
  nothing.
- **BREAKING (pre-v1, no migration): `sdlc.companions` and
  `sdlc.worktree_root` are removed and refused by name at load**
  (`config.RemovedSDLCKeys` → `RemovedSDLCKeyError`), from the file and from
  the environment. Name the repositories under the project's
  `context_repos` instead.
- **BREAKING (pre-v1, no migration): the daemon no longer creates worktrees
  or copies companions.** The worker's container clones the project and its
  `context_repos` itself, so nothing the daemon makes has to be reaped, kept
  in step with the record, or reasoned about after a crash. `Prepare` now
  plans the attempt's branch, writes the `Delivery` and moves the issue
  label, returning no work directory; `Discard` does no filesystem work.
  `GitProvisioner.AddWorktree`, `RemoveWorktree`, `ListWorktrees`,
  `DeleteLocalBranch`, `DiscardedRefPrefix` and the `.factory/` companion
  directory are deleted, as is `sdlc.ValidateWorktreePathSegment`.

- **The job stepper follows the runner.** `JobStateMachine.svelte` built its
  steps from a hardcoded copy of the engine's thirteen job states. It now
  builds them from the states declared by the runner named on
  `status.runner` (absent → `workflow`) plus `completed`/`failed`, so an
  `sdlc` job renders its own eight states plus those two — ten steps — instead
  of a lead-driven DAG's thirteen. A runner this node does not register is
  said so in place rather than rendered as invented states.

- **BREAKING (pre-v1, no migration): there is no registered `sdlc`
  `JobLifecycleHooks` set.** `RegisterJobHooks("sdlc", …)` and
  `sdlc.HooksName` are deleted. The runner calls the module's moments directly
  through `job.RunStage(ctx, JobStagePrepare, …)`, so it gets the operator's
  stage timeout, `JobStatus.stage` and the stage event without the
  state→moment table — and can run `Reviewable` again on each review round,
  which the table cannot express.
- `TaskSourceSpec.Runner` is `sdlc` on every task the `forge_issue` source
  adopts, so a requeued task is re-dispatched by the runner that first ran it.
- **The SDLC module's seams are registered BEFORE `startOrchestration`** and
  its runtime after it. The stall detector's idle thresholds are validated
  against the states every registered runner declares; a runner registered
  afterwards would declare states the operator could not configure.
- The review gate's independence rule reads the author's model family from the
  **binding's worker** (`binding.Worker.Backend/Model`). It read it from the
  canonical `sdlc` workflow's worker role, and that workflow is gone.

- **`MountPolicy` admits the sockets root by construction.** There is no
  allowlist entry to remember: `orchestration.sandbox.allowed_mount_roots`
  stays the operator's own surface. The grant is the narrowest one that works
  — the socket file itself, one directory below the root, actually a socket on
  disk, and read-only — so the root, the session directory, and anything
  beside or below the socket stay denied, which is also what stops a caller
  mounting the root to enumerate the sessions inside it. The signing socket's
  container mount is now read-only to match; a unix socket is exempt from a
  read-only superblock's write check, so `connect()` is unaffected.

- **`recordTurnUsage` writes the counters and the ledger from one site.** The
  counters report and the ledger decides, and feeding both from one call is
  what keeps them from disagreeing about a turn: a turn is in both or in
  neither. A turn that drew on no pooled account is reported and not ledgered —
  the quota plane is keyed by account because an allowance belongs to one, and
  filing such a turn under a placeholder would make a fictional account the
  tenant's largest spender.

- **A turn whose backend reported no usage is recorded as an OCCURRENCE, not
  as a quantity.** The counters skip it, because they are the figure
  `LeastUsageAccountStrategy` balances a pool on and a zero there makes the
  account that ran it look perpetually least-used. The LEDGER records it,
  because the breaker reads occurrences: a success is what says an account is
  working again, and dropping the unmeasured ones left an account that could
  trip and could never be talked out of it by the very turn that proved
  recovery. The backends this bites are the ones that publish no token counts
  at all — the ACP JSON-RPC dialect and `codex exec` — for which EVERY success
  is unmeasured. Caught in peer review of this PR;
  `TestUnmeasuredSuccessUntripsTheBreaker` fails without the fix.

- **A FAILED turn is now recorded too.** Its tokens were spent if the backend
  reported any, and its occurrence is what the breaker is derived from: a
  ledger of successes says every account is healthy however hard it is failing.
  It is recorded even when the backend reported nothing, because a provider
  that refuses instantly costs nothing and is exactly the failure worth
  tripping on.

- **`WithTurnAttribution` now requires a job and no longer requires an agent,
  and carries the task.** The advisory counters' job dimension is
  per-agent-within-job and still refuses a job with no agent; the ledger's
  chain has no agent level at all, and a runner that prompts one session
  directly (`pkg/sdlc`) has a job and no agent. Requiring the agent dropped
  that whole population from the record the cap is decided from.
  `JobRun.Prompt` attaches the attribution at the envelope every runner already
  prompts through, so no runner can forget; a caller that attached a richer one
  keeps it.

- **A turn identity is minted in `planPromptTurn` rather than in the
  asynchronous path.** The ack a client correlates on and the ledger entry the
  turn is charged to are now the same value, and an id minted at the moment of
  recording would be new on every attempt — so a retried write would be a
  second charge rather than a converged one.

- **One feature, one docs folder.** `docs/agent-orchestration/` (10 files),
  `docs/sdlc/` (7) and `docs/agentic-projects/` (5) described one product
  area across three top-level folders. They are now
  [`docs/software-factory/`](../docs/software-factory/): five canonical files
  covering the orchestration engine, agentic projects, pooled provider
  accounts, the SDLC module and prompt sets, plus the supplements
  `sdlc.md`, `projects.md`, `accounts.md`, `prompt-sets.md`,
  `job-runners.md`, `autonomy-and-dispatch.md`, `job-admission.md`,
  `sandbox.md` and `cost-enforcement.md`.

  `docs/sdlc/` had no `cli.md`, `engineering.md` or `user.md`. Those sections
  are written from the code, not from memory: the `quicbaas sdlc` verb and
  flag tables from `cmd/quicbaas/sdlc.go`, the exported surface from
  `pkg/sdlc` and `pkg/service/sdlc_service.go`, and both error mappings from
  `pkg/api/rest/handlers_sdlc.go:80` and `pkg/api/grpc/server_sdlc.go:182`.

  Corrections made while verifying the moved text against the code:
  the Project service is served on all six transports, not "REST and embedded
  only"; `quicbaas project create`/`update` carry sixteen flags the tables
  omitted; the project CLI takes a positional project ID, not `--id`, and the
  flag is `--default-lead-agent`, not `--lead-agent`; five cross-references
  pointed at `docs/orchestration/*.md` and `docs/security/audit.md`, removed
  by the 2026-08-19 migration; a version conflict maps to gRPC
  `AlreadyExists`, not `Aborted`. Each correction is noted where it was made.

  Every file in the folder now carries a status banner and a `Last verified`
  stamp — `autonomy-and-dispatch.md`, `job-admission.md`, `job-runners.md`
  and `sandbox.md` had none — and the absorbed pages' deployment host, ports
  and agent principal names are replaced with published placeholders
  (feature-docs.md §10).

  Every inbound link is repointed: `README.md`, `docs/README.md` (one row in
  place of three, both migration counts recounted, a migration entry naming
  what was absorbed), `docs/desktop-gui/*`, `docs/ollama/architecture.md`,
  `docs/ssh/*`, `docs/scheduler/user.md`, `docs/multiprotocol-api/architecture.md`,
  `docs/embeddings/user.md` and `docs/barrier/engineering.md`. Fragments in
  `changelog.d/` are history and are left as written.

- **Every instruction the Software Factory sends an agent is now markdown a
  person can edit, not a Go constant.** The 149-line `WorkerCharter`, the issue
  contract, the round findings, the verification and review framing, the
  CI-red message, the park reasons and every outcome comment; and on the
  engine's side the worker, reviewer, planner, decomposition and validation
  prompts, the job memory's serialization, the resume priming and the spawn
  handshake. 56 prompts across two sets, embedded in the binary.

  `pkg/orchestration/prompts` is the generic package: `SetKind`, `PromptSpec`,
  `SetSpec`, a registry swapped as a whole under `atomic.Pointer`, a
  validator, a `${name}` renderer and a content hash. The `workflow` set is
  owned by `pkg/orchestration` from `promptdefaults/workflow/*.md`; the `sdlc`
  set by `pkg/sdlc` from `promptdefaults/sdlc/*.md`. **Those files are the
  system tenant's defaults** — what go-quicbaas#804 will seed into the system
  tenant and copy to each new tenant — and the tree says so.

  **Templating is `${name}` substitution against a declared variable list, not
  a template language.** `text/template` would let human-edited markdown carry
  `{{if}}` and `{{range}}` that no validator can judge, and an unvalidatable
  prompt is the failure the whole store exists to prevent. Loops, plurals,
  fenced logs, secret redaction, renumbered comments and every JSON assembly
  stay in Go as thin assemblers. A substituted value is never rescanned, so
  text an agent wrote cannot open a hole of its own.

  **The review control the charter's constant asserted is now enforced rather
  than assumed.** One validator runs at registration and (from #804) at save,
  on four rules: the body is not blank, every `${x}` is declared, every
  required variable is present, and every marker literal the engine parses is
  still there. Each refusal is typed and names the thing — `MissingMarkerError`
  names the marker *and what reads it*. A shipped default that fails its own
  specification panics in `init()` the way an unregisterable job runner does.
  The charter's markers are built from `TurnStopMarker` and every key of
  `stopCodeOutcomes`, so a stop code `ClassifyTurn` dispatches on is a code the
  charter must teach, and one it stopped teaching will not build.

  **Nothing an agent reads changed.** `testdata/prompts/*.golden` in both
  packages were written by the previous builders before a word moved, across
  the variable combinations each branches on — with and without a workspace,
  an issue with no body, a discussion whose blank comments still renumber, one
  failed check against several, a redacted log, a park with no evidence, each
  outcome remedy in its precedence order. Every one is byte-identical
  afterwards.

  The tenant store, inheritance, history, rollback, the
  `prompts:read|write|history` permission family, resolution at job launch,
  the six transports, the CLI and the GUI are go-quicbaas#804 to #807. Editing
  a prompt today is editing a file and rebuilding.
  `docs/software-factory/prompt-sets.md` describes what is built, what
  deliberately stayed in Go and why, and carries a catalogue of the
  instructions we are still paying a model to follow that ordinary code could
  do instead.

- **`JobConfig` and `StartJobRequest` carry `Params map[string]string`.** It
  is the missing half of the `JobRunner` seam: every other field describes the
  engine's own shape, so a runner whose job is about something else had
  nowhere to be told what. Opaque to the engine, namespaced by runner,
  validated by the runner before any goroutine or lease exists, copied on the
  way in, and — because it is persisted and displayed — never a credential
  channel.

  The commit status is published under **`quicbaas/review`** by default —
  the context branch protection requires fleet-wide — and the name is
  `ReviewerConfig.StatusContext` on the binding rather than a literal at the
  call site, so onboarding a repository that wants a different check name
  never means editing Go.

- **`sdlc.webhook.public_url` is required when the SDLC module is enabled.**
  Onboarding provisions a forge webhook pointing at
  `<public_url>/api/v1/sdlc/webhook/<projectID>`, and "the webhook points at
  *this node*" is a property of the node rather than of any project. It is
  refused at load rather than defaulted: a guessed origin would provision every
  managed repository to deliver into the void and report each one provisioned,
  with the failure silent on both sides — the forge records a delivery it made,
  and the node never sees one. A drift gate pins the path prefix against the
  route the router actually mounts.

- `JobRun.Park` takes the operator fault class as a third argument, so every
  park states whose fault it was rather than defaulting silently to the work's.

- **QuicBaaS no longer generates keys or certificates in six places; it
  generates them in one, and that one is gated by the build.** Owner ruling:
  *"we have certificate and key generation code in quicbaas, that shouldn't ever
  happen. We should be using the xkms SDK for keys and certificates."*

  Three non-test sites created private keys locally — `pkg/server`'s CA service
  adapter (a six-algorithm `ecdsa`/`rsa`/`ed25519.GenerateKey` switch), the
  first-boot admin bootstrap, and `quicbaas agent deploy` — while the file
  beside the first one documented go-xkms as the canonical issuer. Every
  cryptographic step now belongs to go-xkms: `CreateCSRWithKey` builds the CSR,
  `TrustedCA.SignCSR` signs it (the stack's single `x509.CreateCertificate`
  call), `EncodePrivateKeyPEM` encodes the key. `x509.CreateCertificateRequest`
  is gone from non-test code entirely, and with it the hand-rolled
  `x509.MarshalECPrivateKey` / `x509.MarshalPKCS8PrivateKey` / PEM-block
  assembly these three sites used to deliver a key. (`cmd/quicbaas/kms.go` still
  calls `MarshalPKCS8PrivateKey`, and correctly: it re-encodes a key an operator
  *imported*, which creates nothing.)

  The first-boot admin path is a straight deletion. quicbaas used to build the
  admin's keypair and CSR itself and feed them to qrdb as the CSR-sign path
  (Path B). It now leaves `AdminCSRPEM` empty, qrdb selects Path A, and
  go-xkms's own `CAAdapter.GenerateAdminCert` does the work through a seam
  quicbaas already populated. The credential is unchanged apart from gaining
  `OU=system` on the subject; the SPIFFE SAN, the SPKI binding and the
  `<data-dir>/admin/` bundle are identical.

  What could NOT be delegated, and why: go-xkms cannot return a private key on
  any backend. Its keystore wraps every generated key in a non-exportable opaque
  handle, so `TrustedCA.IssueCertificate` returns `PrivateKeyPEM` as `nil`
  always — now pinned against a real software CA in `pkg/testutil/xkmsca`. That
  is the custody rule rather than a gap: go-xkms applies the same rule in its own
  `pkg/init/firstboot_adapter.go`, generating the administrator's key outside the
  CA's keystore because *"it is the administrator's personal credential, not
  platform key material"*. So a credential the REQUESTER holds is created at the
  point of custody through the single audited generator
  `pkg/xkms.GenerateRequesterKey`, and the CA only ever sees a CSR. See
  `docs/certificate-authority/key-custody.md`.

  Honest note on entropy: the generator passes the go-xkms FIPS RNG resolver,
  but since Go 1.26 `ecdsa.GenerateKey` and `rsa.GenerateKey` **ignore** the
  reader they are given and use Go's own FIPS 140-3 DRBG. Only Ed25519 still
  consumes it. Both facts are asserted, so neither the code comment nor the
  documentation can drift from the toolchain, and the stale example in
  `pkg/xkms/rng.go` that advertised `ecdsa.GenerateKey(elliptic.P256(),
  xkms.Reader())` is corrected. The value of the single generator is the audit
  surface and the gate, not the entropy.

- `ReviewTrigger.TriggerReview` takes a `ReviewRequest` carrying the tenant, the
  project, and **either** a pull request number or a head commit, replacing the
  four positional arguments. A port that took only a number was a port a green
  build could not reach.
- `ReviewerCharter` is a function reading
  `promptdefaults/sdlc/reviewer_charter.md` rather than a Go constant, joining
  every other prompt in the set (#880).
- `NewReviewDispatcher` requires a `ForgeResolver`: whether a head is green, and
  which pull request a commit heads, are read from the forge.

- `DispatchReview` takes the `*ProjectBinding` the ingestor already holds rather
  than a project id, so the delivery half's whole decision — including the
  discovery mode — is in one function beside the dispatch table. No extra read.
- `pkg/server/lifecycle_sdlc_triage.go` becomes `lifecycle_sdlc_backstop.go`:
  one loop driving both missed-delivery backstops, each with its own cadence and
  its own log prefix.
- `pkg/testutil/giteafake` models pull requests and commit statuses — paginated
  and state-filtered listings, `GET /pulls/{n}`, and an appending status history
  — so the floor is tested end to end against the real Gitea adapter over a
  repository with **no webhook at all**.

- **The repository's gates are Go.** Seven of the eight tracked shell scripts
  under `scripts/` — 1,137 lines carrying real gate logic, six of them wired
  into `make` — are now Go commands under `scripts/<name>/main.go`, the idiom
  `scripts/localkeygen` already established. `verify-naming.sh` →
  `verifynaming`, `verify-api-shapes.sh` → `verifyapishapes`,
  `verify-cli-flags.sh` → `verifycliflags`, `verify-clean-docker.sh` →
  `verifycleandocker`, `verify-integration-teardown.sh` → `verifyteardown`,
  `docker-image-inventory.sh` → `dockerinventory`. Every gate reports the same
  0 / 1 / 2 contract — clean, a violation, could not run — with typed errors,
  and every one of them now has tests: one proving it passes on compliant
  input and one proving it FAILS on the violation it exists to catch. Several
  had no test at all.

  Two pieces are shared rather than copied. `scripts/internal/dockerinv` is the
  image-identity derivation, which `dockerinventory` prints and
  `verifycleandocker` links — so the inventory and the gate that checks cleanup
  against it cannot disagree about what this repository builds.
  `scripts/internal/gate` holds the exit contract, the typed errors, the one
  way to ask make for a variable, and the fake Docker daemon the two
  recipe-behaviour gates run their cases against. **That fake is the gate
  binary itself**, symlinked onto PATH as `docker` and dispatched on `argv[0]`:
  a Go gate that wrote a bash stub to make itself work would have moved the
  shell rather than removed it.

- **`make verify` is 20 seconds instead of 55.** `verify-cli-flags` built
  qrdbctl, extracted its flag set into `QRDB_FLAGS`, and never read the
  variable again — a minute of build time spent on a comparison nobody made.
  It is gone; xkmsctl and quicbaas are what the gate actually compares.

- **The integration suite's certificates now come from QuicBaaS's own CA.**
  `test/integration/gen-certs` was a 444-line parallel certificate authority:
  it built its own ECDSA root and its own leaves with raw `crypto/ecdsa` and
  `crypto/x509`, hardcoded five node hostnames, three name aliases per node and
  two loopback addresses inside the function that signed the certificate, and
  declared its own SPIFFE trust domain. Every node, every mTLS peer and the
  bootstrap admin in the integration cluster presented material that **no part
  of the product issues** — so any divergence between that lookalike and the
  real issuance path (extensions, SPIFFE URI shape, key usage, chain
  construction) was invisible to every test in the suite. A 5 MB unstripped ELF
  build of it was also tracked at the repository root, from `47f0b37b`, not
  gitignored.

  The fixtures are now issued by `pkg/server.NewCAService` — the CA adapter the
  daemon serves certificate operations through on every transport. Inside it,
  go-xkms does all of the cryptography: the requester key comes from the single
  audited generator (`pkg/xkms.GenerateRequesterKey`), the CSR from go-xkms
  `CreateCSRWithKey`, and the signature from the go-xkms CA's `SignCSR`, which
  is the stack's one `x509.CreateCertificate` call. The cluster topology — the
  identities and the names they are reached by — is a JSON declaration
  (`test/integration/certfixture/topology.json`), not a constant in a signing
  function.

  Four more helpers that minted their own material were folded onto the same
  path: the tenant-admin credential in `test/integration/helpers`, the software
  PIV credential in `test/integration/login`, the PIV/mTLS factor credentials in
  `test/integration/factors`, and the ceremony officer CSR in
  `test/integration/init`. The first two used to read the fixture CA's PRIVATE
  KEY off the mounted volume and sign with it; both now open the same CA the
  cluster was started with and ask it to issue. No `ca.key` is written any more,
  because a go-xkms keystore key is a non-exportable handle and the CA's
  material lives in the keystore where it belongs.

- **`make check-local-keygen` now covers `test/`.** The gate scanned `pkg`,
  `cmd` and `sdk` only, excluding the test tree outright on the grounds that a
  fixture minting a throwaway self-signed certificate is not a key-custody
  decision. That is true of a three-line inline fixture and was not true of what
  grew in the blind spot. The blanket tree exclusion is gone; `_test.go` files
  remain excluded uniformly across every tree, `-include-tests` still reports
  them for an audit, and an exemption is now an explicit `-skip` path rather
  than a tree nobody looks at. The suite proves the gate fails on a new bespoke
  generator under `test/` and passes the product's issuance path.

- UI: the Software Factory section's landing page is called **Dashboard** in the sidebar and on the page itself. The section heading already names the product; an item repeating it read as a second product name rather than as the page it opens (owner ruling 2026-09-11). The other two landing pages keep their distinct names, Overview and Cluster.

- **Asking the owner a question no longer spends an attempt.** A `needs_info`
  park is terminal until a person acts — it never retries on its own — so the
  attempt budget bounded nothing there; all charging it achieved was that when
  the answer finally arrived, readmission met a task with no allowance left.
  Measured on the burn-in fleet: three tasks at seven charged attempts against
  a budget of three, spent entirely on unanswered questions. This reverses the
  rule stated in `TestApplyConclusion_AParkAboutTheWorkIsStillCharged`; parks
  of kind `escalated` and `blocked` are unchanged and still charged.
- Refunded questions are counted in a new `question_attempts` field, separate
  from `environment_faults` and carried across every transport. The blocked
  comment names them apart, because an environment fault means the factory is
  broken while a question means the worker did exactly the right thing.

### Removed

- **`.github/workflows/task-worker.yml`** — the Gitea-side stand-in that
  claimed a `task:ready` issue and drove the SDLC from a runner shell. The
  Software Factory replaces it; nothing in the repository referenced it.

- **`PublicationPolicy` and `ProjectBinding.Publication`**, with every
  consumer across REST, gRPC/Unix, MCP, the embedded transport, the Go SDK
  and the TypeScript SDK. Nothing ever read it.

- **Bound-task mode.** A Job that was an attempt at a Task used to map its
  DAG work items one-for-one onto that Task instead of creating its own:
  `boundResults`, `bindWaveToTask`, `boundTaskResults`, the synthesized
  review tasks, the re-delegation that returned straight to executing, the
  memory-in-the-worker-prompt feedback channel, `resolveBoundResumeState`
  and `BoundTaskSessionError` are all deleted. It was the workaround that
  let one lead-driven loop pretend to be a delivery pipeline; a module with
  its own `JobRunner` is the real answer. **A workflow job attempting a Task
  now creates per-item Tasks like any other lead-driven job.**
- The routing hints are no longer copied into `Task.Metadata` under
  `host_affinity` / `gpu_required` / `backend`. They were written there
  because there was no schema field for them and nothing ever read them
  back; `Task.Routing` is the field. A task's metadata is now exactly what
  its creator supplied.

- **`orchestration.AgentSecurityContext` — a struct that read as a security
  control and was not one.** It carried an access token, an expiry, a correlation
  ID and a list of "IAM policy IDs created for this agent's session", with a
  `Validate` and an `IsTokenExpired`, and had **zero non-test references**:
  nothing populated it, and no authorization check consulted it. It has already
  misled one analysis pass into believing spawned agents were governed by it.
  Its sentinel and error type go with it.

  `AgentIdentity` stays, because it is real: `pkg/fleet` `ProductionEnroller`
  populates it from the daemon's registration and token exchange, and the
  daemon's own spawn server authorizes the central's inbound dispatch against its
  `Scopes`. Its doc comment no longer claims provisioning via
  `OrchestratorAuthService.CreateServiceAccount` (which has no non-test callers)
  and now states what it actually is in the control loop: a cost/audit
  attribution record, not an authorization control.

- **`scripts/e2e-remote-agent.sh` and the `e2e-remote-agent` target.** 176
  lines of SSH-and-Docker orchestration hard-wired to one developer's lab:
  a hard-coded host address, a lab bridge interface, and an unrelated project's
  workspace, plus
  OIDC credentials that must already exist on the remote. No CI workflow ran
  it, no documentation mentioned it, and `make integration-test-agents` covers
  the same ground in Docker. Porting it would have produced a Go program nobody
  runs.

  Its removal takes `$(DOCKER_IMAGE)-claude-code-agent:latest` out of
  `DOCKER_LOCAL_IMAGES` with it: that script's `docker build -t` was the sole
  producer of the tag, and `deployments/agents/docker-compose.yml`'s
  `claude-code-agent` service carries a `build:` with no explicit `image:`, so
  Compose names its image after the project directory rather than that. A tag
  no producer names is a tag cleanup must not reach — incident #3.

- The tracked `gen-certs` binary at the repository root
  (`git rm --cached`, now gitignored) and the `test/integration/gen-certs`
  package it was built from.

### Fixed

- **`TestWatcher_Debouncing` asserted a scheduler outcome, not the debouncing
  decision.** It wrote one file five times at 10 ms intervals, drained the
  watcher's event channel for five wall-clock seconds, and asserted the drained
  count was `<= 2`. That count is a function of how many `BatchInterval` ticks
  the writes happened to straddle, so on a loaded runner three or four events
  were a correct result being reported as a failure. Measured on the trunk
  binary at `-count=100` under 32 spinning load processes: **4 failures in 100**
  (`"3" is not <= "2"` ×3, `"4" is not <= "2"` ×1), matching the three CI
  reports on #511, #513 and #520 — none of whose diffs touch `pkg/rag/watcher`.

  The test now removes the periodic flush from the picture entirely
  (`BatchInterval` is set past any plausible runtime, so the ticker never
  fires), confirms each of the five writes has actually reached the debouncer
  before making the next one, then flushes explicitly and asserts the five
  buffered writes emerge as **exactly one** event carrying the newest write.
  Nothing is measured against elapsed time, so there is no count left for the
  scheduler to change.

  Confirming each write before the next is what gives the assertion its teeth:
  it establishes that several distinct file system events really were buffered,
  so a single flushed event can only be coalescing and not the writes having
  gone unnoticed. With the path-keyed coalescing removed from `debouncer.Add`,
  the test fails on that assertion with 6, 9 and 10 events across three runs.

  Watching-behaviour is unchanged; this is a test-only fix.

- **A one-shot CLI that exits successfully having written nothing is no longer
  reported as a completed turn.** An empty stdout buffer fails
  `json.Unmarshal`, so it reached the raw-stdout fallback and produced a turn
  whose single content block held the empty string — byte-for-byte what a CLI
  reporting `{"result":""}` produces. A dead process and an empty answer were
  the same `PromptResponse`, and no caller could tell them apart. Such a run
  now fails with `ErrOneShotNoOutput`.

  The distinction is the one this package already draws for token counts: an
  absence is not a measurement of zero. A result object saying the answer was
  empty is a claim the CLI made; a silent exit is the absence of any claim.
  Whitespace-only output is treated as nothing, so the fail-open cannot return
  one byte away.

  Nothing shipped differently before this: `ParseFinishReport` already rejected
  such a turn downstream. What changes is the diagnosis an operator reads —
  the CLI that produced nothing, rather than the finish schema.

- **A negative token count from an agent CLI no longer sums a turn to zero and
  bills it as nothing.** `TokenUsage`'s dimensions are `int64` decoded straight
  from a subprocess's JSON, and a negative literal decodes without complaint.
  `{"input_tokens":1,"output_tokens":-1}` summed to zero, read as "the CLI
  reported nothing", and the turn was discarded before it reached the cost
  ledger. An account whose turns keep summing to zero looks perpetually
  least-used, so `LeastUsageAccountStrategy` keeps selecting it.

  Negative dimensions are now clamped to zero **where the value enters** —
  `TokenUsage.UnmarshalJSON` for CLI output and the protobuf rebuild for a
  remote daemon's evidence — so one bad dimension can no longer cancel a good
  one, and no reader downstream is handed a value it was not written for.
  `Total`, `Empty` and `Add` are unchanged.

- **A failed account create no longer keeps the scope default pointer it
  claimed.** `accountStore.create` claims a vacant scope's default pointer
  before it writes the account record, and every failure between the two
  returned without giving the pointer back — leaving the scope naming an
  account that was never created. The pointer is now released, guarded by
  `CompareAndDelete` on this call's own account ID, on every exit before the
  record write succeeds.

  **The residue was durable, not transient.** The election heals only a pointer
  whose holder has no record, and the create that fails most often is a
  duplicate ID — whose record exists, in another scope. That is the one state
  the store deliberately refuses to heal, because it cannot be told apart from
  a move in flight. So a scope whose first create failed was left permanently
  without a default: `StaticAccountStrategy` and every unpinned spawn found no
  default account there, and every later create in that scope reported
  `Default=false`.

  Winning an election and claiming a pointer are now separate answers.
  `electDefaultLocked` reports both: a pointer that already named this account
  was written by an earlier call, so a create that fails must leave it exactly
  as it found it. Only a pointer this call wrote is released.

  The write-then-claim ordering is unchanged — reordering would close the same
  window but gives up the "pointer written BEFORE the record" property the
  store is built on, and that decision is not this fix's to make. The sibling
  case where a create with `Default: true` destroys the scope's previous
  default is tracked separately.

- **`OIDCProvider.UserInfo`'s call-site comment no longer describes a username
  fallback the endpoint does not have.** The fallback was deleted in #390
  (`596e6cab`); the doc comment on `userInfoSubject` was updated and the one at
  the call site was not. It went on claiming that a token minted before the
  `uid` claim "falls back to the subject string", and that the fallback was safe
  because it "applies the SAME disjoint-shape rule the session resolver does".
  Neither clause was true.

  Documentation only — no behaviour change. It is recorded as a fix rather than
  a chore because a stale comment describing *behaviour* costs a reader some
  confusion, while one describing a **guard that does not exist** costs them
  their conclusion: anyone auditing `/oauth2/userinfo`, or re-adding a
  resolution fallback, would have believed a disjoint-shape rule already covered
  them.

  The argument now lives on `userInfoSubject` alone and the call site points at
  it. Stating it twice is what allowed one copy to rot.

- **`TokenLiveness`'s doc block no longer describes the deleted subject-guessing
  path as the live behaviour for a token carrying neither claim.** Its
  "neither claim" bullet still routed the reader to "the legacy dual-lookup
  below, with its documented rename residual", while `principalLive` denies such
  a token outright — and while the closing paragraph of that same block already
  said inferring service-principal status from a failed lookup **was a live
  authorization bypass** and had been removed. One comment block asserted both.

  This is the worst of the three, because it sits in the doc block of the
  security decision function and names the lenient path as still running. A
  reader who trusted it and restored that behaviour would have reopened the
  bypass its own final paragraph describes. Re-pointed at `principalLive`, which
  states the rule and why nothing needs the old path back.

- **Three more comments describing the deleted subject-guessing path as live,
  and misstating its consequence in the reassuring direction.** `oidc.go`'s
  refresh-session freeze, `oidc_tokens.go`'s hardware-login refresh mint, and
  the doc and failure message on
  `TestOAuthRefreshTokenRedeemedAtTheSessionEndpointKeepsTheImmutableHandle` all
  said a token minted without the immutable handle would "land on the legacy
  subject rule" — a lenient path that would drain as old tokens aged out.

  It does not. `principalLive` DENIES a token carrying neither `uid` nor a
  service marker, so such a renewal is dead at its next liveness check. Freezing
  `UserID` is therefore load-bearing rather than belt-and-braces, and anyone
  tidying it on the strength of the old wording would have caused silent session
  death instead of a soft landing. The hardware-login copy was the worst: it
  spelled out the full #276 bypass in the present tense, reading as a live known
  hole.

  The past-tense account on `TestHardwareSessionDoesNotOutliveADeletedUser` is
  deliberately left alone — a comment describing what the code once did wrong is
  not stale, and it is the reason that test exists.

- **`PushService` no longer reports an unavailable hub as an empty or missing
  channel.** `NotificationHub.GetChannel` and `ListChannels` carry no error, so
  a hub whose loop is gone answered not-found and an empty list — the same
  answers a healthy hub gives for a name nobody created and for having no
  channels. `PushService` surfaced both through APIs that do carry an error, so
  `ListChannels` returned `([], nil)` for a dead hub, `GetChannel` answered from
  its metadata cache with a nil error, and `Publish` continued on that cache.
  The hub keeps its exported signatures; `PushService` now uses internal
  error-returning queries and reports `ErrHubStopped` (`ErrUnavailable`)
  instead of converting "the hub did not answer" into an answer.

  This state does not require a shutdown. `PushService.Start` runs the hub's
  loop on a context derived from the caller's, so cancelling that context ends
  the loop while `ps.running` stays set, and `PushService.Stop` holds the same
  flag set for up to five seconds while it waits for the loop to leave.

- **The one test guarding #448's role-sentinel distinction could not fail for
  the reason it named.** `TestQRDBRoleStorage_CreateRole` asserted
  `errors.Is(err, ErrRoleAlreadyExists)` under the comment "name collision maps
  to the broker's ErrRoleAlreadyExists sentinel". `QBError.Is` compares the
  **code** alone, so that assertion is equally true for a group conflict, a user
  conflict, or a duplicate role ID — every sentinel in the package carrying
  `ErrAlreadyExists` matches every other.

  Measured: with a name collision mapped to `ErrGroupAlreadyExists` the old
  assertion still passed. It now asserts the error's `Op` (which separates role
  from group and user) and its condition (which separates a duplicate NAME from
  a duplicate ID, since those share both code and `Op`).

  This does **not** make the sentinels matchable — that is a broader change to
  how every consumer tests for "already exists", tracked on #449 — but a test
  standing in for the guarantee must not be blind to it in the meantime.

- **A `429` inside a credential, a byte offset or a token count no longer
  classifies a non-limit failure as a provider rate limit.**
  `matchHTTPStatusLimit` tested `strings.Contains(lowered, "429")` — an
  unanchored substring — plus any context word anywhere in the same buffer, and
  it ran on the **raw** stderr tail rather than the redacted evidence. Agent
  stderr routinely carries the injected credential, so an API key whose body
  contained `429`, next to an ordinary word like "limit", was enough.

  The status must now stand alone as a number. Measured on the unanchored
  version, `4294967296` (2^32) and `4291` both matched; they no longer do.

  **This is not a mislabel.** A provider-limit classification selects a
  different failure response — the turn is backed off, retried, or the account
  rotated — so a misclassified failure was hidden behind a plausible-looking
  limit instead of being surfaced as the fault it was.

  The boundary is written as explicit alphanumeric delimiters rather than `\b`,
  because `\b` treats `-` as a boundary and provider keys are hyphen-segmented:
  `sk-ant-429-xyz` would have satisfied `\b429\b`. Every separator a status code
  legitimately appears beside — space, colon, comma, quote, `=`, `/`, newline,
  parenthesis — still qualifies.

  The context-word requirement is unchanged and still required: the two
  narrowings answer different questions, and neither subsumes the other. A file
  path ending `:429:` still satisfies both, so this closes the credential,
  byte-offset and token-count cases rather than the whole class the context
  words were written for.

- **The module no longer consumes `task:ready` on an issue it will never act
  on.** The mirror claimed the trigger label on EVERY parked item, including
  parks that can never return to the queue — a terminal state, or a spent
  attempt budget. On those, `readmissible` refuses for a reason no later pass
  can change and `armHandBack` has nothing to arm, so the strip repeated on
  every sweep: an operator applied the label, the next poll removed it, and
  nothing else happened. Measured twice on the burn-in node 2026-09-04, on
  `go-truststrap#25` — label applied 13:32:15, gone 13:32:26, item `exhausted`,
  no readmission, no work item, no worktree, no session.

  Ownership of the trigger is now decided by one predicate, `triggerReclaimable`,
  which the arming shares: the module may take the label off only where a
  hand-back on it could ever be taken up. An unresumable park keeps the label,
  which is the `#198` display wart `ValidateTriggerLabel` already accepts for
  exactly that state — a label that reads wrong is recoverable by looking, and a
  consumed hand-back is not.

- **Every trigger decision now reaches the log, naming the issue and the work
  item.** `MirrorReport` carries `TriggerEvent`s for each removal and for each
  trigger deliberately held, and `MirrorReconciler.RunPoll` delivers its report
  to a new `onReport` hook. The polling floor is the only path on a node with no
  webhook route and it discarded that report entirely, so the most consequential
  forge action the module takes was invisible. Removals log at INFO; a held
  trigger is a standing condition and degrades through the existing
  first-or-changed suppression, keyed by work item so two stranded issues do not
  silence each other. The held message names the condition and stops there:
  there is no verb that raises `AttemptBudget`, so telling an operator to raise
  it would be advice the module cannot take.

- **An adoption that cannot be made durable leaves the label alone.** The claim
  path's ordering — create the work item, then remove the trigger — is now
  enforced by a postcondition: `createFromIssue` returns a typed
  `WorkItemNotDurableError` if the store reports success without assigning an
  id, because a record `FindWorkItemByIssue` cannot answer for is not a claim,
  and stripping the label on the strength of it spends the hand-over on nothing.

- **A `429` between hyphens or underscores is no longer read as an HTTP 429.**

  `httpStatusLimitPattern`'s doc comment says it is written as explicit
  delimiters rather than `\b` because `\b` treats `-` as a boundary and
  provider keys are hyphen-segmented — `sk-ant-429-xyz` would satisfy
  `\b429\b`. The character class it actually used, `[^a-z0-9]`, treats `-` as a
  boundary in exactly the same way, so the comment stated an intent the pattern
  did not have (#530).

  The class is now `[^a-z0-9_-]` on both sides. `-` and `_` are identifier
  characters here, not separators: they segment provider keys, request ids,
  trace ids and the snake_case field names in a JSON error body. Every
  separator a status code legitimately appears beside — space, colon, comma,
  quote, `=`, `/`, `.`, newline, parenthesis — still qualifies.

  The context-word requirement is unchanged.

- **A tenant's built-in roles no longer strand on the grant they were seeded
  with.** `admin`, `operator`, `so`, `user`, `auditor` and `custodian` were
  copied from the build's definitions when the tenant was created and never
  touched again, while every ordinary write to a built-in role is refused
  (`SystemRoleImmutableError` from go-qrdb, `ErrSystemRoleImmutable` here). A
  build that renamed or added a permission therefore left every existing
  tenant on the old grant **with no remedy at any privilege level** —
  measured on the burn-in node, where a tenant still carried
  `sdlc:register/update/deregister`, held none of the live `sdlc:` verbs, and
  got a 403 with nothing in the log saying why.

- **A truncated WebAuthn credential id no longer reads as a missing
  credential.** `DELETE .../users/{user_id}/webauthn/credentials/{credential_id}`
  answered `404 no credential <id> is registered` for any id it did not hold,
  including a *fragment* of one the account does hold. A base64url credential
  id has no fixed length, so any prefix whose length is a multiple of four
  decodes cleanly into bytes that match nothing — a copy/paste that dropped
  the tail of a 43-character id was indistinguishable from "that credential is
  already gone", and the only remaining recovery was the bulk delete, which
  takes every working passkey with it. The delete now recognises the case and
  answers `400` (`InvalidArgument` on gRPC) with the new typed
  `iam.WebAuthnCredentialTruncatedIDError`, naming the full id so the next
  command is the correct one. (#574)

- **A published `JobStatus` is now immutable, and sub-job lineage lives on
  the run.** `appendChildJobID` appended to the *published* status's
  `ChildJobIDs` slice in place, from the goroutine that spawned the child,
  while status polls read the same value — and the envelope's snapshot now
  reads it too. `JobRun` owns `ParentJobID` / `ChildJobIDs` / `SpawnedBy` /
  `SpawnedAt` under its own lock; `AddChildJob` and `RecordParent` record
  them and republish a COPY of the status by compare-and-swap, so a
  concurrent state change is retried against rather than lost, and every
  snapshot carries the lineage forward. Caught by the CI race detector.

- The daemon e2e drives the runner again (`cmd/quicbaasd/sdlc_loop_e2e_test.go`,
  `-tags integration`): a labelled issue becomes a Task, the Task becomes an
  `sdlc` Job, and the job reaches a merged pull request through the real store,
  the real git provisioner and the real review gate — asserting exactly one
  worker session, no decomposition, and the issue body in the worker's prompt
  verbatim. Also: a review round on the same session, the trunk-based
  direct-push carve-out, gitflow's hotfix back-merge, and a killed node whose
  successor resumes the same branch and pull request. The scripted backend
  plays the container entrypoint, cloning from the workspace spec the daemon
  mounted — so the test proves the daemon clones nothing.

- **A decomposed job's tasks are created under the job's project, and a
  `project_id` that is not a project id is refused.**

  Two defects on the same identifier (#613).

  `ControlLoop.handleAssign` built its `CreateTaskRequest` with no `ProjectID`
  at all, and `WorkItem.ProjectID` — a field that has always existed — was
  never set by any production path. So every task the engine decomposed a job
  into was created **unscoped**: invisible to the project's task listing,
  uncounted by the project's `MaxConcurrency` quota, and leased under the
  unscoped key segment. The lead is given the project only as decomposition
  *context*, so nothing in its answer was bound to it.

  `ControlLoop.scopeWorkItems` now binds every decomposed item to the project
  the job runs under, for the lead's items and the reviewer's follow-up items
  alike, and `handleAssign` passes it through to the task. The job's project
  **overwrites** whatever the item carries, including a project the agent named
  itself: an agent must not be able to move work into another project by
  mentioning it. A job with no project leaves its items unscoped, because that
  is a real state.

  `CreateTask` copied `req.ProjectID` onto the record unexamined. A project's
  ID is the UUID `CreateProject` mints and its NAME is free text, and nothing
  downstream re-checks which one it was given — a listing filters on the id and
  a quota counts leases under the id's subtree, so both quietly find nothing.
  `CreateTask` now refuses a `project_id` that is set but is not a UUID, with a
  typed `InvalidProjectIDError` naming the value and the field. An empty
  `project_id` is still accepted and still means unscoped.

- **The stall detector reads the runners' declared states instead of keeping
  its own copies of them.**

  `JobStateSpec` has carried `IdleThreshold` and `SessionBacked` since runners
  were introduced, and its doc comment said the stall detector read them. It
  did not. The detector kept three hand-maintained tables —
  `DefaultJobIdleThresholds`, `sessionBackedJobStates` and `WatchedJobStates()`
  — and `KnownJobStates()`, the registry view written for exactly this, had no
  callers anywhere in the repository. A runner declaring a state outside those
  tables, or a bound on one, would have been silently unwatched (#621).

  The engine's bounds now live on `workflowRunner.States()`, where the runner
  that waits is the one that says how long the wait may be, and
  `DefaultJobIdleThresholds()`, `WatchedJobStates()` and the detector's
  session-backed set are all derived from `KnownJobStates()`.

  A state two runners share has one envelope-wide answer, because the detector
  reads `JobStatus.State`. `mergeJobStateSpec` folds the declarations:
  `SessionBacked` is a disjunction, so a state any runner drives with a live
  session stays session-backed and a stalled job there is still ended;
  `IdleThreshold` takes the longest declared bound, because a shorter one would
  judge another runner's job late by a clock that is not its; `Label` takes the
  first non-empty in registry order. A state no runner bounds takes the new
  `DefaultJobIdleThreshold`.

  **No effective threshold changes.** `sdlc`'s eight states keep the bound and
  the session-backing they had, asserted against the pre-change tables verbatim
  by a test in `pkg/server`, which is the only place both runners are
  registered.

  `config.OrchestrationWatchedJobStates` remains a restatement, because
  `pkg/config` cannot read `WatchedJobStates()`: `pkg/orchestration` imports
  `pkg/interfaces` which imports `pkg/config`, so the reverse edge is a
  production import cycle, not merely a test one. Its comment said the latter;
  it now says the former and names the two seams that would close it. The drift
  test that holds the two in step is unchanged.

- **The worker's checkout is actually made now.** The container entrypoint
  contract said the image's entrypoint clones the project and its context
  repositories from the mounted workspace spec — but the ACP spawn clears the
  image entrypoint and runs the agent binary as the container's command
  (`spawnContainerJSONRPC`), so nothing ever ran it. Every worker came up with
  an empty `/workspace`, and the charter's "Your branch is already checked out"
  was false on any real image. The daemon e2e passed only because its scripted
  backend played the entrypoint itself.

  The `sdlc` runner's `initializing` step now drives the clone INSIDE the
  container through `ContainerRuntime.Exec` (`pkg/sdlc/checkout.go`), from the
  same `WorkspaceSpec` it materialized at `/run/quicbaas/workspace/workspace.json`:
  the project into `<checkout_root>/<project name>`, each context repository
  beside it, the planned branch cut from its base or fetched and continued when
  a prior attempt pushed it, and the project's commit author written into the
  checkout. The daemon still touches no filesystem but the empty directory it
  bind-mounts. Authentication is the credential-helper shape `publish.go`
  already uses — the helper reads the forge token out of the mounted file when
  git asks, so no credential value reaches argv, the environment or a log line.
  The step is idempotent, so a resumed attempt adopts the checkout its
  predecessor's container made rather than failing on a non-empty directory.
  Failures are `CheckoutCommandError` (output carried on the field, never in
  the error string), and every command with what it said is recorded on the job
  under the `sdlc:workspace_checkout` audit event.

- **The sdlc signing agent's socket now fits in the kernel's `sun_path`
  field.** It was bound under `Project.Workspace.Path` —
  `<orchestration.projects_root>/<tenant_id>/<project_id>/workspace` — which
  measured 148 bytes on the burn-in node against the 107-byte limit
  `MaxSigningSocketPath` enforces. The budget was `len(projects_root) + 88`, so
  every projects root longer than 19 characters failed, and it failed at
  `initializing` on every delivery. #624's e2e passed only because its temp
  root was short.

  The socket moves to a short, dedicated per-session root:
  `<orchestration.sockets_root>/<12 hex characters>/agent.sock`. The new key
  defaults to `$XDG_RUNTIME_DIR/quicbaas`, or `<storage.data_dir>/s` when
  there is no runtime directory, and it is independent of the projects root —
  a 200-byte projects root no longer moves it at all.

- **A sockets root no socket could be bound under refuses the daemon at
  startup.** The arithmetic is fixed — the session directory and the socket's
  name are constant widths — so `EnsureSigningSocketRoot` measures the
  effective root when the module is built and returns a
  `SigningSocketRootError` naming the root, the longest path it yields and the
  limit. A root that cannot hold a socket safely (world-writable, a symlink,
  not a directory) is refused the same way with a
  `SigningSocketRootUnusableError`. The go-xkms caveats are unchanged: the
  session's own directory must not already exist, and the OS temporary
  directory is still not a candidate parent — it is world-writable, which is
  now a startup refusal rather than a bind-time one.

- **A daemon killed mid-attempt no longer leaks its signing-agent session
  directory into the sockets root.** An attempt that *ends* releases its agent
  — the runner's teardown stops the session on a context detached from the
  attempt's, so a cancelled or failed attempt still unlinks its socket — but a
  process killed between the agent's bind and its release cannot. The sockets
  root outlives the daemon (`$XDG_RUNTIME_DIR/quicbaas`, or
  `<storage.data_dir>/s`), so on a node that kills jobs those 0700 directories
  and their dead sockets accumulated without bound. Nothing was exposed: the
  agent goroutine died with the process, the names are random, and a session
  never adopts an existing directory.

  `EnsureSigningSocketRoot` now sweeps the root when it prepares it, which is
  the one moment the daemon knows the root and has nothing of its own bound
  under it. The removals are reported to the host as a `SigningSocketSweep`
  and logged at INFO with the count; a sweep that cannot be completed — the
  root refusing to be enumerated, or an identified orphan refusing to be
  removed — is a new `SigningSocketSweepError` and a startup failure, for the
  same reason an unusable root is.

  **Liveness is decided by the socket, not by the clock.** An agent's listener
  dies with the process that held it, so a socket that refuses a connection
  belongs to no running attempt. The sweep asks rather than assuming "this
  daemon has only just started, so nothing here can be live": that invariant
  holds for one daemon per root, and the default root is reached by every
  daemon of the same user, so a second one starting must not unlink the
  first's live sockets.

  It removes only what the runner mints — a directory named exactly
  `SigningSocketDirNameLen` hexadecimal characters, holding nothing but
  `agent.sock`, and that socket answering nobody (an empty one is a process
  killed between the agent's mkdir and its bind). A foreign name, a file, a
  symlink, a directory with other contents in it and a directory the daemon
  may not read are all left where they are, and the existing refusals — a
  symlink root, a root writable by group or other, a root past the `sun_path`
  budget — are all evaluated *before* the sweep, so a refused root is left
  exactly as it was found. The socket path budget arithmetic from #628 is
  unchanged.

- **The tenant secret vault is authorized the same way on every transport.**
  PR #679 (#534) moved the eight REST `/api/v1/secrets` routes off go-qrdb's
  `credentials:*` family — which guards qrdb's named-credential store, has no
  tenant namespacing, and is therefore registered `ScopeCross`, system tenant
  only — and onto the `ScopeTenantOnly` `secrets:{read,write,delete,list}`
  family qrdb declares for exactly this consumer. The gRPC and MCP tables were
  left naming `credentials:*` (#682), so the same principal storing the same
  secret was admitted over REST and denied over gRPC, the Unix socket and MCP:
  an authorization outcome that depended on which wire the call took.

  All fourteen `quicbaas.kms.v1.SecretsManagement` RPCs and all thirteen
  `quicbaas_secrets_*` MCP tools now carry the REST family, verb for verb —
  `list` enumerates names, `read` returns secret material or its metadata,
  `write` is every mutation, `delete` is removal. The
  `(qrdb.v1.permission)` annotations in `api/proto/kms.proto`, which qrdb's
  unified-server interceptor enforces, were regenerated from the table by
  `go run ./scripts/protoannotate`. QUIC carries the REST routes over HTTP/3
  and the Unix socket carries gRPC, so neither needed a table of its own.

  Each plane pins itself in its own package, and the gRPC and MCP suites drive
  go-qrdb's real RBAC authorizer to prove the three outcomes the family exists
  to produce: a tenant is admitted in its own vault, refused when it names
  another tenant, and the system tenant is denied. That last one is qrdb's
  deliberate `ScopeTenantOnly` posture; restoring a private system vault needs
  a new upstream scope and is tracked in #689. There is no `credentials:*`
  fallback for system callers — it would reopen the cross-tenant reach #534
  closed.

- **A worker can check out over ssh at all.** The Software Factory worker image
  installed `openssh-keygen` — for `gpg.format=ssh` commit signing — but not
  `openssh-client`, and git has no built-in ssh transport: it execs `ssh`. So
  the first containerized worker runs turned every
  `git clone --origin origin ssh://git@…` into `sh: ssh: not found` and exit
  128 (proven live on the burn-in, #749). The image now installs
  `openssh-client`, and asserts `git --version` and `ssh -V` at BUILD time as
  the uid the spawn runs as, so a missing tool fails the image rather than a
  job in a container nobody can see into.

- **The Software Factory worker can run `make lint` now.** The worker image
  carried git, ssh, make and the Go toolchain but no linter, so a binding whose
  verification commands are a Go project's own — which is all of them — hit
  `make lint` exiting 2 on a tree that was perfectly clean (observed on the
  go-truststrap binding, whose Makefile words it *"golangci-lint is required but
  not installed"*). `make build` and `make test` passed in the
  same container, so every review round failed on the verification step and
  every Go job escalated to a human.

  `deployments/agents/software-factory-worker/Dockerfile` now installs
  **golangci-lint**, **gosec** and **govulncheck** in the toolchain stage with
  `go install` — the way the CI runner installs the same three — and copies
  them into the runtime stage. They go to `$(go env GOPATH)/bin`, not merely
  onto the `PATH`, because a Go Makefile resolves the linter as
  `$(shell go env GOPATH)/bin/golangci-lint` and `test -x`es it; a binary
  reachable only through `PATH` would have left the target still reporting the
  tool as missing. The image declares `GOPATH` rather than deriving it from a
  `$HOME` the spawn does not promise. gosec and govulncheck are there because
  `make check` (fmt vet lint gosec vuln) and `make security` name them; trivy
  is deliberately not, because it downloads a vulnerability database on every
  run and a sandbox's network policy is the operator's to decide.

  **The versions have one home.** `GOLANGCI_VERSION`, `GOSEC_VERSION` and
  `GOVULNCHECK_VERSION` in the Makefile are now the repository's only copy:
  `make install-tools` installs them, `make build-worker-image` passes them to
  the image as build arguments, and CI reads them (`make print-GOLANGCI_VERSION`)
  instead of repeating them in `ci.yml`. `install-gosec` and
  `install-govulncheck` no longer install `@latest`, which contradicted the
  pins CI already applied. A worker that lints with a version CI does not use
  produces a review verdict the merge then contradicts.

  The image's build-time smoke check — the one that already ran `git --version`
  and `ssh -V` as the uid the spawn runs as — now also runs the three tools and
  asserts the linter at the `GOPATH` path. `make test-worker-image` goes
  further on the built image: it checks the reported version against the pin,
  then lints a vendored module clean **and** requires a finding on a module with
  an unused function, so a linter that silently no-ops fails the target. Both
  run with the container on `--network none`.

- **The job stall detector could not read a single session, so it concluded
  nothing.** `JobStallDetector.addressable` probed `SessionStatus` on the
  sweep's own context. That context comes from the daemon's maintenance
  ticker and carries no principal, while the session service resolves
  tenancy from the context and from nowhere else — so every session-backed
  check answered `orchestration: tenant ID required` and every verdict was
  `session_unknown`. On the burn-in node this repeated every two minutes for
  the whole of a job's `reviewing` wait: the detector was inert in
  production, and no worker was ever concluded gone. `examine` already held
  `JobStatus.TenantID`; it now passes it down and the probe is made under
  the job's own tenant via `ContextWithTenant`, the same way `RecordJobDeath`
  binds one. A run whose status names no tenant is still refused and still
  reports `session_unknown` — the resolution is the job's answer, not a
  default. (`#776`)

- **A containerized session reported `active` after its container died,
  holding the job's lease and its project's only slot forever.** A container
  session has no supervisor: `docker run -i --rm` belongs to the container
  runtime, so there is no `*exec.Cmd` for `procReaper` to `Wait` on, and the
  container's death reaches the daemon only as EOF on a stdio nothing reads
  between prompts. `ACPBackend.Status` inferred liveness from the stream-json
  mode alone and answered `active` indefinitely; the burn-in node sat at
  `pending=1 inflight=1 slots=0` for nine minutes with a dead worker holding
  the slot. `Status` now asks the runtime — `ContainerRuntime.IsRunning` —
  whenever the session records a container. Not running, or a
  `ContainerNotFoundError` because `--rm` already removed it, is `closed`.
  Any other runtime failure is returned as an error rather than guessed at,
  because the stall detector turns a state into a conclusion and a guess in
  the not-live direction ends work that is still running. The session's own
  record still outranks the probe: a concluded or supervised-exited session
  is `closed` without the runtime being asked. (`#774`)

- **A remote daemon's "I no longer hold that session" was indistinguishable
  from "I could not be reached".** The daemon maps its own
  `SessionNotFoundError` onto `codes.NotFound`, and
  `RemoteACPBackend.Status` wrapped every non-OK status in
  `RemoteBackendRPCError`. The stall detector type-asserts for
  `*SessionNotFoundError` to tell a vanished session from an unreadable one,
  so a dead remote worker read as permanently unknown and its job was never
  ended. `Status` now translates `codes.NotFound` back into the package's own
  typed error; every other code stays an RPC error, so an unavailable daemon
  is still never mistaken for a dead agent. (`#774`)

- **A worker turn that changed nothing was charged as a failure of the work,
  and its reply was thrown away.** Measured on the burn-in node: three
  attempts at `go-truststrap#26` (jobs `1d680be2`, `68782d66`, `08628ce5`)
  each ran the identical charter prompt, each returned after 3–12 minutes,
  each then ran `make build / make test / make lint` on an UNCHANGED tree,
  and each failed with `sdlc: task 46dac86c… produced no changes in
  /workspace/go-truststrap`. Every one was charged against the attempt
  budget and the next dispatched with the same prompt, so the task ended
  `failed`, `reason: budget_exhausted`. The job records held four events
  apiece and `memory: {}` — **nothing recorded what the worker said**, so
  nobody could tell whether it had asked a question, cited a rule it may not
  break, or died.

  Three things now happen instead.

  **Every turn is an event.** `sdlc:agent_turn` carries the attempt, the
  review round, the elapsed time, a census of the content blocks the backend
  published (tool use included where the backend publishes it), the stop
  reason, the token accounting, the classification (`outcome=`) for a turn
  that changed nothing, and the reply itself — truncated at
  `TurnReplyLimit` (4096 bytes) with the cut marked, never dropped. The turn
  is classified before its own event is written, so one event answers both
  what the worker did and what the factory concluded — and the cap applies
  only where the reply is written, because the declaration sits at the END
  of a reply and capping first would read a long, careful stop as a worker
  claiming work it never did. It is written on the
  failure path too, so a turn whose prompt errored still leaves an account —
  without an outcome it never earned. On a `NoChangesError` the reply is on the error, which
  is what the task result carries.

  **A turn that changed nothing is classified rather than charged.** The
  charter now requires a worker that stops without finishing to end its
  reply with `SDLC-STOP: <code>` on its own last line, and the runner reads
  that declaration and nothing else — no prose is grepped for a decision
  that costs a task its budget. `question` and `owner-decision` park the
  task `needs_info` with the worker's own text as the issue comment;
  `environment`, and any code this binary does not know, park it `blocked`;
  an empty reply is retried ONCE with the silence stated and then escalated
  naming it. Only a reply that declared no stop — a worker reporting work on
  a tree it did not touch — is still `NoChangesError` and still a failure of
  the work.

  **"Changed nothing" is a question about THIS turn**, so it is answered
  against a baseline commit the runner reads before the worker is prompted:
  a clean tree and a `HEAD` still on that baseline. Asking instead whether
  the branch is ahead of its base — which it permanently is once round one
  has pushed, and which a re-spawned container for a resumed attempt checks
  out — would answer "productive" for every turn after the first, dropping
  the follow-up worker's declaration and sending the stale head it never
  touched to verification and review. That is the same silent loop for the
  commonest shape of all: a task whose pull request already exists.
  `AheadOfBase` still decides what may be published and what an ending
  attempt has worth pushing; it no longer decides what one turn did.

  Each park carries a typed unblock condition (#759) — `owner_ruling` for a
  question or a cited rule, `operator_repair` for a broken environment or a
  worker that said nothing — composed with `ComposeBlockedReason`, so the
  sweep reports who is being waited on instead of passing the task over in
  silence. The worker's reply is the condition's DETAIL and never follows the
  marker: the marker is read with `LastIndex`, so text after it would let a
  worker declare the condition its own task is parked under.

  The park reaches the task through the new `JobRun.Park`, which
  `applyConclusion` honours ahead of the reaper's death, ahead of the fault
  classes and ahead of the budget; without that seam a parked job read to the accounting as an
  ordinary failed attempt and the next one was dispatched. The park rides the
  persisted `JobStatus` rather than only the live run, because a daemon that
  dies between writing the failed status and applying the conclusion leaves
  the lease reaper to rebuild it from that record — stamping it `abandoned`
  and requeueing a task a person was already waiting on, which is the same
  loop surviving a restart. It is recorded at the moment the judgement is
  made rather than in the escalating handler, because `SetState` persists a
  state before that handler runs; and it carries a `Surfaced` flag set only
  after the comment lands, so a park whose surfacing FAILED concludes as
  `parked_<kind>` and the conclusion seam posts it, instead of taking the
  silent path in the one case where nothing else will speak. Every park runs
  through the one helper — the exhausted review (`max_review_rounds`), which
  is the common ending in production, included — and marking one surfaced
  publishes and persists a fresh status rather than mutating the one
  concurrent readers hold; `JobRun.restore` hydrates it back on resume, so a
  restart recovers the judgement instead of erasing it with its first
  snapshot. It concludes the
  task as `runner_parked` — a conclusion reason of its own, rendered
  `OutcomeSilent`, because unlike the operator's explicit `BlockTask` this
  park has already reached the issue: the run's `Blocked` moment posted it
  under the very marker the conclusion seam would use, so a row there would
  put two comments with one marker on the issue. The attempt that
  ran is still charged — a turn that reached the model made a judgement about
  the work, which is what the budget counts — but the task now PARKS instead
  of being re-dispatched, so the rest of the budget is spent on the attempt
  that follows the answer rather than on re-asking the question.

  **The identical prompt is never sent twice.** A no-change turn is carried
  on `Delivery.LastTurn` across attempts and rendered into the next
  attempt's prompt — what the previous worker said, that it changed no file,
  how its stop was classified — which is evidence that worker could not have
  had. Behind it, the prompt's SHA-256 digest is recorded with the turn and a
  run that composes a prompt whose digest matches one that already produced
  no changes refuses to dispatch it and parks with that as the stated reason.

  And the verification commands no longer run on a tree the worker did not
  touch: `executing` routes straight to the classification, recording an
  `sdlc:verification_skipped` event that names the outcome.

- **A task that spent its attempt budget concluded in silence.** Task
  `46dac86c…` (go-truststrap#26) charged all three of its attempts by 04:36 and
  concluded `failed / budget_exhausted`; two hours later the forge issue still
  carried `factory:in-progress`, had no comment, and had had its trigger label
  consumed — from the owner's side, indistinguishable from work in progress.

  The cause is a seam that did not exist. The `Blocked` lifecycle moment
  belongs to a JOB: it runs inside the control loop on a live `JobContext`,
  which is why the escalation on go-truststrap#57 posted and relabelled
  correctly. A TASK's conclusion is decided somewhere else entirely — in
  `orchestration.applyConclusion`, after the run has returned, and on the
  reaper's goroutine when the node that held the run is gone. Every ending
  reached that way (the budget spent, three consecutive environment faults, a
  fault an operator must repair, a reaped job with no attempts left, an
  operator's own `BlockTask`, and the `ReadmitTask` that undoes one) wrote
  nothing to the forge at all.

  `orchestration` now names its conclusions in a closed vocabulary
  (`TaskConclusionReason`, nine members) and announces each one, exactly once,
  to registered `TaskConclusionObserver`s — from `concludeAttempt` (the loop
  and the reaper both) and from the block and readmit verbs. The announcement
  runs on a context detached from the caller's and bounded at two minutes: the
  task is already durable, so it must still reach the issue while the run that
  produced it is torn down, and a forge that will not answer must not hold a
  job goroutine or a reaper sweep open. An observer may not change the
  outcome; a report that fails is logged and nothing else.

  `pkg/sdlc` renders every member from ONE table (`conclusionOutcomes` →
  `outcomeSpecs`), which the `Blocked` moment now reads too, so the escalation
  comment and the exhaustion comment are the same renderer with different rows.
  `TestConclusionOutcomes_CoverEveryReason` fails if the engine names a reason
  this table does not, and `Hooks.TaskConcluded` refuses such a conclusion with
  a typed `UnknownConclusionError` rather than posting nothing — the silence
  is refused at both ends.

  A spent budget now posts `### This task has spent its attempt budget` with
  the attempt accounting, the attempt history and the last attempt's error
  (which is where go-quicbaas#787 puts the worker's final reply), moves the
  issue from `in_progress` to the binding's `escalated` label, and records the
  write as an `outcome_comment` artifact on the Task. A readmit posts
  `### This task has been readmitted` and clears every label the module owns.

  Two judgements are worth stating. The exhausted comment takes the
  **`escalated`** label rather than a new `exhausted` key: `labels:` is
  operator configuration and `ForgeConfig.Label` answers an unknown key with
  the empty string, so a new key would have left every binding already in the
  field applying no label at all. And it says the task **cannot be
  readmitted** — `taskTransitions` has no edge out of `failed`, so offering
  `task readmit` there would be offering a command that is refused; the route
  back is the runbook's re-apply-the-trigger-label.

  A failed attempt that leaves budget behind still concludes nothing and posts
  nothing: the task is requeued and the next attempt starts.

  The one renderer composes with go-quicbaas#784: a park reason carrying a
  typed unblock condition still renders `**Unblocks when:**` and
  `**Cleared by:**`, and still says "nothing here" when a sweep can decide the
  condition — with a spent budget outranking it, because no sweep can return a
  task with no attempts left.

  See [docs/sdlc/outcomes.md](../docs/sdlc/outcomes.md).

- **37 of 44 tenant sessions were `active` with nothing behind them.** On the
  burn-in node `GET /orchestrator/sessions` listed 44 sessions, 37 of them
  `active` with a last activity between hours and six days old and no process,
  container or job behind any of them. An operator could not tell which of the
  37 was real, and the list reported `created_at: 0` for all 44.

  The cause is that a session RECORD is durable and a session PROCESS is not,
  and exactly one route closed the gap: a job that reached its discard hook
  asked `CloseSession` to release what it held. A job that failed, was aborted
  mid-stage or panicked never got there; a job whose node died was concluded by
  the reaper, which knew nothing about sessions; and a session that was live
  when the daemon restarted had its record SKIPPED by
  `LoadPersistedSessions` — deliberately, against a later boot that might
  register its backend — which is the hope that produced the 37.

  Session reconciliation now closes all four routes onto the ONE terminal
  transition `session_conclusion.go` already owns, and every closed record
  carries a typed `SessionRecord.ConclusionReason` written atomically with the
  terminal state (`AgentStore.ConcludeSession`, which refuses to overwrite a
  first ending):

  - **Startup** — `LoadPersistedSessions` asks LOCALITY FIRST. A local
    record's process died with the previous daemon, so one whose backend is no
    longer registered, or that is not persistent, is concluded `node_restart`;
    a persistent one is still restored `resumable`. A REMOTE record names a
    process on another host that this restart did not touch and that is
    reached through the remote resolver, not the local backend table — so it
    is concluded only on positive evidence that its daemon has left (the
    resolver cannot reach the backend and the fleet registry has no
    registration for its pin), and then as `agent_gone`. At boot that registry
    question is presence rather than heartbeat recency: every registration
    predates the restart, so a live peer necessarily looks silent until it
    checks in, and concluding on that would close every remote worker's
    session on every restart.
  - **Every terminal job path** — `finishJob` and the reaper's
    `RecordJobDeath` conclude `job_concluded` for every session still bound to
    the job. The binding is read from the durable records rather than from the
    `JobRun`, so it survives a run that never untracked what it spawned and a
    job whose run object never existed in this process.
  - **Agent unregister** — `RemoveAgent` concludes `agent_gone` for every
    session whose `HostAffinity` names the departing registration.
  - **The maintenance sweep** — `Sweep` now runs `SweepSessions` after the
    reaper and the stall detector, on the same ticker.

  Both the boot recovery and the sweep now enumerate through `TenantLister`,
  the seam the task dispatcher and the task-source poller already use, and
  visit each record under a context scoped to its owner. The durable
  orchestration KV routes every read to the tenant on the CONTEXT, and both
  passes run on contexts that carry none — so the cross-tenant scan they used
  saw the system tenant's records and nothing else, which is why no tenant
  session had ever been restored or reconciled on a routed node. A tenant that
  cannot be listed (a sealed barrier) is logged and skipped rather than ending
  the walk.

  The sweep needs TWO signals and never acts on the clock alone: quiet for
  longer than the longest job idle bound AND either a terminal job or a daemon
  that is unregistered or has not heartbeated within
  `orchestration.heartbeat_timeout` — a setting that was configurable and unread
  until now. Both corroborating reads are fail-closed, so an unreadable job
  record or registry closes nothing.

  Reconciliation never becomes a second owner of an ending. A record this
  process holds live is concluded through the existing compare-and-swap as a
  nudge; a record it does not hold live goes through `concludeAbsentSession` —
  a per-session lock, a re-read under it, and a store write that keeps the
  first attribution. Each conclusion is also recorded on the job: a
  `session_concluded` audit event, and the session dropped from
  `JobStatus.SessionIDs`, so a job never claims to hold a closed session.

  **A conclusion is all of it or none.** The session record is the commit
  point and is written LAST — after the log's terminal transition and after
  the job's tidy-up — so `status == closed` means "complete" by construction.
  The order was the other way round, and the failure was unrepairable: a
  record written closed over a `concludeLog` that then failed was skipped by
  every later pass, because a pass reads the record, sees closed and returns.
  The job-side cleanup moved inside the transition for the same reason —
  after the commit point it was the step no retry could reach — and with it,
  an operator's close and a supervisor's exit observer now owe the job the
  same tidy-up a sweep does. Every step before the commit is idempotent, so a
  resuming pass repeats work rather than duplicating it: one terminal event,
  one audit line, however many attempts it took.

  **Only a genuine absence is vacuously complete.** Because the closed record
  is believed, every step ahead of the commit has to tell "there is nothing to
  do" from "I could not find out". The job tidy-up collapsed every
  `loadJobStatus` failure into the first, so a transient read error or a
  corrupt record let the conclusion walk past it and close the session — and
  the invariant then guaranteed no later pass would revisit the pair, leaving
  the job pointing at a closed session forever. `jobStatusAbsent` now admits
  only a KV not-found as absence; read, unmarshal and unavailable errors are
  returned. The same line is drawn where the session's job is resolved: a
  store that cannot answer is an error, not "no job".

  `CloseSession` can now close a stale record. Previously the only sessions
  that NEEDED closing — a durable record saying `active`, no live entry, no
  backend that would admit to it — were the only ones the close verb refused
  with "not found"; it now concludes them as `operator`, and closing an
  already-concluded session stays an idempotent success.

- **The session list accepted a `status` filter and ignored it.** The SDK has
  exposed `ListSessionsRequest.Status` and the REST transport has sent
  `?status=` since they gained the field, but the REST handler read only
  `backend` and the domain request had nowhere to put it. Invisible while the
  service effectively listed live sessions; once this change merged durable
  records into the listing, a caller asking for ACTIVE sessions was handed
  CLOSED ones back — on the one surface where the leak is read. `Status` is
  now on the domain request, on the proto (field 3) and parsed by REST, gRPC,
  MCP and the embedded transport, and it filters BOTH the live and the durable
  branch. It runs after the durable `closed` verdict, so it never answers for
  a state the listing does not report, and an unrecognised value is refused
  with `ErrSessionStateUnknown` rather than silently matching nothing.

- **The session list reported `created_at: 0`.** `sessionStore` now stamps
  `CreatedAt` at write time when the caller supplies none — backends disagree
  about whether they report a spawn time at all — and `ListSessions` falls back
  to the durable value when a live entry carries none, so no session that
  exists can be listed as created at the epoch. On gRPC, `SessionInfo`'s times
  were built with `time.Unix(nanos, 0)`, reading a nanosecond field as seconds
  and putting the instant tens of billions of years out, past what a protobuf
  timestamp can carry; they now go through `unixNanoTimestamp`, which also
  sends an unset instant as an absent timestamp rather than as 1970.

  Every orchestrator SESSION response goes through the helper, not only the
  list entries: spawn, prompt (both the synchronous turn and the async ack),
  status (including `last_activity`), close and the list envelope all stamped
  `UnixNano` and all converted as seconds. The task and agent converters in
  the same file have the same defect on their own surfaces and are left to
  go-quicbaas#818.

- **`TestSweep_ConcludesAJobWhoseWorkerSessionIsGone` asserted a lease release
  it had not waited for.** A bound job's slot is freed by `concludeAttempt`
  inside `finishJob`, which runs after `JobRun.execute`'s last deferred call
  sets `run.finished` — so reading the lease the instant `awaitFinished`
  returns reads ahead of the release. It passed only because nothing competed
  for the scheduler: adding a single unrelated store read to `Sweep` makes it
  fail one run in ten, reproduced on an untouched base branch. The assertion
  is unchanged and now waits for it (`awaitLeaseReleased`, the same
  timer-and-ticker idiom as `awaitFinished`).

  See [docs/software-factory/engineering.md](../docs/software-factory/engineering.md).

- **An untenanted turn wrote its transcript where nothing could read it, so
  every session the UI opened showed only `system joined`.** Every durable
  orchestration record is keyed by `StorageTenant(ctx)`, which substitutes the
  system tenant for a caller carrying none — an in-process job runner, an
  embedded consumer, a test. The session event log's producers stamped
  `TenantFromContext(ctx)` instead, which for those callers is the empty
  string, and the KV log REFUSES an event with no tenant. The refusal went to a
  log line and the turn carried on, so the session record existed under
  `system` and its conversation existed nowhere: the prompt the SDLC runner
  sent, the worker's reply, its tool use and its summary were all dropped, and
  the only event an operator saw was the `operator_joined` their own attach had
  just caused.

  The tenant is now resolved on `AppendNextSessionEvent` — the documented
  single write path, so a future producer inherits the agreement instead of
  having to remember it — and inside both log implementations' key builders, so
  the key a transcript is stored under always matches the key it is read back
  from. An event that names a tenant explicitly is untouched: a cross-tenant
  append is still a caller bug the log rejects.

- **Cost Tracking showed the workflow runner's iteration budget instead of
  spend.** `#/cost` rendered a gauge reading "0.0% Iterations", "0 iterations
  across 3 jobs" and a per-job breakdown of `0/10` for three sdlc attempts.
  Those are `JobStatus.iteration` and `JobConfig.max_iterations` — the
  *workflow* runner's fields. The sdlc runner does not iterate, so they are
  structurally zero for it, and they were never a cost in the first place.
  Meanwhile the real spend was in the ledger and reached no one.

  The page now reads the ledger: the tenant's roll-up with a drill-down along
  the chain, tokens in and out, the accounts that paid and each account's live
  quota window. The job detail **Cost** tab reads that job's ledger entries —
  it previously looked for `token_usage` in job memory, which no production
  writer sets, so it said "No cost data available for this job" for every job
  that had ever run. The iteration gauge renders only for `runner=workflow`
  (`isWorkflowJob`, the job page's own rule from #796); for any other runner
  the panel says so in place, naming the runner.

- **The job page's Cost tab is offered for every runner again.** #796 hid it
  for the sdlc runner, correctly at the time: the tab then held nothing but
  the workflow runner's iteration gauge and the job-memory token panel above.
  Once it reads the ledger the reason evaporates — every runner burns provider
  tokens — and keeping it hidden left an sdlc job's real spend unreachable on
  its own page, which is exactly what #794 measured. Only the GAUGE is
  runner-gated now; the **DAG** tab remains the workflow runner's.

- **Three absences the UI used to render as zeroes.** The rules live in
  `cmd/quicbaas/frontend/src/lib/cost.ts` so they are tested rather than
  re-derived in a template:
  - **cost** is a dash and "no price sheet — cost unmeasured", never `0.00`.
    Nothing prices a turn (go-quicbaas#791), so `cost_micros` is UNMEASURED and
    the server says so in a sibling `cost_measured` flag a renderer must
    consult. The flag is DERIVED from the data, so the price source can land
    without every reader changing.
  - **an account with no cap** reads "No spend policy", which is a fact, and
    an account the server could not read reads "Spend policy unknown", which
    is a different one. Collapsing them would let an unwired deployment report
    every account as uncapped.
  - **a deployment recording no consumption** answers `503` / `Unavailable`
    and the page says so, rather than rendering an empty report: "nothing is
    being recorded" and "nothing has been spent" are opposite facts and only
    one of them is reassuring.
  - **a moment that never happened is omitted, not sent as the year 1.** Every
    optional instant on the report — `first_at`, `last_at`, a window's
    `frees_at` and the breaker's timestamps — is a pointer, because
    `omitempty` does NOT omit a zero `time.Time`: for a struct field
    `encoding/json` treats nothing as empty. A non-pointer field always
    serialises, so an absent moment would have crossed as
    `0001-01-01T00:00:00Z` on REST, on MCP, and on the desktop binding (which
    re-marshals the SDK type straight to the frontend) — a real date a
    renderer draws as January of year 1, which is this feature's own rule
    broken by the encoder rather than by the arithmetic. The gRPC projection
    already got this right; the JSON transports did not. Guarded by tests that
    read the encoded JSON, because the struct cannot tell the two encodings
    apart.
  - **an account store that cannot answer** fails the report, while an account
    that is merely GONE does not. The ledger is append-only and outlives the
    accounts it names, so a deleted account keeps its spend with its allowance
    marked unknown; a KV fault, by contrast, would otherwise have made every
    account read "spend policy unknown" beside healthy token totals drawn from
    the separate ledger store — a fault rendered as a fact, and inconsistent
    with the ledger's own rule that a subtree it cannot scan fails the call.

- **The job page was the workflow runner's page, for every runner.** An
  `sdlc` job — one attempt at one issue, in one container, with no lead agent
  and no DAG — rendered `Workflow —`, `Agent —`, an iteration gauge reading
  `0/10` and `Tasks 0%`, and rendered none of what it does have. Attempt 3 of
  go-truststrap#26 said nothing about being attempt 3, about which container
  did the work, about the run ending with `produced no changes`, or about
  where the branch was; a merged run linked neither its pull request nor its
  review rounds.

  The page is now built **by runner**. An sdlc job gets the attempt and its
  budget, the agent (linked into the fleet), the session, a stage timeline
  with per-moment durations, the delivery with its pull request and every
  review round, the verification output, the typed outcome, and the worker's
  last turn when the daemon recorded one. The iteration gauge, task
  percentage, DAG tab and cost tab are shown only for `runner=workflow`. A
  record naming no runner is a workflow job, which is the engine's own reading
  of an empty `JobStatus.Runner`.

  The panel decisions are pure functions in
  `cmd/quicbaas/frontend/src/lib/jobDetail.ts`, so they are tested without
  mounting anything and the component stays a rendering of them.

  The worker's turn is split before it is shown. `pkg/sdlc` records each turn
  as `job.Audit("sdlc:agent_turn", turn.Describe())` (#787), and `Describe`
  writes a header of `key=value` counts, a blank line, then the reply. The
  page splits at the FIRST blank line — the reply has blank lines of its own
  — and renders the counts as metrics beside the title rather than inside the
  box labelled as the worker's words: `tokens_in=1843` is the daemon's
  measurement, not something the agent said. A turn whose reply is `(the
  worker answered with no text)` is named as **silent**, which is the
  condition three attempts at go-truststrap#26 died of while the page said
  nothing at all. The producer is read opportunistically: no event, no panel.
  `TERMINAL_REASONS` covers the whole closed conclusion vocabulary as a map,
  asserted against `TaskConclusionReasons()`, so a reason added on the server
  and forgotten in the UI fails a test instead of rendering a raw wire string.

- **Retry was permanently disabled and keyed off the wrong thing.** The button
  appeared for `state === 'failed'` and was hard-coded `disabled` with "not
  yet available in this version". It is now **Readmit**, it returns the TASK
  to the queue, and it is enabled exactly when the server says the task may be
  readmitted: `abandoned` parks and may be, `budget_exhausted` fails and is
  terminal, and both are "the attempts ran out", so nothing in the UI can
  derive it. `readmitTask` is wired across the TypeScript SDK's transports.

- **The detail page was populated from the job LIST, which carries no
  provenance.** `ListJobs` returns the raw persisted statuses; only
  `GetJobStatus` applies the task enrichment. Opening a job from the list — or
  by direct route — therefore rendered no attempts, no delivery, no review
  rounds, no terminal reason, no verification and a dead Readmit button: every
  panel this change adds, on the most common path into it. The page now paints
  the list row as a placeholder and replaces it with the record read by id.

- **Readmit threw in desktop mode.** The TypeScript Wails transport called
  `OrchestratorBinding.ReadmitTask`, which did not exist. The Go binding is
  added, taking the SDK request struct like every other task verb on it.

- **A finished job reported its last stage as "(still open)".** The timeline
  marked the final span open merely because nothing followed it — but nothing
  follows it precisely because the job stopped there. Only a job that has not
  reached a terminal state can still be inside a moment.

- **The delivery shown was the task's latest, not the attempt's own.** Task
  artifacts are stored once per name and replaced on resubmission, while a
  retried task keeps one record; published under a flat name, attempt 3's
  pull request overwrote attempt 1's and attempt 1's page then showed work it
  never did. Delivery artifacts are now scoped to the attempt that published
  them (`pull_request@a3`), so every attempt's delivery survives and each job
  reads its own. The per-task page groups them by base name and shows all.

- **The review gate bypassed the verification recorder.** The sdlc runner
  still called `Validators().RunPipeline` directly for the forge review, and
  only `JobRun.Verify` records results — so a review refusal, and the
  redelegation it causes, rendered an empty verification list even though a
  validator had run and answered. Every runner path goes through `Verify`.

- **The desktop binding dropped every new field.** `OrchestratorBinding`'s
  `GetJobStatus` hand-built a ten-key map, so `runner`, `task_id`,
  `agent_id`, `stages`, `attempts`, `attempt_budget`, `terminal_reason`,
  `readmit_allowed`, `delivery` and `verification` never reached the desktop
  UI — which reloads through `GetJobStatus` for precisely those. It returns
  the SDK status now; a projection is a second wire format that nothing
  tests. The Go SDK's `JobStatus` and its gRPC and embedded converters carry
  the fields too.

- **Long review rounds were silently dropped.** The task store offloads an
  inline artifact past its size limit to a `kv_key` and clears the content,
  so the job page decoded the record and found nothing — showing every short
  review and losing every long one, which are the findings worth reading. The
  reviews artifact is now dereferenced through the store before decoding, and
  an unresolved reference is a hard error rather than an absence.

- **`ReadmitTask` was unusable over MCP.** It was registered as a tool but
  missing from the transport's result-transform table, so a SUCCESSFUL
  readmit fell through as the raw tool map and the client refused it as an
  invalid response type. `BlockTask` had the identical gap and is fixed with
  it; a test now asserts every task-lifecycle tool has a decoder, which is
  what found the second one.

- **The project dialog promised a clear it cannot perform.** The server's
  update is presence-based and offers explicit clear flags only for the
  description, the default workflow and the context repositories, so emptying
  any other box sends nothing and the stored value stays. The SSH access-key
  help text nonetheless invited leaving it empty to fall back to the signing
  key — true on create, false on edit — so an operator could clear a stale
  key, save without error, and keep using the old one. The edit dialog now
  states the rule once, at the top, and the SSH help text tells the truth per
  mode. Adding `clear_git_*` end to end is an API change across every
  transport and the store, which is not this change's to make; what is this
  change's is to stop the UI promising it.

- **Saving any project edit in the browser failed with 400.** The TypeScript
  `updateProject` sent `PUT /api/v1/projects/:id` with no `tenant_id` query
  parameter, and the handler derives the tenant from the query and refuses
  before it reads the body — so the SPA's edit dialog could not save at all,
  which also meant the #797 hydration fix could not be exercised. The verb now
  carries the tenant on the URL like its siblings, with a path test.

- **A capped project could not be set to unlimited.** A quota of 0 means
  unlimited on the project record, in the dialog and in the docs, but the
  update applied a quota only when it was non-zero — so an operator could lift
  a cap, watch the save succeed, and stay capped. The three quotas are now
  presence-based end to end (proto `optional`, pointers through the REST
  request, service, both SDKs and the CLI's flag-changed check), so omitting
  one leaves it alone and sending `0` lifts the cap.

- **No page ever linked a delivered pull request.** The frontend filtered task
  artifacts on `kind === 'pull_request'`, a kind the engine's own artifact
  validator refuses — the runner publishes `{kind: 'url', name:
  'pull_request'}` — so the filter matched nothing that could exist. It now
  matches on the published NAME, and the job and task fixtures carry the bytes
  the runner actually writes.

  Closes #796.

- **The project edit dialog opened with every Git setting blank.** Editing an
  existing project showed no repository URL, no default branch, no commit
  author and no signing key, on every project that had them. The form hydrated
  from `project.git?.repo_url` — and `project.git?.author?.name`,
  `project.git?.signing?.key?.scope`, and the rest — a nested member the API
  has never produced: `pkg/api/rest.ProjectRESTResponse` is flat
  (`git_repo_url`, `git_author_name`, `git_signing_key_scope`, …) and is what
  every transport serializes. The write path was already correct, which is why
  nothing failed loudly: a save just carried the operator's re-typing.

  The TypeScript SDK's `Project` type declared the nested mirror, so the form
  was type-correct against a shape that does not exist. **One shape, and it is
  the one on the wire**: `Project` is now flat and matches
  `ProjectRESTResponse` field for field. The nested-only helper types
  (`ProjectGit`, `ProjectWorkspace`, `GitAuthor`, `KMSKeyRef`,
  `CommitSigning`, `ProjectPermissions`, `ProjectQuotas`) are deleted rather
  than left as a second vocabulary for the same record.

  The same nesting was wrong for the other members and is fixed with it: the
  workspace path (project list row, edit dialog, spawn dialog) read
  `workspace.path`, the quotas read `quotas.token_budget`, and the access
  matrix read `permissions.agent_roles`, all against members the API does not
  send.

  `projectForm.test.ts` now hydrates from a verbatim `GET
  /api/v1/projects/{id}` body and asserts every git control is populated, plus
  a round trip proving that loading and saving an untouched project sends
  nothing but the two identifiers. Hydrating from a hand-written object is
  what let this live: the fixture obligingly had the nested member the server
  never sends.

  Closes #797.

- CI: the peer-review workflow no longer dies before checkout on a pull request that carries no labels. Gitea renders the label list as JSON `null`, and the reviewer-resolution step iterated it with `jq '.[]'`; the list is now normalised to `[]` once at the top of the step (#812; closes the duplicates #786 and #798).

- **A task page said "no agent has matched this task yet" about a task that
  had dispatched three times, run three jobs and ended `failed`.** Measured on
  the burn-in node at `#/tasks/8bf2fb5f…`: the header counted `Charged /
  budget 3` and `Dispatched 3`, and every line under it was false —
  `JOBS (0)`, `PULL REQUESTS (0)`. Three separate defects produced one page.

- **`GET /api/v1/orchestrator/jobs?task_id=<id>` accepted the narrowing and
  ignored it.** The handler read only `tenant_id`, and
  `AgentService.ListJobs` had no filter to pass it to. Measured: asking for
  task `8bf2fb5f…`'s jobs returned seven jobs belonging to tasks `13d36256…`
  and `f1155264…`. Any client that trusted the query got another task's
  attempts and no way to tell.

  `ListJobs` now takes a `*JobFilter`, matching `ListTasks`'s shape, and
  applies `TaskID` against the job's own binding (falling back to the
  launching config for a record persisted before the binding moved onto the
  status). Wired on every transport — REST `?task_id=`, gRPC
  `OrchestratorListJobsRequest.task_id`, MCP
  `quicbaas_orchestrator_list_jobs{task_id}`, Unix via gRPC, QUIC via REST,
  the in-process embedded transport, the Go SDK `ListJobsRequest.TaskID`, the
  TypeScript SDK `listJobs(tenantID, taskID)`, the Wails binding and
  `quicbaas orchestrator job list --task`. A nil or empty filter still lists
  every job: *no narrowing asked for* is not *narrow to nothing*.

- **Concluded jobs were durable and unlistable: the writer filed them where
  the listing did not look.** A job record's tenant lives in its KEY
  (`job:{tenant}:{id}`), but the store beneath the orchestrator routes by the
  tenant on the operation's CONTEXT. `persistJobStatus`, `loadJobStatus` and
  the restart scan all ran on a bare context; `ListJobs` scanned on the
  REQUEST's. On a barrier-isolated tenant those are two different backends, so
  the tenant listing returned only the jobs still in memory — seven, all
  started after the daemon's current boot — while `GET
  /orchestrator/jobs/{id}` happily answered for a record two days older from
  the same store. Every task older than the process rendered its attempt
  history as `JOBS (0)`, permanently. Same class as #820.

  All four job-record paths are now deliberately untenanted, documented where
  they are declared and in
  [job-admission.md](../docs/software-factory/job-admission.md#the-attempt-history-a-task-can-be-read-back-through).
  It has to be untenanted rather than tenanted: the restart scan enumerates
  every node's interrupted jobs before any request exists, and the reaper's
  death record is written for a tenant whose barrier may by then be sealed —
  a subsystem whose purpose is to record what happened cannot fail closed on a
  seal. Isolation is the key prefix, which a listing is still bounded by. A
  record written with no tenant now files under the system tenant, where a
  listing can name it, instead of at an empty key segment.

  **The four share the tenant detachment but NOT a timeout**, which is why
  there are two helpers rather than one. `jobRecordOp` bounds a single record
  read or write at 5 s, which those two operations have always carried;
  `jobRecordScope` bounds the two SCANS by their caller and nothing else, as
  they have always been. A fallback ceiling on the scans would make a
  deadline-less REST listing inherit it as the only bound in the chain, and a
  tenant with thousands of concluded records — or a store whose prefix scan is
  simply slower — would have its attempt history truncated with the scan error
  only logged: the same symptom, through a different door. The boot budget is
  therefore still `Server.ShutdownTimeout` end to end, including the
  synchronous project lookup a resumed job performs. Cancellation is forwarded
  in both, so a listing stops when the request it serves is abandoned.

- **`GET /orchestrator/jobs` and `GET /orchestrator/jobs/{id}` read the tenant
  straight off the query string.** They were the last two orchestrator routes
  that did not go through `resolveOrchestratorTenant`, so a caller that
  omitted `?tenant_id=` was refused with "tenant ID required" instead of being
  served its own tenant, and the system-tenant fallback every sibling route
  applies did not apply to them. Both now derive the tenant the same way as
  the rest of the surface: explicit `?tenant_id=` (the documented
  control-plane override), then the authenticated token's `tenant_id` claim,
  then the system tenant.

  What guards cross-tenant reach is unchanged and is NOT the derivation: the
  query parameter still wins by design, and a caller naming another tenant is
  stopped by the route's `orchestrator:*` permission and by the orchestrator's
  own `validateTenant` / `TenantGuard.ValidateTenantAccess`. A deployment that
  installs no guard has no cross-tenant check on these routes, exactly as it
  has none on every other orchestrator route.

- **The task page's empty panels asserted things that were not true.**
  "Dispatch requested; no agent has matched this task yet" is a claim about a
  task that has never dispatched, and it was rendered for every empty Jobs
  panel. The panel now distinguishes the facts an operator needs apart:
  nothing has run, something ran and its records could not be read, the read
  is still in flight, and a settled task that never dispatched — the second of
  which names the attempt count and says plainly that it is a gap in what the
  page can read, not a statement about the work. The pull-request panel
  likewise separates "no attempt has run", "ended `failed` before publishing
  (3 attempts ran)", "completed without publishing" and "not published yet".

  The page also reads its attempts from the server, narrowed to its own task
  (`loadTaskJobs`), instead of sieving the tenant-wide job list — which is
  what made a task's history depend on which jobs the list happened to hold.

- **`ListReviews` was unpaginated.** It returned Gitea's first page and
  treated it as the whole verdict history. The gate reduces reviews to each
  reviewer's verdict on the *current* head, and the current head's verdicts
  are the newest — the far end of the listing — so a long-running pull request
  silently lost exactly the reviews that decide the merge: the approval that
  would clear the gate went missing and the change waited on a verdict already
  given. It now pages until a short page, and a forge that never sends one is
  reported as a fault rather than returned as a prefix.

- **A draft pull request could clear the merge gate.** `EvaluateReviewGate`
  had no notion of a draft, so a fully approved, green draft was reported
  mergeable — an approval overruling the one person who had said the work was
  unfinished. It is now refused with `GateBlockedPullRequestDraft`, decided
  before any verdict is read so the answer cannot depend on who reviewed
  first, and reported as pending rather than as a refusal because marking a
  pull request ready is what ordinarily happens next.

- **`sdlc.webhook.public_url` now refuses a query string, a fragment and
  userinfo.** The webhook route is appended to that value textually, so
  `https://factory.example.com?x=1` — which parses, carries a scheme and
  carries a host, and passed every check — produced
  `https://factory.example.com?x=1/api/v1/sdlc/webhook/<project>`: a delivery
  URL whose path is `/` with the route buried in a query string. A fragment
  swallowed the route the same way, and userinfo put a credential in a URL the
  forge stores and displays.

  None of it failed loudly, which is what made it worth fixing before a fleet
  rollout rather than after: the hook was provisioned, `EnsureWebhook` read it
  back and compared the same malformed string and agreed, and conformance
  reported the repository healthy while every delivery missed the endpoint —
  on every repository at once, since the origin is a property of the node. The
  refusal is now at load and again in `NewOnboarder`, so an embedder that never
  went through the loader gets the same answer.

  A **path is still allowed**, for a node mounted behind a reverse proxy:
  `https://factory.example.com/quicbaas` appends correctly. The rule is stated
  once per side — `config.ValidateSDLCWebhookPublicURL` and
  `sdlc.NormalizeWebhookPublicURL`, because `pkg/config` cannot import
  `pkg/sdlc` — and a drift test walks one table through both, since the looser
  side silently winning is exactly the failure mode above.

- **A verdict that applies no label is no longer re-reached on every sweep.**
  Candidate selection read only labels, and two of the three verdicts apply
  none — not-actionable and duplicate comment and leave the issue alone by
  design. The next periodic pass therefore saw a bare open issue, spent a model
  turn on it and posted the same verdict again, every sweep, for ever, on every
  repository in the fleet. That is the exact pathology the runner exists to
  remove: six issues once described one stale README with nothing detecting the
  duplication.

  The record of a verdict is triage's own tagged comment, so the rule is now
  **who spoke last**: nobody → judged, triage → left alone, anybody else →
  judged again. It is deliberately not a comparison against the issue's
  `Updated` timestamp, because needs-info writes a comment and then a label and
  so advances `Updated` past its own question — a timestamp rule reads triage's
  second write as the reporter's answer. The thread is now read once per issue
  and shared with the prompt, which is also one fewer forge call per issue.

- **The repository the charter promises is now actually cloned.** The charter
  tells the agent it has "a read-only checkout of the project's repository at
  its default branch", and the first question it is asked to answer is whether
  the change is already on that branch. Nothing made that checkout: the daemon
  does not, and the spawn clears the image's entrypoint, so the agent received
  an empty directory and every already-done and duplicate judgement was made
  from issue text alone. The runner now drives the clone inside the container
  through the same seam the delivery and review runners use, with the git
  output on the job as evidence.

- **An unsandboxed triage session is refused.** Anybody who can open an issue
  writes the body triage is about to read, so a spawn that returns no container
  id is refused before the first prompt rather than reading untrusted text on
  the daemon. The reviewer already made this refusal about a candidate change.

- **The session is closed with a live context.** Every unplanned exit —
  shutdown, supersession, stall abort — reaches the deferred teardown with the
  context already cancelled, and the close inherited it: the request failed at
  once and left the agent session and its container running with nothing left
  holding the id. It now uses `context.WithoutCancel`, as the delivery and
  review teardowns do. The package's agent double now honours the context on
  close, so the difference is observable in a test instead of silently fine.

- **A per-issue forge read failure is recorded rather than swallowed.** An
  issue whose discussion could not be listed is dropped from the sweep, which
  is right, but it was dropped silently — a project whose forge refuses
  listings looked triaged and was not. It now reaches the audit trail and the
  job's event stream as `sdlc:triage_failed`, naming the issue.

- **The triage session is published on job snapshots.** `executing` is declared
  `SessionBacked`, but the runner held the session only privately, so the stall
  detector saw a session-backed state with nothing addressable in it and would
  abort a healthy container instead of addressing it.

- **A spawned agent's per-session certificate was minted but never enrolled, so
  it carried no permissions.** `AgentMCPPresetResolver.Resolve` already minted a
  fresh ephemeral mTLS keypair per spawned session (`CN=agent-<sessionID>`,
  `O=<tenant>`, `OU=agents`, one-day validity) and delivered cert/key/CA to the
  agent by environment variable. Nothing enrolled it. go-qrdb resolves an mTLS
  principal's roles by looking the certificate's Subject CommonName up in the
  user store (`pkg/auth/middleware` `finalizeIdentity`) and proceeds "with base
  identity (no enrichment)" — **empty roles** — when the lookup misses; the MCP
  surface is default-deny. So every spawned agent completed its handshake and was
  then refused every tool except the five public ones. The resolver's own doc
  comment claimed `pkg/api/mcp/authz_agent_cert.go` recognised the certificate;
  that file never existed.

  Resolve now enrolls the certificate as a **session-scoped qrdb principal** and
  the cleanup the ACP backend fires on session Close **revokes** it. The
  enrollment reuses the mechanism registration already proved for agent daemons
  (`IdentityStore.EnrollAgentCertIdentity`, go-quicbaas#663) rather than adding a
  second one: that function was generalised over the role it converges, and
  `EnrollAgentSessionIdentity` / `RevokeAgentSessionIdentity` are the session half
  of the same seam. Neither the role nor the grant is caller-supplied — a
  session's authority is a property of the build, not of whoever spawned it.

  The principal holds `iam.AgentSessionGrant()`: `orchestrator:inference`,
  `kv:get`, `kv:put`, `kv:list` — the floor `orchestration.AgentMCPScopes()` had
  only declared, now load-bearing and pinned against it. It holds nothing else,
  and the absences are asserted rather than assumed: no `kv:delete`, no secrets,
  KMS, IAM, barrier, seal, ceremony, cluster or tenant verb, and no orchestrator
  control-plane verb beyond inference. A session's role is disjoint from the
  daemon's, so neither enrollment is a route to the other's authority.

  Revocation **deletes** the record rather than disabling it. qrdb never consults
  the certificate binding on this path, so the record's absence is what actually
  revokes; a disabled record would also deny but would linger one-per-session for
  the life of the tenant, and re-enrollment refuses to converge an out-of-service
  record, which would turn a CommonName collision into an unspawnable session.
  It is idempotent, and it refuses to delete anything that is not one of this
  build's session principals — without that guard a session whose CN collided
  with a human account or an agent daemon would delete that account on close.

- **An agent certificate carried no tenant binding, so even an enrolled principal
  would have been unreachable.** go-qrdb derives an mTLS identity's tenant from
  the certificate's tenant-scoped SPIFFE SAN and falls back to the first Subject
  OU when there is none. Every agent certificate carries `OU=agents`, so a
  certificate issued without the SAN authenticates into a phantom tenant
  literally named "agents" — where no enrollment in the real tenant can ever be
  found. `XKMSAgentCertIssuer` never stamped the SAN.

  `AgentCertificateRequest` now carries `SPIFFETrustDomain`, and the issuer
  forwards it to the CA, which owns the single synthesis site. The session
  resolver requires it (`ErrMCPPresetResolverNoTrustDomain`) and enrolls into the
  tenant it reads back **off the minted certificate**, refusing to proceed unless
  that is the tenant the spawn named. There is deliberately no synthesized
  default: first boot already refuses to issue the admin certificate without
  `iam.spiffe_trust_domain` (`ErrNoSPIFFETrustDomain`) for the stated reason that
  a default would bake a fake pinned security identifier into every certificate.
  A deployment without one now gets no MCP preset and a log line saying why,
  instead of a credential that authenticates and holds nothing.

- **`Security().DynamicSecrets()` was nil in every deployment, and now is not.**
  `pkg/service` declared `dynamicSecretsService`, `DynamicSecrets()` returned it,
  and nothing ever assigned it — `NewDynamicSecretsHandler` and
  `lease.NewManager` had no non-test callers at all, so all eight verbs reported
  the capability as unsupported on all five transports. `Server.startDynamicSecrets`
  now composes it and attaches it to the facade, after the service container and
  before orchestration.

  The blocker was storage, and it was the wrong storage. `pkg/lease` and the
  dynamic-secrets handler depended on `pkg/storage.Storage` — a LOCAL engine
  interface (batches, snapshots, bidirectional iterators) that a BaaS-mode server
  never instantiates, which is what the old "no local pebble storage" comment in
  `lifecycle.go` was recording. Both now consume `interfaces.KVStore`, the one
  contract every durable quicbaas component already persists through, satisfied
  in production by the embedded qrdb node: a lease is durable, replicated,
  barrier-encrypted at rest and tenant-routed, and revocation survives a restart.
  A 250-line hand-written `storage.Storage` mock and three more fault doubles are
  deleted in favour of `kvstore.NewMemory()` plus one fault injector.

- **`RevokeLease` now reaches the thing that was leased.** It marked the lease
  and stopped: the database user, cloud role or whatever else the generator had
  created stayed live and usable forever, and
  `credentials.CredentialGenerator.Revoke` — the SPI verb that exists precisely
  to undo a `Generate` — had NO caller anywhere in the product. A lease whose
  revocation does not reach the thing it leases is not a control.

  The generator is asked to destroy the credential FIRST, and the lease is marked
  only after it succeeds. The order is what makes a failure repairable: a revoked
  lease is terminal and nothing revisits it, so marking it first and then failing
  to drop the login would leave live material behind a record saying it is gone.
  Now a generator failure leaves the lease ACTIVE, the caller sees the refusal,
  and the retry converges. The teardown is driven off the lease's own metadata
  (`credential_id`, `generator`), so the lease stays the single handle a caller
  needs and no second index is introduced. A lease with no credential metadata (a
  delivery grant), a record already gone, and a generator whose plugin has been
  dropped are all tolerated; the generator refusing is not.

- **A revoked lease is now a tombstone rather than a deletion, so
  `LeaseStateRevoked` is reachable in production.** Revocation deleted the
  record, which made a revoked lease indistinguishable from one that never
  existed and left nothing to audit. `RevokeLease` marks `RevokedAt` and
  persists; the new `Manager.Validate` refuses with `LeaseRevokedError`,
  `LeaseExpiredError` or `LeaseNotFoundError` as the case is. Expiry is answered
  from the record's own `ExpiresAt`, never from the sweep — a lease that lapsed a
  millisecond ago is refused before any pass has visited it. `ReapExpired`
  converts lapsed leases into tombstones and purges tombstones past
  `TombstoneRetention` (24h), and is exported and synchronous so the sweep is
  testable as a function rather than as a race against a ticker.

  `StartExpirationLoop` also now honours `ManagerConfig.ExpirationCheckInterval`,
  which the loop had been ignoring in favour of the package default.

- **Ten autonomous projects each permitted three concurrent jobs ran thirty of
  them on a fleet with eight worker slots.** Concurrency was bounded per project
  only — `Project.Quotas.MaxConcurrency`, checked independently by the
  task-source poller and the task dispatcher, neither of which knew anything
  outside its own project. Observed on the burn-in fleet, 2026-09-12. Admission
  is now decided in ONE place (`pkg/orchestration/admission.go`) from three
  inputs: the project's own quota (unchanged, and still a hard ceiling), the
  **fleet's worker capacity**, and the **provider pool's usage headroom**. Both
  sweeps consult one plan per sweep instead of each doing its own arithmetic.

  The fleet's capacity is measured from the fleet: every daemon reports
  `max_concurrent_jobs` on its heartbeat and the capacity is the sum over the
  daemons alive at that instant, so it shrinks when a host is drained and grows
  when one is added with nothing to keep in step by hand. An operator may also
  declare a ceiling below what the hardware could serve
  (`orchestration.fleet.max_concurrent_jobs`); when both answer, the tighter one
  binds. **An unmeasured value is not zero**: a fleet nobody could measure — an
  empty registry, or one daemon short of a report — leaves the axis out entirely
  rather than reading as "no slots", because that reading refuses every job in
  the deployment while wearing the costume of a safety bound.

  The provider axis is **subscription usage, never a price.** No turn has a cost
  and `ConsumptionEntry.CostMicros` has no production writer, so a money axis
  summing zeroes would admit forever while looking like a cap. What admission
  reads are the two authorities the spawn path already consults — the account's
  `Selectable` lifecycle/cooldown state and the quota authority's sliding token
  window — asked one step earlier. A project whose whole pool is spent is
  **deferred** with a `RetryAt` rather than spawning an agent whose first turn
  the provider will refuse.

  The fleet's free slots are divided by **max-min fairness with a least-served
  residual**, because a fleet-wide cap handed out first-come would let one busy
  project hold every slot indefinitely — strictly worse than the per-project
  behaviour it replaces. The guarantee: shares never sum above the free slots and
  never exceed a project's own unused quota; a project asking for no more than an
  equal share gets everything it asked for; and every asking project is served
  within ⌈P/F⌉ sweeps of P projects sharing F free slots.

  Both lease decorators now exist, mirroring each other at the one point every
  job passes through: `projectCapacityJobLeaseStore` refuses over a project's
  quota, `fleetCapacityJobLeaseStore` over the fleet's capacity, with a typed
  `FleetCapacityExceededError` naming the source — because a project refusal and
  a fleet refusal send an operator to different numbers.

- **An issue was eligible on one test, and the cheapest failures were discovered
  with tokens.** `IssueSource.Poll` asked only whether an issue was open and
  carried the trigger label. So an issue could be adopted while a live session
  already owned it, an issue with no acceptance criteria was handed to an agent
  that had to guess what "done" meant, and an issue blocked on another
  repository's work had nothing to attach that fact to. Readiness is now four
  predicates evaluated cheapest-first (`pkg/sdlc/readiness.go`): open and
  triggered, acceptance criteria present (opt-in), not already owned by a live
  session anywhere in the fleet, and declared dependencies satisfied.

  An issue declares its dependencies in its own text, in the body or a comment:
  `Blocked by: owner/repo#123` and `Requires release: owner/repo@v0.9.5-alpha`.
  Two directives, because **merged is not released**: a fix can be merged and its
  issue closed while every consumer that pins a version still resolves the old
  code, since module versions resolve from tags. The release dependency is
  checked by asking the forge whether the tag exists — exactly the consumer's own
  question — through the new `ForgeBackend.GetTag` and a new
  `UnblockReleaseTag` condition kind.

  A blocked issue **parks and resumes** rather than holding a session, because an
  upstream wait is unbounded. It is adopted as a Task created already blocked in
  ONE write (`TaskSourceSpec.Park` → `CreateTaskRequest.Park`) — create-then-block
  leaves a window exactly long enough for a sweep to start the job the park exists
  to prevent — and it resumes through the machinery that already existed: a typed
  `UnblockCondition` re-examined by `UnblockSweeper` on every pass. It holds no
  session, no container and no lease while it waits, and the issue says why.

  The dependency walk carries three bounds. A **cycle** (A blocks B blocks A) is
  detected and the issue **refused** for a person to fix, because an undetected
  cycle is an infinite spawn loop — the most expensive failure available here. A
  **depth bound** (default 8) is refused rather than truncated, since a silently
  truncated walk reports "satisfied" for a chain it never finished reading. A
  **node bound** stops one malformed graph spending a sweep's whole budget.

- **`feature/software-factory` did not compile.** `triage_runner.go` (#879)
  constructs a `cloner` with `exec:` and `taskID:` set in the composite literal,
  and #914 moved both fields into an embedded `gitSteps` — which Go forbids
  setting through promotion. Each change was green on its own branch and the
  break appeared only in the merge. Fixed here because this branch's merge is
  where it surfaced.

- **A workspace fault cost a whole agent session and was then charged to the
  work.** Measured on the burn-in node, 2026-09-11: go-truststrap#24 asked a
  worker to adopt a file from a repository nobody had declared, so it read the
  issue, the repository, its `Makefile` and the one context repository that was
  there, ran five filesystem probes to establish that the file was absent, and
  escalated. Its behaviour was correct. Two things around it were not.

  **The workspace is now proved before anything is prompted**
  (`pkg/sdlc/preflight.go`). After the clone and before the first turn, the
  runner probes — inside the container, in Go, at zero token cost — that the
  project checkout and every declared context repository is a git repository,
  is the repository the workspace spec named, and holds a commit; and that the
  project checkout is on the planned branch. A refusal **names the repository**
  an operator has to fix, every probe it ran is recorded on the job under
  `sdlc:workspace_preflight`, and it writes nothing itself. It catches three
  faults the clone's own idempotence cannot: an empty checkout (the fault the
  attempt *before* the escalation died on), a directory a dead predecessor left
  holding a different repository, and a clone killed part-way. The reviewer's
  checkout is proved the same way, so no verdict is ever stated about a tree
  nobody intended.

  **An operator fault is no longer charged as a failure of the work.**
  `BlockReason.FaultClass` carries the runner's own attribution, in two classes
  the engine owns: `workspace_unfit` (no workspace path, a mount point the
  daemon could not make, a pre-flight refusal, or any failed git command of the
  checkout — all of which happen before a token is spent) and
  `worker_environment` (the worker declared `SDLC-STOP: environment`, declared a
  stop code this binary does not know, or answered with no text on every turn).
  A park carrying one is refunded (`Task.EnvironmentFaults++`), names its cause
  on the issue, and releases its task source so a re-label readmits it after the
  repair. The log line that used to say `charged as a failure of the work` on
  the line *after* classifying the same job as an operator's to repair now says
  which of the two it was.

  **A genuine failure is still charged**, and that direction is tested hardest:
  `OperatorFaultClass` recognises exactly those two classes, `JobRun.Park` drops
  any other while keeping the park, and a park about the work's own content — a
  question, an owner's decision, a spent review budget, a worker that reported
  work it did not do — spends its attempt exactly as before. Refunding a broken
  change would retry it for ever.

- **The embedded agent and every per-session agent MCP certificate could not be
  issued at all.** `service.XKMSAgentCertIssuer` called
  `TrustedCA.IssueCertificate` and then required
  `IssuedCertificate.PrivateKeyPEM`, a field no go-xkms backend has ever
  populated. Against a real CA it failed on every invocation with *"ca did not
  return exportable private key"* — silently, because its only callers log a
  warning and continue. The embedded agent therefore ran without an mTLS
  identity, and `AgentMCPPresetResolver` could mint no session credential, which
  is the path go-quicbaas#911 built agent session identity on.

  `service.SDKAgentCertIssuer` — the transport-agnostic sibling on the same
  interface — carried the identical defect and is fixed the same way. It had no
  non-test caller, so nothing was broken in the field, but it was a trap: the
  next caller to reach for it would have got "ca did not return exportable
  private key" from every transport, and its certificate could not have carried
  the `OU` the agent register handler requires, because
  `IssueCertificateRequest` has no field for one. It now generates at the point
  of custody and calls `CAService.SignCSR`, so all three agent issuers take the
  same path.

  Nothing caught it because the tests covering that code asserted against a stub
  CA that returned a private key it had invented — the exact failure mode
  go-xkms's `pkg/acme/challenges/enroll-01/ca_compliance.go` records from a
  shipped bug. The issuer now generates at the point of custody and signs a CSR,
  and the tests assert against a real go-xkms CA on the issued certificate:
  it verifies against the bundle shipped with it for `clientAuth`, the returned
  key is the certificate's, go-qrdb derives the intended tenant from its SPIFFE
  SAN, and two sessions never share a key.

- **A worker spent fourteen minutes and a whole attempt producing prose, because
  it was not permitted to run a command.** Measured on the burn-in node,
  2026-09-13: session `570cff37-42e7-442d-b079-39d0f4623b50` ended
  `tool_uses=0 blocks=text:6` — six blocks of text, not one tool call, the tree
  untouched. The container was not locked down at the Docker level
  (`ReadonlyRootfs=false`, no dropped capabilities); the binding constraint was
  the **tool grant**. Every Claude Code spawn carried
  `--permission-mode acceptEdits`, which grants the file-editing tools and
  withholds Bash, so a containerized worker could edit files and run nothing: no
  build, no test, no `git diff` — and in a non-interactive `--print` session
  there is nobody to approve the command it would have had to ask for.

  **A sandboxed spawn now takes full control of its container.**
  `WorkerSpawnArgs(backend, sandboxed)` returns
  `--dangerously-skip-permissions` for a request whose own `SandboxMode` is
  `Required`, and the rationed host grant for everything else — including a mode
  policy has not resolved yet, because the narrower grant is the safe reading of
  an answer that is not known. The operator's `ExecutionGuard` allowlist remains
  the authority for what runs on the daemon host. A role that must stay narrow
  states its own `--permission-mode` and keeps it, which is the opt-out **triage**
  takes: it reads a repository at its default branch and writes nothing.

  **The image gives that uid passwordless `sudo`** (`ALL ALL=(ALL:ALL) NOPASSWD:
  ALL`), so a task whose toolchain the image does not carry is one `sudo apk add`
  away. `sudo` rather than `USER root`, for two measured reasons: Claude Code
  refuses `--dangerously-skip-permissions` at uid 0 (*"cannot be used with
  root/sudo privileges for security reasons"*), so a root container takes back the
  grant this change exists to give; and anything root writes through a bind mount
  is root-owned on the host, which the daemon can then neither clean up nor
  re-clone into. The ephemeral workspace tier moves the checkout to a tmpfs, and
  the two remaining bind mounts — the workspace spec staging directory and the
  signing agent's socket — are read-only, so no bind mount can receive an agent's
  write except the persistent-tier workspace, which stays daemon-owned.

  **The `getpwuid` trap is proved rather than documented.** `git` invokes
  `ssh-keygen` for every `gpg.format=ssh` signature, `ssh-keygen` calls
  `getpwuid`, and without an `/etc/passwd` entry for the running uid it exits
  `"No user exists for uid"` — so every signed commit fails, after the work is
  done and before it is pushed. The image build now makes a real signed commit as
  the uid the spawn runs as and verifies it back, and `make test-worker-image`
  asserts the same plus `sudo -n apk add`, an arbitrary privileged command, and
  that a bind-mounted write stays owned by the spawning uid.

- **A reviewer was spawned before any test had run.** `DispatchReview` fired on
  `pull_request` opened and synchronized — the two deliveries that arrive before
  CI starts — and **discarded** `EventCheckRunUpdated`, the one that says the
  pipeline finished. This fleet's pipeline takes about fifty minutes, so a review
  was spent on a tree CI might still reject, and the reviewer was invited to run
  the suite itself to find out.

  A review now starts only once the head's required checks are **green**, decided
  by `ChecksGreenForReview` — which *is* the merge gate's own `evaluateChecks`, so
  "green enough to review" and "green enough to merge" cannot drift apart. It is
  event-driven rather than a wait: nothing is held open across the fifty minutes,
  each delivery asks again, and a red head simply gets no review until the
  re-run's green delivery arrives — so a red-then-green head produces exactly one
  review. A project that does not set `RequireGreenChecks` is dispatched exactly
  as before and reads nothing from the forge to establish it — and a pipeline
  delivery is nothing to such a project, because the check-run delivery exists
  for the gate.

- **The reviewer was not told CI had already passed, so it re-ran it.** The
  reviewer charter now states plainly that build, lint, unit, integration, race
  and security have already run against this exact commit and passed, and that
  the reviewer must not run the build, the tests, the linters or the scanners,
  install a toolchain, or execute the change — its job is the diff: design,
  correctness, security, and whether the change matches the issue it claims to
  close. Both sentences are declared **markers** on the prompt specification, so
  an edited charter that drops either is refused at registration, the same way
  the worker charter cannot stop naming a stop code.

- **Triage could not authenticate its clone, so the capability had never once
  run.** Observed on the burn-in node, 2026-09-13: five of seven triage sweeps
  spawned a container, ran `git clone ssh://git@…/go-truststrap.git`, collected
  `Permission denied (publickey)` and concluded — one wasted job every fifteen
  minutes, on every project with triage enabled, since #879 merged.

  The cause was two runners obtaining forge credentials through different
  seams. The delivery runner mounts an ssh agent socket because it needs one to
  **sign**, and ssh authentication for its clone came along as a side effect.
  Triage and the reviewer sign nothing, so they were deliberately handed no
  socket — and an ssh remote is authenticated by nothing else. Each runner was
  internally consistent; the defect existed only in the difference between them,
  which is why no test could see it.

  **There is now exactly one way a container reaches the forge**
  (`pkg/sdlc/workspace.go`). A runner states what it needs — the project, the
  binding's forge, the branch, and whether its container also signs commits —
  and the seam resolves the token, starts the agent, checks the credentials
  against the spec and puts every mount and path on the spawn request. The
  delivery runner, the reviewer and triage all call it, and a test asserts that
  every call which acquires or mounts a forge credential appears in that one
  file.

  **The two keys a project's git identity holds are now stated separately.**
  `ProjectGit.AccessKey` has always known that an ssh remote is authenticated
  with an access key that may differ from the commit signing key; the agent did
  not, and served both or neither. `sdlc.SigningScope` names the difference:
  `SigningScopeDelivery` serves both (a worker commits, signs and pushes),
  `SigningScopeCheckout` serves the **access key alone**, so a reader can clone
  and can produce no commit signature. A reader's agent is then stopped the
  moment its checkout is made — before the model is prompted at all — so the
  socket its container holds for the rest of its life answers nothing. An
  https-only reader is handed no agent whatsoever, as before. A project that
  wants its readers to hold no signing key even for that window configures a
  distinct `git.ssh_key`.

  **A credential the spawn does not hold is refused before the container**
  (`orchestration.RequireCheckoutCredentials`). The transport decides the
  credential and the spec names the transport, so "this spawn could not have
  cloned" is decidable on the daemon. The refusal names the repository, the
  remote and what was missing. This is the #914 pre-flight applied one step
  earlier: a triage job should not reach `git clone` to learn it has no key.
  It is `ErrWorkspaceUnfit`, so a delivery attempt **parks for an operator**
  attributed to the factory rather than spending the task's whole attempt budget
  on a configuration that would refuse identically every time.

- **Triage now proves its checkout before it spends a turn**, with the same
  pre-flight the delivery runner and the reviewer run (#914). It had none: a
  mount a dead predecessor left holding a different repository is adopted by the
  clone's own idempotence, and triage would have judged the whole issue queue
  against it.

- **The reviewer had the same credential gap** and is fixed by the same change.
  It had not surfaced on the node only because no in-daemon review had yet
  cloned an ssh remote.

- **Review dispatch was webhook-only, so a project whose delivery was broken
  never reviewed anything.** `DispatchReview` had exactly one non-test caller —
  the webhook ingestor — while its own comment promised "the poller remains the
  floor". There was no floor: the task-source poller adopts *issues*, and
  nothing swept pull requests. A node whose hook was missing, misconfigured or
  never provisioned therefore reviewed nothing, silently, and **repairing the
  hook did not recover the backlog**: the pipeline event for an already-green
  head fired in the past, a newly provisioned hook receives no replay, and no
  operator verb could ask for a review, so the only way to advance an
  accumulated queue was to force CI to run again on each pull request purely to
  manufacture a fresh event. Measured on the burn-in node (2026-09-13):
  `jeremyhahn/go-truststrap` had zero webhooks, and pull requests #64 and #65
  sat with all six checks green and `mergeable: true`, permanently unmergeable
  because branch protection requires `quicbaas/review`.

- **A daemon's non-primary backends were unreachable: the request was silently
  served by its primary.** Measured on the burn-in node, 2026-09-13. The fleet
  daemon registers with `backend: claude` and serves `["claude","codex",
  "opencode"]`; a review job with a `codex` reviewer bound spawned
  `session … backend=codex`, then logged `remote_acp_backend: Prompt
  backend=claude` and ran claude, which failed with
  `terminal_reason=api_error`. The session record said codex throughout and
  nothing compared the two.

  Two facts combined. `remoteBackendPool.backendFor` cached ONE backend per
  daemon, keyed on `reg.Host` — the axis that actually varies, the requested
  backend, was not in the key — and `RemoteACPBackend` then stamped
  `registration.Backend`, the daemon's PRIMARY, on every RPC it made. So
  resolution correctly found a daemon that serves codex and handed back the
  instance that asks for claude.

  **A `RemoteACPBackend` now serves exactly one backend name**, given at
  construction as `RemoteACPBackendDeps.Backend` and read from one field by
  Spawn, Prompt, Infer and ListModels — and by the `Session` Spawn returns, so
  "the session's recorded backend equals the backend named on its RPCs" holds by
  construction rather than by a check. The name is bound at construction rather
  than passed per call because `AgentBackend`'s own requests do not carry one:
  `SpawnRequest` and `PromptRequest` have no backend field and `Close` / `Status`
  send none on the wire, so a per-call name would have had to widen three
  request types and the interface, and would have left an empty value to fall
  back from — which is the defect. The resolver's pool caches per `(daemon host,
  requested backend)` accordingly; invalidation stays per HOST, so a daemon
  replaced at the same address drops every backend cached for it.

  **A spawn for a backend the selected registration does not serve is now
  refused**, with the resolver's own `NoMatchingAgentError` (constraint
  `backend`) rather than a new error class, stashed on the request so the API
  answers `no_matching_agent` instead of falling through to an in-process
  backend. The old code could not express the refusal: it never compared the
  requested backend against the registration.

  **`Infer` is the one request that carries its own backend name**, so it is the
  one place the invariant is checked rather than only stated: a request naming a
  backend other than the instance's is refused with
  `RemoteBackendMismatchError` before any RPC runs.

  This is a correctness property, not a label. `ReviewPolicy.
  RequireIndependentReviewer` refuses an approval from the model family that
  wrote the code, and it checks the CONFIGURED reviewer — so the check passed on
  codex/openai, claude ran, and a gate whose entire purpose is independence was
  satisfiable in configuration while violated in fact. On this node it failed
  loudly only because claude returned an API error; a successful turn would have
  been recorded as an independent openai review of Anthropic-written code.

- **`verify-api-shapes` had never compared anything.** It defaulted its two
  go-qrdb inputs to an absolute NFS path on one developer's machine and, when
  that path was absent, printed "missing source files; skipping" and exited
  **0** — which is
  every host that is not that one lab machine, including CI. go-qrdb's SDK is
  a module this repository requires, so the gate now resolves it with
  `go list -m -f '{{.Dir}}'` and there is nothing left to default. On its first
  real run it found three canonical Go types with no TypeScript counterpart;
  the product decision for each is go-quicbaas#946, and the three names sit on
  the gate's documented exemption list with that issue as their reason, so the
  drift is tracked rather than silenced. Deleting them is part of closing #946.

- **`verify-cli-flags` passed when it could not build its reference.** Both
  `go build`s discarded their errors, and a binary that would not compile
  yielded an empty flag set and a "skipping" exit 0 — so a compile error in the
  canonical CLI read as agreement. Both binaries are required, and a build
  failure is a typed error carrying the compiler's own output.

- **A gate could not tell "a violation" from "could not run".** All three
  outcomes were exit 0 or exit 1 with the reason in prose. Every converted gate
  reports 0 clean, 1 a finding, 2 the gate could not run, and a missing
  required input is a typed error naming the input and what it was needed for.

- **Rule 2 of the naming gate reads its candidates after the walk, not inside
  it.** Reading a path a `WalkDir` callback was handed is a symlink TOCTOU
  (gosec G122): the entry the walk classified and the file the read opens need
  not be the same thing. `golangci-lint` excludes G122 and `make gosec` does
  not, so the shape passed one gate and failed the other. Collecting and then
  reading is also what `scripts/internal/dockerinv` does, so the tree has one
  answer to this rather than two.

- **`verifycleandocker` no longer indexes an inventory it does not have.**
  Deriving the behaviour cases' tags from a repository whose inventory failed
  left the tag list empty and the gate indexed it anyway. Found by the test
  written for the failing path.

- **The repository is publicly releasable again, and a gate keeps it that way.**
  Everything tracked here is published — a module zip, a release tarball, two
  container images, and a UI built from this tree and embedded in the binary —
  and an audit (go-quicbaas#944) found a pile of accidental commits plus lab
  values scattered through help text, godoc and documentation. None of it was
  load-bearing and nothing prevented any of it.

  Seven artefacts were deleted and added to `.gitignore`: a **symlink at the repo
  root pointing at `/mnt/<lab-host>/go-quicbaas/`** — dangling in every clone,
  every release tarball and the Docker build context — a stale
  `SESSION_RESUME.md` full of absolute paths, a per-machine Claude permission
  allowlist, two FUSE orphans from the lab's NFS mount, and opencode's SQLite
  WAL/SHM pair.

  Lab values were removed from the files a public reader actually reads: the
  seven forge issue links in `docs/barrier/cli.md` now point at
  `github.com/jeremyhahn/...`; `.github/workflows/release.yml` resolves its
  registry as `${{ vars.REGISTRY || 'ghcr.io' }}`, so the private forge sets a
  repository variable and no forge address is written down in the tree (the old
  ternary published it four times and pointed every non-github fork at an
  unreachable host); the shipped UI's commit-author placeholder is `agent`
  instead of the owner's private Gitea principal, with **both** tracked bundles
  rebuilt so the embedded UI stops carrying it; `--help` text and exported godoc
  across `cmd/quicbaas` and `pkg/fleet.Config.ServerAddr` name
  `quicbaas.example.com:8443` and `agent-01` rather than fleet hosts; and the
  copy-pasteable endpoints in `docs/embeddings/npu.md` name `npu-host.internal`.
  Benchmark prose naming the machine a measurement was taken on is provenance and
  stays, waived in place.

  The captured runner logs in `pkg/cifault/testdata` and the `pkg/sdlc` log
  fixtures published the private registry on 13 lines. Those logs are the right
  way to build a log classifier, so the host was neutralised rather than the
  fixtures discarded: `pkg/cifault/classify.go` keys on generic signatures
  (`failed to pull image`, `http response to https client`), so every assertion
  still holds.

- **The ollama endpoint was hardcoded to loopback**, which is correct only for a
  daemon running on the GPU host itself; every other node in a fleet had no way
  to reach a remotely served model. It is now `--ollama-url` / `ollama_base_url`,
  defaulting to the previous value.

- **A bound project's reviewer could not be configured, seen, or kept.**
  `ProjectBinding.Reviewer` and `.Discovery` existed in the domain type and in
  the REST body but had no representation in `sdlc.proto` or the Go SDK type, so
  only a hand-written REST call could set a reviewer; `quicbaas sdlc binding`
  reported none whatever was stored; and because a bind REPLACES the whole
  record, binding through gRPC, MCP or the CLI silently erased the reviewer a
  project already had. A project with no reviewer is skipped by both dispatch
  paths — `TriggerReview` and `ReviewSweeper.sweepBinding` each return
  `(false, nil)` on `!Reviewer.Configured()` — with nothing written to a log, a
  task or the forge, so the only symptom was finished, green pull requests
  sitting unreviewed. Both fields now cross every transport, and the binding
  table names an unconfigured reviewer in words.
- **A reviewer's forge token is now resolved at bind time.** It was checked only
  when a verdict was published — after the pull request was green, a review job
  had started and a model run had been spent reading the change, with the
  attempt charged to the work. The forge token was always checked at bind; the
  reviewer token was missed.

- **A forge issue no longer claims live work for a task that stopped days ago.**
  go-quicbaas#788's conclusion seam made every *new* ending reach the forge, and
  left two holes behind it. A conclusion whose forge write failed answers
  `SurfacingUndeliveredError` and is never revisited — correctly, because the
  task is already durable, so nothing tries again. A conclusion that predates
  the seam was never posted at all. There was also no liveness check from the
  forge's side: a node that died between concluding a task and posting its
  outcome left the label stuck with nobody watching. Measured on the burn-in
  node as seven `go-truststrap` issues (#25, #26, #52, #53, #54, #55, #56)
  carrying `factory:in-progress` for terminal tasks, cleared by hand.

  `pkg/sdlc/label_reconcile.go` adds a reconciliation sweep that runs at boot
  and on a ticker. It asks the forge which issues carry a *claiming* label —
  the binding's `in_progress` and `in_review`, the only two that assert the
  factory is working right now — and settles each against the engine's own task
  record: a terminal task gets the outcome it never got and the label moves, an
  issue whose task record is gone gets `abandoned`, and a task the engine is
  still running whose issue carries no lifecycle label has its `in_progress`
  label re-applied without any outcome being announced, because nothing ended.

  The comment is `renderOutcome` and the post is `Hooks.TaskConcluded` — the
  whole of #788's path, reached from a sweep rather than from the engine — so a
  reconciled ending is byte-for-byte the ending the engine would have written.
  Before posting, the issue's discussion is searched for this task's, this
  attempt's, this outcome's marker, the same identity `runnerRun.parkPosted`
  checks, so a sweep against a forge whose write failed once does not leave a
  comment per pass.

  **That marker check is idempotence within one node.** The sweep runs on every
  SDLC-enabled server, so two nodes can both find the marker absent and both
  post. The cost is a duplicate comment, not a wrong one: both render the same
  ending, the label lands in the same place, and once either exists no later
  sweep on any node posts again. Closing it needs a durable one-writer
  reservation with an explicit TTL — without the lease, a node dying between
  reserving and posting would strand the outcome unannounced for ever, which is
  worse than the duplicate — so it is specified separately in go-quicbaas#840
  and is not reachable on a single-node deployment.

  Only the claiming labels are listed. An issue resting on `escalated` or
  `merged` with no task is the documented correct end state of a task that spent
  its budget and released its source reservation; listing the terminal labels
  too would have the sweep post `abandoned` over every issue the factory ever
  finished with.

  A forge refusal is a typed, logged, per-issue `deferred` finding that leaves
  the issue untouched and is retried on the next sweep; a project that cannot be
  swept defers as one finding and the pass continues. Only a tenant enumeration
  that fails ends a pass, as `LabelReconcileUnsweptError`. Forge calls are paced
  by a lock-free interval pacer so the first pass over a wholly drifted project
  cannot earn the node a rate-limit ban.

  A failed task whose attempt budget is *not* spent is reported `undecidable`
  rather than announced: `applyConclusion` fails a task for one reason only, so
  such a task was retired by some other hand and "this task has spent its
  attempt budget" would be a false statement on somebody's issue.

  **The sweep never writes on the strength of its opening snapshot.** It lists the
  tasks and then lists the forge, and spends a paced forge round trip on every
  issue before the one it is settling, so an ordinary adoption — the poller
  persists a task, the run it dispatches labels the issue in progress — can land
  in between. Announcing an ending on that live run and moving its issue to a
  terminal label would be strictly worse than the stale label the sweep exists to
  correct. The record is therefore read **again** before BOTH answers that write
  — the terminal task's outcome as well as the orphan's `abandoned` — after the
  claim that provoked the question and before anything is written. The terminal
  half matters because a spent task releases its source reservation, so
  re-labelling the issue adopts a fresh task while the spent one stays on the
  record, and a pass holding only the spent one would post its ending over a live
  run; the re-read is indexed by the same live-supersedes rule, so the fresh task
  wins. because the engine persists a task
  before anything labels its issue, a claim observed at *T* implies its task was
  durable before *T*, so the re-read is a different answer rather than a narrower
  window. A task store that will not answer defers the issue untouched as
  `LabelReconcileRecordError`.

  **A death is announced as `abandoned`, not as an escalation.** `applyDeath`
  parks a reaped job whose attempt budget is spent as `blocked`/`escalated` —
  the same resting shape an explicit engine escalation leaves — but concludes it
  `abandoned`, because a death carries no diagnosis. Reading the block kind alone
  posted the escalation's diagnosis over precisely the node-died-before-surfacing
  case this sweep exists to repair. The conclusion is never persisted, so the
  sweep tells the two apart by the one thing that survives: the job failure class
  `applyConclusion` records on the task's result, read through the new
  `orchestration.Task.FailureClass()` accessor. Both conditions are required —
  a task parked some other way whose earlier attempt happened to be reaped still
  carries that class, and neither requeue nor readmit clears it.

  **A readmission whose label never came off is repaired too.** `ReadmitTask`
  persists `readmitted` and then surfaces it, and that outcome's empty label key
  is what takes the park label off the issue. When the forge write fails, the
  record says the task is queued again while the issue still says
  `factory:blocked` — and neither of the other two directions can see it, since
  the claim direction lists only the claiming labels and the hand-over direction
  skips pending tasks. A third direction walks tasks whose persisted reason is
  `readmitted` **and is still queued**, and clears the label, announcing nothing;
  it re-reads the record first, so a task parked again mid-pass keeps its new
  park's label. The status gate is load-bearing: `ClaimTask` does not clear the
  reason, so keying on the reason alone would have fired on live work — the
  hand-over direction restoring a running attempt's label and this one stripping
  it back off in the same pass. The two label-writing directions now select on
  disjoint statuses by construction.

  **A park the worker surfaced is not announced as merged.** The outcome table
  maps both `completed` and `runner_parked` to the silent row, because in both
  cases the moment that concluded the task already wrote to the forge — but
  `completed` means the pull request merged while `runner_parked` means the worker
  stopped and the task is blocked waiting on a person. Settling the silence on
  `merged` told the reader of a blocked issue that their work had landed, which is
  worse than the stale claim it replaced. The reason now decides, and a runner
  park is restored to the label its own `BlockKind` names.

  **The conclusion reason is read from the record rather than re-derived from
  it.** `Task.ConclusionReason` is persisted by the write that concluded the task,
  so the sweep reads it. The earlier derivation from the resting status could not
  tell an engine escalation from a reaped job whose budget was spent — both rest
  `blocked`/`escalated` — and would have announced the escalation's diagnosis
  over a death nobody diagnosed. An empty reason is not an ending and reports
  `undecidable`.

  **The restoration direction re-establishes its premise too.** Re-applying the
  in-progress label is a write, so it asks the same question the claim direction
  asks: the task is re-read and must still be handed over, and the issue is
  re-read and must still lack a claiming label. A task that concluded while the
  pass was in flight has already had its ending posted and its issue moved onto a
  terminal label by `TaskConcluded` — restoring from the snapshot would strip
  that label off and re-assert live work for a task that has stopped, undoing a
  correct ending and leaving the forge lying until a later sweep repaired the
  repair. Either read failing defers the issue untouched.

  **A `pending` task does not make a claim true.** Pending is live but not handed
  over — the converse direction refuses to apply `in_progress` to one for exactly
  that reason — so a claiming label over a queued task is reported `undecidable`
  and appears in the drift report, rather than being certified `consistent` and
  filtered out of it. Nothing is written: the task is about to start, and moving
  the issue back onto the trigger label would un-claim a run being dispatched.

- **A half-applied label move no longer strands the issue.** `moveLabelsOn`
  removed the module's other owned labels before adding the desired one, so a
  remove that landed and an add that failed left the issue carrying no lifecycle
  label at all — invisible to *both* directions of the reconciliation sweep,
  since it is not in the claiming listing and a terminal task is not a lost
  hand-over. The display drift became permanent at the moment the repair failed.
  The add now goes first: if it fails nothing has been removed and the issue is
  still findable, and if a later remove fails the issue is merely over-labelled,
  still claiming, and converged by the next sweep. Over-labelled is recoverable;
  unlabelled is not.

- **The daemon refuses removed `sdlc.*` keys too.** `pkg/config`'s `Loader`
  refused them and the documentation said a configuration carrying one fails to
  load, but `quicbaasd` unmarshals the global viper directly and never called
  `RefuseRemovedSDLCKeys` — so the promise was kept by the library path and
  broken by the production one, and an operator who renamed nothing booted a
  node that ignored the setting while believing it was enforced.

- **`quicbaas orchestrator task get` could not read any task that had ever run.**
  The Go SDK's `TaskArtifact` disagreed with the server in five of its seven
  fields: `ref` is an object on the wire and was declared a string, `mime_type`
  was spelled `content_type`, `content` was spelled `data`, and `kind` and
  `metadata` had nowhere to go. Since the SDLC module writes an
  `outcome_comment` artifact on every issue it touches, every real task failed
  to decode with `cannot unmarshal object into Go struct field
  TaskArtifact.output_artifacts.ref of type string`. The type now matches what
  the server sends.
- **The embedded transport answered with a smaller artifact than REST served.**
  Three separate copies of the conversion each flattened `Ref` to its `Path` and
  dropped `Kind` and `Metadata`. They are now one converter, covered by a parity
  test.

- **A forge that refuses the offboarding no longer strands a binding.** The
  previous fix waved through only a missing secret, which turned out to be half
  the failure: restoring the deleted secret moved the refusal from `404` to
  `403 user should be an owner or a collaborator with admin write` — the agent
  is not a repo admin, so it cannot delete the webhook — and the binding was
  still undeletable while the triage backstop failed a job against it on every
  pass. `Unbind` now removes the local record whenever the forge *answered*
  (any 4xx bar 408/429), since repeating that call can never change the answer.
  A 5xx or transport failure still refuses, so a cleanup a retry would complete
  is not silently skipped.

- **A binding whose forge token secret was deleted could never be unbound.**
  `Unbind` offboards the forge first, offboarding needs the binding's forge
  token, and a deleted secret made that permanently impossible — so `DELETE
  .../binding` answered 500 `secret has been deleted`, `retryable: false`, on
  every attempt. Because the triage backstop starts a job for every *bound*
  project, an orphaned binding failed a job on every pass for ever with no verb
  able to stop it. Offboarding now proceeds past a forge cleanup that can never
  succeed, logging what was left on the forge; a transient forge failure still
  refuses, so a cleanup that a retry would complete is not silently skipped.

### Security

- **`--sandbox-policy required` is no longer silently bypassed for a CLI-mode
  agent.** `ACPBackend.dispatchSpawn` asked whether the backend was in CLI mode
  BEFORE it asked what isolation the request demanded, so the two CLI branches
  returned before the sandbox switch was ever reached. The daemon builds its
  `claude` backend with `CLIMode: true` and the sdlc worker spawns persistent,
  required sessions — so on a node started with `--sandbox-policy required` the
  agent ran as a direct child of the daemon, on the daemon's uid, with the
  daemon host's whole filesystem and network namespace and the tenant's live
  provider credential in its environment, and the session it returned carried no
  container id. Every guarantee the container was there to provide — the mount
  policy, network isolation, the trust tier, `--user`, `--rm` — was inert, and
  nothing said so (proven live on the burn-in, #742).

  The sandbox mode is now resolved FIRST, on both the spawn and the resume path,
  and `required` has exactly one shape: a container, or a typed
  `SandboxModeViolationError`. It never degrades to a host exec.

- **The forge's SSH host key is pinned on the binding, never learned.** Nothing
  provisioned a `known_hosts` for the worker container, so once `ssh` existed
  the clone would have failed on host-key verification instead — and the one-line
  fix for that, `StrictHostKeyChecking=accept-new`, would have made every
  checkout a trust-on-first-use for a worker that holds a live socket to a
  KMS-backed signing agent.

  A binding now carries `forge.ssh_host_key`: one OpenSSH public-key line, what
  `ssh-keyscan` prints after the host field, validated with
  `golang.org/x/crypto/ssh` when the project is bound. Per attempt the daemon
  derives the host pattern from the project's repository URL, re-renders the
  pinned key into a single-entry `known_hosts` under the read-only workspace
  spec mount (`/run/quicbaas/workspace`), and puts
  `GIT_SSH_COMMAND=ssh -o UserKnownHostsFile=… -o StrictHostKeyChecking=yes`
  on the worker's spawn. `accept-new` is not reachable from any configuration,
  and no host key or forge address is baked into the image or the source.

  An `ssh://` project whose binding pinned nothing is refused BEFORE the worker
  spawns, with `orchestration.SSHHostKeyError` naming `forge.ssh_host_key`. An
  `https://` project is unaffected.

### Notes

**Unchanged, deliberately**

- **`DeleteTask`'s lease guard still lists the tenant's whole lease subtree**
  rather than one project's. The commit that widened it cited #613; the reason
  that survives the fix is a stronger one. A lease's project segment is pinned
  when the job acquires it, while a task's `ProjectID` is a field `UpdateTask`
  rewrites, so a task moved between projects mid-flight leaves its live lease
  under the FORMER project's subtree. A narrowed listing would find nothing
  there and delete the record of a task a job is still running — the one
  outcome the guard exists to prevent. Now covered by a regression test.

**Removed before shipping — the cost axis**

- **wp12's second metered axis (integer micros) was re-homed and then taken
  out.** Nothing in this tree prices a turn: `recordConsumption` is the single
  production writer of ledger entries and sets no `CostMicros`, and
  `TokenUsage` carries no cost field, so every entry would carry zero. A
  `MaxCostMicros` window would have summed zero and admitted every turn
  forever — an operator setting a "daily spend" cap would have got something
  documented as a limit that silently was not one, which is precisely the
  failure this whole layer exists to remove, on the money axis. A knob that
  looks like protection and is not is worse than no knob.

  `ConsumptionEntry.CostMicros` is kept as the slot a price lands in, and its
  zero now means UNMEASURED rather than free, stated at the field and at the
  roll-up so nothing renders it as a measured figure.
  `TestConsumptionCostIsUnmeasuredAndNotMetered` fails the day something
  prices a turn, which is the only order in which the price source, the cost
  axis and the reported column may land. Filed as #791.

  Found in peer review of this PR, before merge.

**Not in this change**

- **An account with no policy is unmetered**, and the zero value admits.
  Inventing a default token allowance would be inventing a fact about someone's
  plan, and a wrong one refuses work the provider would have served. What a
  deployment's shipped default should be is an operator decision.
- **The policy is not yet settable over a transport.** It round-trips through
  `AccountStore` and is enforced wherever it is set; the operator-facing
  create/update surface across REST, gRPC, MCP, QUIC, Unix, the SDK and the CLI
  is filed separately, alongside the cost drill-down.
- **Bounded failover** (the fourth wp12 piece) is not re-homed. The current
  tree already ships session account rotation, which does the same job with
  different bounds, and reconciling the two changes shipped behaviour.

**Review follow-ups**

- **A report on screen belongs to the breadcrumb above it.** Both Cost views
  kept the previous scope's figures rendered while the next read was in
  flight: the Cost page's breadcrumb changed on the click and the job page
  stays mounted across a navigation from one job to the next, so a read slower
  than the eye printed the parent's totals as the child's and job A's tokens as
  job B's. The state is cleared when the read starts, and the reply guard now
  includes the TENANT as well as the scope — switching tenant leaves the drill
  chain untouched, so a scope-only check accepted the previous tenant's report.
  A superseded read also no longer clears `loading`, which had left the
  successor in flight under "No spend report loaded."
- **A quota window shorter than a second survives being displayed.** The policy
  validator accepts any positive `time.Duration` and the wire carries
  nanoseconds for exactly that reason, but rounding to whole seconds before
  choosing a unit rendered a 100ms window as `0s` — a real limit that reads as
  no limit — and 1.5s as `2s`.

Closes #794

**Notes**

- **`scripts/check-reciprocal-pins.sh` stays shell, deliberately.** It declares
  itself a vendored copy of the canonical script in the `automatethethings`
  repo, and it is one: byte-identical apart from its vendoring header.
  Converting it here would fork it, and the value of this particular gate is
  that every repository in the portfolio enforces the identical rule — a
  rewrite differing even slightly in tag-namespace detection or ignore-file
  glob semantics would make this repo's answer differ from go-xkms's, silently,
  which is what the file's own header warns against. The canonical has to move
  first; that is filed as handbook#51, and closing it closes the last item of
  go-quicbaas#942. The exception is stated in the script's header rather than
  left to be rediscovered.

## [0.7.0-alpha] - 2026-09-06

MINOR rather than PATCH because the span since `0.6.0-alpha` carries breaking
dependency moves, and pre-1.0 that is where breakage lives
(release-versioning.md §1). go-qrdb and its SDK cross seven minors
(`0.9.0-alpha` → `0.16.0-alpha`), go-xkms, its SDK and xkey cross two
(`0.7.7-alpha` → `0.9.4-alpha`), go-quicraft one (`0.8.0-alpha` →
`0.9.0-alpha`) and go-truststrap two (`0.2.0-alpha` → `0.4.0-alpha`). Those
moves reach consumers through the type-alias re-exports in `sdk/go`, and
go-xkms `v0.9.2-alpha` raises the required Go toolchain to 1.26.7.

### Added

- **`sdk/go/xkms/ca` re-exports the TCG certificate-policy OIDs** as aliases of
  the go-xkms values: `OIDTCGKpAIKCertificate`,
  `OIDTCGVerifiedTPM{Residency,Fixed,Restricted}` and the `x509.OID` forms
  `TCGVerifiedTPM{Residency,Fixed,Restricted}Policy`. A relying party must
  check `tcg-cap-verifiedTPMRestricted` on an IAK/LAK certificate before
  trusting an attestation, and the platform may reach the arc only through
  this SDK. (#533)

- **`sdk/go/xkms/ca` re-exports the IAK certificate surface** from go-xkms#371:
  `CAIAKCertificateReader` (`IAKCertificate(ctx, model, serial)`) and
  `CAIAKCommonName` (`"iak-<model>-<serial>"`), the name the CA now issues and
  stores the Initial Attestation Key under so the device's IDevID record no
  longer overwrites it. (#533)

- **`sdk/go/xkms` re-exports the attested-peer verification primitive** from
  go-xkms#273: `PeerAttestationVerifier` / `NewPeerAttestationVerifier` /
  `WithPeerVerifierClock`, `PeerEvidence`, `PeerPolicy`, `PeerVerdict`,
  `PeerChecks`, `PeerClockInfo`, `PeerFailureClass` with
  `PeerFailure{None,Absence,Cryptographic}`, the typed
  `Peer{Policy,Context,ChannelBinding}Error`s, and `PeerChannelBinding` /
  `PeerQualifyingData` with `PeerChannelBindingExporterLabel` /
  `PeerChannelBindingLength`. Pure aliases; the platform's remote-attestation
  path is the consumer. Not aliased: `peer.FailureClassError`, which go-xkms's
  own SDK does not yet export (go-xkms#391); it follows in a later alpha. (#533)

### Changed

- First-party dependencies moved to the current tags in both modules: go-xkms,
  its SDK and xkey to `v0.9.2-alpha` (carries the IDevID signing fix,
  go-xkms#274/#276). Minimal version selection carries go-qrdb and its SDK to
  `v0.16.0-alpha` and go-quicraft to `v0.9.0-alpha`. go-xkms `v0.9.2-alpha`
  requires Go 1.26.7, so the `go` directive, `GO_VERSION` and every
  `golang:1.26.x-alpine` build image move with it. (#536)

- go-xkms, its SDK and xkey moved on to `v0.9.4-alpha` in both modules — the
  tag that carries the `Restricted` OID (go-xkms#359), the IAK certstore fix
  (go-xkms#383) and the attested-peer primitive (go-xkms#385). Minimal version
  selection carries go-truststrap to `v0.4.0-alpha` with it. (#533)

- **`GitProvisioner` bounds the SSH agent teardown after a clone.** go-xkms's
  `ConnectSession.SyncAndStop` now takes a context and reports any signing
  operation still running when it elapsed; the clone teardown gives it a
  5-second bound of its own and logs abandoned operations instead of hanging
  on a hardware key awaiting touch. (#536)

- **A seal-disabled node's IAM records now live under the system tenant's
  confined keyspace.** go-qrdb v0.10.0 (#41) made every node expose a
  `StoreResolver`, so IAM writes route through `"{tenant}/"` whether or not
  the seal subsystem is on; the new `Server.IAMKVStore()` is the accessor
  for reading them from outside the IAM components. Pre-release policy: wipe
  and re-bootstrap dev deployments. (#536)

- **A known-hosts pin must carry a well-formed fingerprint.** go-xkms v0.9.x
  validates `SHA256:<unpadded base64 of 32 bytes>` at the store, so the REST
  and CLI paths now reject a malformed fingerprint with a 400 / typed error
  instead of pinning something no host key can ever match. (#536)

- **The broker's email reaches qrdb as the canonical login key.** go-qrdb
  v0.15.0 (#191) refuses a user with no email login key unless the caller
  declares `WithoutEmailLoginKey`; `QRDBUserStorage.CreateUser` now forwards
  the email (and the display name) and declares a certificate-only identity
  when there is none, and a duplicate email maps to `iam.ErrEmailAlreadyExists`.
  First boot was failing at admin-user creation without this. (#536)

- **`RoleAdapter` resolves built-in roles by name for first-boot re-runs.**
  go-qrdb's firstboot refuses to derive a system role's identifier when the
  roles already exist and nothing can resolve them (`UnresolvableSystemRoleError`);
  the adapter now implements `RoleNameResolver` and is wired as
  `FirstBootDependencies.RoleResolver`, so the retry after a partial first boot
  binds the admin grant to the persisted role ID. (#536)

- **Self-service registration is forwarded to both WebAuthn relying parties.**
  go-xkms v0.9.2-alpha reads an unset `AllowPublicRegistration` as closed,
  which would have silently switched off `iam.self_service_registration.enabled`
  on every node; the operator's decision now reaches quicbaas's own per-tenant
  relying party and the composed go-xkms module's, and a test pins that the
  two agree (port of the feature/software-factory fix in #516). (#536)

## [0.4.0-alpha] - 2026-08-20

MINOR rather than PATCH because the span since `0.3.0-alpha` carries breaking
change, and pre-1.0 that is where breakage lives (release-versioning.md §1).
Two things break in it: service-account client secrets are now derived with
PBKDF2-HMAC-SHA256, so secrets issued before this release no longer verify;
and the dependency bump below moves go-qrdb across two minors, go-quicraft
across two, and go-signal and go-libsignal across one each, which reaches
consumers through the type-alias re-exports in `sdk/go`.

### Changed

- First-party dependencies moved to the current tags in both modules: go-qrdb
  and its SDK to `v0.9.0-alpha`, go-xkms, its SDK and xkey to `v0.7.7-alpha`,
  go-signal to `v0.2.0-alpha`, go-libsignal to `v0.2.0-alpha`, and go-objstore
  to `v0.3.0-alpha`. Minimal version selection carries go-quicraft to
  `v0.8.0-alpha` and go-truststrap to `v0.2.0-alpha`.

- **`signalbridge` reads the Kyber pre-key's public half through
  `SerializedPublicKey`.** go-libsignal `v0.2.0-alpha` moved the KEM secret
  key into guarded memory and withdrew the `KyberPreKey.KeyPair()` accessor
  that handed out the whole pair; the public half is now reached without
  touching the secret. The bytes published in the pre-key bundle are
  unchanged.

### Security

- **Service-account client secrets are derived with PBKDF2-HMAC-SHA256.**
  Secrets issued before this release no longer verify; re-issue them. Local
  deployments are wiped and re-bootstrapped, which is the pre-release upgrade
  path (release-versioning.md §1).

## [0.3.0-alpha] - 2026-08-19

MINOR rather than PATCH because the route de-collision below is breaking, and
pre-1.0 that is where breakage lives (release-versioning.md §1).

### Fixed

- **`StdioTransport.Send` no longer discards a response that races the
  transport close.** `Send` selected on the response channel and the
  transport's `done` channel together. `readLoop` delivers a response before
  it observes EOF and closes `done`, so an agent that answers and then
  immediately exits left both cases ready — and `select` chooses uniformly
  among ready cases. Roughly half the time the delivered response was thrown
  away and the call returned `ErrSessionClosed`. This affected any short-lived
  or one-shot ACP agent, not only tests; it surfaced as an intermittent
  `TestACPBackend_JSONRPC_Spawn_InitializeError` failure.

### Security

- **The form-encoded OAuth2 endpoints now bound their request bodies.**
  `/oauth2/token`, `/oauth2/token-mtls`, `/oauth2/revoke` and
  `/oauth2/introspect` are `RouteAuthPublic` and are registered outside the
  `BodyLimitMiddleware` group, so `ParseForm` would buffer an unbounded body
  from an unauthenticated caller. All four are capped at 1 MB via the new
  exported `MaxOAuth2FormBytes`.

### Changed

- First-party dependencies moved to the current tags: go-qrdb and its SDK to
  `v0.6.0-alpha`, go-xkms, its SDK and xkey to `v0.7.5-alpha`, go-quicraft to
  `v0.6.2-alpha`, go-truststrap to `v0.1.4-alpha`, go-frost to `v0.1.8-alpha`,
  go-luks2 to `v0.1.7-alpha`.

### Build

- `make vuln` distinguishes a govulncheck killed by a signal (exit >128, in
  practice the job container's memory cap) from a real vulnerability finding,
  instead of reporting both as "found reachable vulnerabilities". Still
  fail-closed in both cases.

### Changed — BREAKING: unified-node route de-collision (P3.3)

- **`/api/v1/auth/{refresh,logout,validate,login/piv}` dropped from the
  module surface.** On a composed node (the qrdb-embedded node's own
  `RegisterHTTP`, `pkg/apimodule/module_http.go`) go-xkms's ServiceModule
  owns the identical `/api/v1/auth/*` session-login plane; quicbaas's own
  registrations at those four paths would route-collide. All four are the SAME token/session family — they resolve
  through the same `authService.sessionAuthority` -> `iam.OIDCProvider`
  (`pkg/service/quicbaas.go`) that PIV login mints from — so they were
  removed together. The legacy in-process listener (standalone, non-composed
  deployments) is unaffected for `refresh`/`logout`/`validate`: they remain
  reachable at their original paths there.
- **`POST /api/v1/auth/login/piv` moved to `POST /api/v1/iam/login/piv`.**
  quicbaas's OIDC-session PIV login capability is kept (it is functionally
  distinct from the qrdb `LoginCeremony`-backed
  `/api/v1/auth/login/{begin,finish}`, which is unaffected), but renamed
  under the IAM namespace to clear the path collision with xkms's own PIV
  login endpoint, following the same tenant-namespaced-mount convention as
  `/api/v1/iam/{tenant_id}/webauthn/*`. Both the module surface and the
  legacy listener serve the new path only — the old path is gone on both.
  SDK callers (TypeScript `rest.ts` `loginPIV()`, integration tests) were
  repointed.
- **`/api/v1/barrier/*` and `/api/v1/init/*` excluded from the module
  surface** (`pkg/api/rest.ModuleRoutes()`); the legacy listener keeps
  serving them for the standalone sealed-window boot path.

### Changed — BREAKING: ceremony claim-share is now a Begin/Complete handshake

- **Single-shot `CeremonyClaimShare` deleted** (tracks go-qrdb's regenerated
  qrdbv1 protos + SDK). The officer Shamir-share claim is now a two-step
  challenge-response handshake, mirroring qrdb's officer-share wire contract
  verbatim on every transport:
  - **SDK** (`Security().Ceremony()`, the re-exported qrdb `CeremonyClient`):
    `CeremonyClaimShare(*ClaimShareRequest)` →
    `CeremonyBeginClaimShare(*BeginClaimShareRequest)` (returns
    `nonce_hex` + `expires_at`) then
    `CeremonyCompleteClaimShare(*CompleteClaimShareRequest{Username,
    NonceHex, Signature})` (returns `share_index` + `share_json`, released
    exactly once). The caller signs the nonce with the private key of their
    enrolled officer certificate; the server derives the caller thumbprint
    from the mTLS peer chain — it never travels on the wire.
  - **REST**: `POST /api/v1/init/claim-share` and the qrdb wire mirror
    `POST /v1/ceremony/claim-share` are replaced by
    `/api/v1/init/officer-share/{begin,complete}` and
    `/v1/ceremony/officer-share/{begin,complete}`.
  - **gRPC** (`quicbaas.ceremony.v1.Ceremony`): `CeremonyClaimShare` RPC
    replaced by `CeremonyBeginClaimShare` / `CeremonyCompleteClaimShare`.
  - **Native QUIC**: `SubOpCeremonyClaimShare` (0x05) is now
    `SubOpCeremonyBeginClaimShare` (0x05) plus
    `SubOpCeremonyCompleteClaimShare` (0x09).
  - **qrdb-QUIC bridge**: `ceremony.ClaimShare` replaced by
    `ceremony.BeginClaimShare` / `ceremony.CompleteClaimShare`.
  - **MCP**: tool `qrdb_ceremony_claim_share` replaced by
    `qrdb_ceremony_begin_claim_share` / `qrdb_ceremony_complete_claim_share`
    (signature and released share travel base64-encoded).
  - **CLI**: `quicbaas init claim-share` keeps its flags but now drives the
    full handshake internally, signing the challenge nonce with `--tls-key`.
  - Service facade (`service.CeremonyServicer`), sealed-window allowlists
    (new `ceremony-officer-share-begin/complete` verbs mirroring qrdb's
    canonical 34-verb table), and gRPC PEP mappings
    (`ceremony:claim_share_begin` / `ceremony:claim_share_complete`)
    migrated accordingly. There is no compatibility shim — the stack is
    pre-v1 with exactly one wire format.

### Added

- **Barrier enable-encryption (live on all transports).** System (`POST /api/v1/barrier/enable-encryption`) and per-tenant (`POST /api/v1/tenants/{tenant_id}/barrier/enable-encryption`) routes enable migration from cleartext (`none`) to encrypted barriers across REST, gRPC, QUIC, MCP, Unix, and embedded transports. Driven by the embedded qrdb node (wired as `EncryptionMigrator`), not the qrdb `BarrierClient` transport, providing direct cluster coordination and fail-safe recovery. Supports passphrase, Shamir, TPM2, PKCS#11, AWS KMS, GCP KMS, Azure Key Vault, and Vault strategies. Request fields: `strategy`, `passphrase`, `shamir_threshold`, `shamir_total`, `mechanism`, `availability`.
- **Tenant quota and entitlement governance.** All qrdb `Quotas` fields (MaxDatabases, MaxRaftGroups, MaxReplicasPerGroup, MaxTotalReplicas, MaxCollections, MaxKeys, MaxStorageBytes, MaxDatabaseSizeBytes, MaxUsers, MaxRoles, MaxCertificates, MaxBackups, MaxVectorDims, MaxTSMetrics, MaxDedicatedWALGroups, SystemBarrierQuota) and `Entitlements` fields (AllowedIsolationModes, AllowedBarrierModes, AllowDedicatedRaft, AllowVolumeStorage, AllowSystemManagedBarrier, AllowDedicatedWAL) are settable at tenant create-time via the provisioner and via dedicated update endpoints on REST/gRPC. Quota enforcement blocks operations that exceed limits; entitlement checks reject feature use (e.g., enable-encryption to a disallowed barrier mode) with 403.
- **Expanded tenant isolation modes.** Quicbaas config now allows `keyspace`, `barrier`, `volume`, and `raft` isolation modes (matching qrdb's full set), enabling per-tenant enable-encryption. Raft mode requires clustered quicbaas deployment.
- **Entitlement-denied error mapping.** `ErrSharedBarrierImmutable` / `EntitlementError` → 403 Forbidden; `ErrMigrationInProgress` / `ErrMigrationSourceNotNone` → 409 Conflict; invalid mechanism/availability → 400 Bad Request; `ErrMigrationProviderUnavailable` → 501 Not Implemented. Consistent across all transports.
- **Barrier in embedded mode.** Full barrier surface (status, init, unseal, seal, rekey, recovery, enable-encryption) now wired in embedded mode via the embedded qrdb node, eliminating the prior "NilServiceError" limitation. CLI commands like `quicbaas barrier status --transport embedded` and the init ceremony operate without a network listener.

### Changed — `seal` → `barrier` rename (cross-project)

- **Encryption-at-rest unified with go-qrdb / go-xkms.** The barrier
  subsystem now wraps every Pebble-backed data-plane store via the
  encrypting `vfs.FS` from `go-qrdb/pkg/seal/encfs`; sealed-window
  middleware enforces a canonical allowlist of `/v1/health` +
  `/v1/barrier/*` + `/v1/init/*` + `/v1/bootstrap/*` while the barrier
  is sealed. See `docs/architecture/barrier.md`.
- **REST surface renamed** `/api/v1/seal/*` → `/api/v1/barrier/*` (16
  endpoints) plus 7 new `/api/v1/init/*` and 4 new `/api/v1/bootstrap/*`
  endpoints. Legacy `/seal/*` paths retained for one release with
  `Deprecation:` and `Sunset:` headers. Migration table at
  `docs/migrations/seal-to-barrier.md`.
- **CLI surface split**: `quicbaas seal …` → `quicbaas barrier …` /
  `quicbaas init …` / `quicbaas bootstrap …`, mirroring `xkmsctl`
  verb-for-verb. `quicbaas seal …` retained for one release as a
  deprecation alias that warns to stderr.
- **TypeScript SDK** ships `BarrierClient`, `CeremonyClient`,
  `BootstrapClient` interfaces with REST + stub grpc-web/quic/mcp
  transports. `SealClient` retained as a deprecation alias that
  `console.warn`s on construction.
- **`defaultSealManager` deleted** in favour of the SDK-backed
  `pkg/barrier/manager.go` adapter. `pkg/interfaces/managers.go`
  exposes both `SealManager` (alias) and `BarrierManager` for one
  release.
- **`cmd/quicbaasd/init.go`** added — daemon-side init command mirroring
  `xkmsd init` (`--barrier-strategy`, `--shares`, `--threshold`,
  `--so name:KIND:path`, `--trusted-ca`).
- **Frontend** `BarrierView.svelte`, `CeremonyView.svelte`, and
  `BootstrapView.svelte` replace `SealView.svelte`. Sidebar label
  "Seal" → "Barrier" with "Ceremony"/"Bootstrap" sub-items under
  SECURITY.
- **`make verify-naming`, `make verify-cli-flags`, `make verify-api-shapes`**
  added — CI watchdogs that catch operator/SDK drift across QuicBaaS,
  go-qrdb, and go-xkms.

### Breaking

- **No in-place upgrade from pre-encfs data directories.** A new
  format-version sentinel at `<data-dir>/seal/__sys/barrier_format_version`
  is checked at startup; daemons refuse to start on a non-empty data
  dir without the sentinel. Operators must export and re-import. See
  `docs/migrations/seal-to-barrier.md`.

### Changed

- **Agent identity is now mTLS-based.** The one-shot enrollment-token
  bootstrap was removed. `quicbaas agent deploy` issues an X.509 client
  certificate for each deployed daemon via the server-embedded CA and
  uploads it to `$DATA_DIR/agent.crt`, `$DATA_DIR/agent.key`, and
  `$DATA_DIR/server-ca.crt`. The daemon presents the cert on the TLS
  handshake when calling `POST /api/v1/agents/register`; the server
  returns OAuth2 client credentials the daemon uses for heartbeat and
  event streams thereafter.
- **Renamed `--central` → `--server` everywhere.** The central
  orchestrator terminology on the agent wire protocol, CLI, GUI, and
  SDK DTOs is now uniformly "server". `agent.Config.CentralAddr` is
  now `agent.Config.ServerAddr`, `deploy.Spec.Central` is now
  `deploy.Spec.Server`, and the Svelte deploy dialog input is now
  labelled "Server URL".
- **`agent serve` requires `--agent-cert`, `--agent-key`, `--server-ca`.**
  The `--enrollment-token` and `--device-cert` flags have been removed.

### Removed

- `iam role grant agent-runtime` CLI command.
- `iam enrollment-token issue` CLI command.
- `POST /api/v1/agents/enroll` REST endpoint.
- `POST /api/v1/agents/enrollment-tokens` REST endpoint.
- `iam.AgentEnrollmentService` and `iam.MemoryEnrollmentTokenStore`.
- `sdk/go/client/iam.IssueEnrollmentToken` and `IssueEnrollmentTokenRequest/Response`.
- The `enrollment_token` field on the `EnrollRequest` proto message.

## [1.0.0] - 2026-02-03

### First Public Release

QuicBaaS is a high-performance, multi-faceted, distributed key-value database built on multi-Raft consensus and PebbleDB storage. Designed for speed, strong consistency, horizontal scalability, security, and operational simplicity.

### Core Features

#### Storage & Data
- **Multi-Raft Consensus** - Distributed consensus using QuicRaft with configurable write modes (sync, WAL, batched)
- **PebbleDB Storage Engine** - High-performance LSM-tree storage with MVCC support
- **Key-Value Operations** - Full CRUD with transactions, batch operations, and prefix queries
- **Vector Database** - HNSW and IVF indexing for similarity search
- **Time-Series Database** - Metrics storage with retention policies and downsampling
- **Object Storage** - Multi-backend support (S3, GCS, Azure, MinIO) with tiering

#### Security
- **IAM/ABAC** - Identity and access management with attribute-based access control
- **KMS Integration** - Support for AWS KMS, GCP KMS, Azure Key Vault, HashiCorp Vault, PKCS#11
- **Secrets Engine** - Versioned secrets with rotation and watch API
- **Encryption** - At-rest and in-transit encryption with FIPS 140-3 compliance option
- **Seal/Unseal** - Vault-style initialization with Shamir secret sharing
- **mTLS** - Mutual TLS for all inter-node communication

#### APIs & Protocols
- **gRPC** - High-performance RPC with streaming support
- **REST/HTTP** - RESTful API with SSE for real-time updates
- **QUIC** - Low-latency UDP-based transport
- **WebSocket** - Real-time communication with MQTT, AMQP, STOMP subprotocols
- **MCP** - Model Context Protocol for AI/LLM integration (270+ tools)
- **Unix Socket** - Local IPC for embedded use cases

#### AI & Machine Learning
- **RAG Pipeline** - Retrieval-Augmented Generation with chunking, embedding, and ranking
- **Embedding Providers** - Support for OpenAI, Ollama, and custom providers
- **Vector Search** - Semantic similarity search with configurable distance metrics

#### Messaging & Real-Time
- **Push Notifications** - Channel-based pub/sub with delta publishing
- **Watch System** - Real-time change notifications with delta computation
- **Message Deduplication** - Content-based and ID-based deduplication

#### Operations
- **Distributed Scheduler** - Cron-based job scheduling across the cluster
- **Backup & Recovery** - Point-in-time recovery with multiple storage backends
- **Cache Layer** - L1 in-memory cache with optional L2 Redis
- **Cluster Management** - Dynamic node addition/removal, rebalancing

#### SDKs
- **Go SDK** - Full-featured client with all transports
- **JavaScript SDK** - Browser and Node.js support with 100% test coverage

#### CLI
- **308 Commands** - Comprehensive CLI across 24 categories
- **Multiple Transports** - gRPC, REST, QUIC, Unix socket, embedded

### Build Profiles
- **Minimal** - Core KV + gRPC only
- **Embedded** - Single-node, no clustering
- **Standard** - Cluster mode, no AI features
- **Cluster** - All features, no cloud KMS
- **Enterprise** - All features + cloud KMS
- **Full** - Everything including HSM and quantum-safe crypto

### Documentation
- Comprehensive documentation in `/docs/`
- API references for all protocols
- Production deployment checklist
- Security hardening guides

### Testing
- 88%+ unit test coverage
- Integration test suite with Docker
- Benchmark suite for performance validation

---

## [0.1.0-alpha] - 2025-01-01

### Initial Development Release
- Core key-value storage
- Basic Raft consensus
- gRPC API
- Foundation for future development
