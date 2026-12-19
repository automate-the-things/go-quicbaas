# go-quicbaas roadmap
> **Status: REFERENCE** · Last verified: 2026-11-21 · Per handbook `software/conventions/roadmap.md`: the Software Department refreshes it; the project agent proposes changes by docs-only PR.
## Mission
Layer 4 of the stack, one product in layers: the application-layer framework and backend as a service. It embeds go-qrdb as a library, composes go-xkms on top with the hardware crypto passed in, re-exports every service of both through its SDK, and adds the application services. Every feature, its requirements and its status are in [docs/SPEC.md](docs/SPEC.md); what has shipped is in [CHANGELOG.md](CHANGELOG.md).

## Milestones
- [Dev complete](../../milestone/15) (DC) — target: RC, every SPEC row shipped and the API stable; the SPEC release criteria gate it, and its eight named SPEC gates (#195, #392, #486, #524, #637, #718, #723, #769) are priority:high — 261 open, 234 closed — due 2026-11-16
- [Post dev complete](../../milestone/44) (PDC) — target: the rows moved out of Dev complete, and #2043 split from #1945 — 37 open, 0 closed — after Dev complete

## Complete
- **cache** — L1 in-memory cache with optional L2 Redis — release 1.0.0 — done
- **credentials** — versioned named-credential rotation — release 0.8.0-alpha — done
- **embeddings** — re-export of go-qrdb's embedding service (`EmbeddingClient`) through `sdk/go` — [#2506](../../pulls/2506) — done
- **messaging** — channel pub/sub, delta publishing and deduplication — release 1.0.0 — done
- **observability** — health, readiness, metrics, logging and tracing — release 0.8.0-alpha — done
- **ollama** — the Ollama client and embedding provider — releases 0.13.0-alpha and 1.0.0 — done
- **parameter-store** — tenanted configuration parameters — release 0.1.0-alpha — done
- **service-registry** — lease-based service registry on every transport — [#1143](../../issues/1143), release 0.14.0-alpha — done
- **signal-bridge** — the go-signal bridge — release 0.4.0-alpha — done

## Now
- **iam** — account administration over go-qrdb's users, roles, tenants and auth factors on six transports and the CLI: suspension and separation of duties from go-qrdb, role administration through go-qrdb's role service, own user, role and policy storage removed as each replacement is pinned, the second factor re-exported from go-xkms, the GDPR records and login routing behind go-qrdb — DC: [#1657](../../issues/1657) — blocked: #3027 (pins), row `authorization` (role and user storage), go-qrdb #2761 `abac-policy-paging-quota` (policy storage), go-xkms #3543 `second-factor` (TOTP)
- **scheduler** — guarded (CAS) writes for abandoned-run recovery and triage release — [#1676](../../issues/1676) — open
- **orchestration** — RPCs always authenticated and gated by the role matrix; the session log neither overwrites events nor strands a conclusion; a pending task is claimed once across nodes — [#1677](../../issues/1677) — open
- **accounts** — the spend cap is checked per turn — [#1678](../../issues/1678) — open
- **agent-fleet** — agent images published to the registry — [#1680](../../issues/1680) — open
- **sdlc** — webhook reviews, one-verb onboarding, adoption mode, the e2e gate and transport parity — [#1688](../../issues/1688) — open
- **mcp-server** — the public MCP tool set matches its specification and is guarded — [#1692](../../issues/1692) — open
- **software-factory** — triage, workers, review and merge run on QuicBaaS; company agents as standing MCP principals; MCP signing replaces the signing socket — [#1694](../../issues/1694); parity: [#2358](../../issues/2358), [#2359](../../issues/2359), [#2360](../../issues/2360), [#2361](../../issues/2361), [#2362](../../issues/2362), [#2363](../../issues/2363), [#2364](../../issues/2364), [#2365](../../issues/2365), [#2366](../../issues/2366), [#2367](../../issues/2367), [#2368](../../issues/2368); exit gate: [#2369](../../issues/2369) — open
- **acme** — re-export the go-xkms ACME service; the own `/api/v1/acme/*` verbs are removed — DC: [#1662](../../issues/1662) — blocked: see issue
- **audit-logging** — the audit signing key is held in protected memory — DC: [#23](../../issues/23) — blocked: see issue
- **authorization** — REST permissions derive from the operation; every local role, permission and check is replaced by go-qrdb's — DC: [#338](../../issues/338) — blocked: see issue
- **certificate-authority** — re-export the go-xkms CA, with device identity issued by it; the CA is built by the go-xkms host entry point and kept in the database; the own certificate service is removed — DC: [#1661](../../issues/1661) — blocked: see issue
- **composition** — the node starts through the go-xkms host entry point, with no node, seal, sealed window, cluster transport, CA or first boot built here; the module route-collision guard does not depend on registration order — DC: [#1648](../../issues/1648) — blocked: waits on go-xkms `host-node`
- **oauth2-oidc** — `acr` / `amr` emitted as documented; an xkms-issued FIDO2 login token verifies against the published JWKS — DC: [#392](../../issues/392), [#486](../../issues/486) — blocked: see issue
- **object-storage** — object storage and dynamic secrets are tenant-isolated as the compliance model claims — DC: [#32](../../issues/32) — blocked: see issue
- **secrets** — rotation policies are performed, not only stored — DC: [#723](../../issues/723) — blocked: see issue
- **security-hardening** — the scoped FIPS gate runs on push; webhook fixtures use FIPS-strength HMAC keys — DC: [#769](../../issues/769), [#524](../../issues/524) — blocked: see issue
- **release-readiness** — no private host, path or lab value in the published tree; docs meet the handbook rules; CI mounts no host Docker socket — DC: [#1130](../../issues/1130), [#1258](../../issues/1258), [#1168](../../issues/1168) — open
- **maintenance** — the standing maintenance row: dependency updates and CI configuration, never gating a release date — [#2713](../../issues/2713) — standing
- **mcp-kv-expected-version** — compare-and-set put and conditional delete on the MCP key-value tools — [#2715](../../issues/2715)

## Next
- **attestation** — no firmware module in the dependency graph — PDC: [#1185](../../issues/1185) — blocked: see issue
- **backup-restore** — re-export go-qrdb's backup service; the own backup manager is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **barrier** — passphrases, shares, recovery keys and PINs off argv and out of plain strings — DC: [#237](../../issues/237) — blocked: see issue
- **bootstrap** — first-boot re-entry delivers the admin credential — DC: [#64](../../issues/64) — open
- **cluster** — no hardcoded bind, advertise or upstream addresses — DC: [#185](../../issues/185) — open
- **codec** — the unused own codec package is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **daemon-rest-plane-authentication-and-authorisation** — go-trusted-platform's daemon REST plane authenticates and authorises with go-quicbaas IAM, JWT, WebAuthn, PIV, mTLS and RBAC/ABAC through `sdk/go`, with no auth model of its own; non-system tenant login through the SDK — [docs/SPEC.md](docs/SPEC.md) — open
- **data-encryption-keys** — re-export go-qrdb's DEK service; the own DEK store is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **data-services** — the own data clients and the second store beside the qrdb node are removed — [#1321](../../pulls/1321) — blocked: held for approval
- **deployment** — one command creates, wipes and re-creates the 3-node cluster from the `node` module and a signed seed; formation, smoke and leader failover pass on one tag — [milestone 32](../../milestone/32) — open
- **declarative-placement** — fleet role placement: the spec, its store, the host inventory and the drift report are built; actuation and attested capability requirements remain — [#1681](../../issues/1681) — blocked: see issue
- **measured-launch** — measured containers, the cluster manifest, provenance, default deny; one launch register and one implementation across the stack — DC: [#1346](../../issues/1346) — blocked: see issue
- **desktop-gui** — the Prompts page in the web UI — DC: [#806](../../issues/806) — blocked: see issue
- **go-sdk** — admin FIDO2 / PIV factor enrollment published in the SDK — DC: [#378](../../issues/378) — open
- **kms** — re-export go-xkms KMS; the own key store and backend router are removed — [#1321](../../pulls/1321) — blocked: held for approval
- **multi-tenancy** — `tenant barrier unseal-share` takes its share off argv — DC: [#488](../../issues/488) — blocked: see issue
- **multiprotocol-api** — go-qrdb's tenant and auth chain inherited on every transport — DC: [#1150](../../issues/1150), [#1141](../../issues/1141) — blocked: see issue
- **object-storage** — objects, buckets and multipart served through go-qrdb `tenant-object-storage` over go-objstore `object-catalog`; `pkg/catalog` removed; the Object storage navigation item after Dev complete — DC: [#1673](../../issues/1673) — blocked: go-qrdb `tenant-object-storage` (go-qrdb#2745) and go-objstore `object-catalog` (go-objstore#342) in the pinned tags
- **projects** — the project record serves the Software Factory on QuicBaaS — [milestone 33](../../milestone/33) — done
- **rag** — re-export go-qrdb's RAG service; the own pipeline is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **ssh** — re-export the go-xkms SSH service; the own facade and key store are removed — [#1321](../../pulls/1321) — blocked: held for approval
- **timeseries** — re-export go-qrdb's time-series service; the own service is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **vector** — re-export go-qrdb's vector service; the own service and local index are removed — [#1321](../../pulls/1321) — blocked: held for approval

## Later
- **hardware-backend-composition** — device backend adapters registered in the composition, the trusted-firmware go-xkms adapter first — DC: [#1660](../../issues/1660) — open
- **orchestration-volumes** — go-blockstore volumes in container orchestration, with the NBD volume store behind them — DC: [#195](../../issues/195) — blocked: see issue
- **container-runtime** — libcontainer in-process in the fleet node agent, co-located with quicbaasd — DC: [#1349](../../issues/1349) — blocked: see issue
- **services** — a signed service manifest, the seven lifecycle verbs on every transport, one rollout controller by release generation (the A/B switch first) — DC: [#1344](../../issues/1344) — blocked: see issue
- **oci-registry** — the OCI registry re-homed as the one registry of the stack: byte-exact manifests, the referrers API, opaque layers and no layer key; mTLS and TPM-attestation authentication — DC: [#1345](../../issues/1345) — blocked: see issue
- **service-policy** — policy as signed data with one Go engine — DC: [#1347](../../issues/1347) — blocked: see issue
- **node-package** — one image and unit start a node from one configuration file, serving with mTLS on the first start; the `node` module renders it — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **seed** — a signed seed brings a new cluster up with its cluster-wide settings, first tenants and automation principal — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **iac-contract** — create, full read-back, update, delete and lookup by name for tenant, role, assignment, policy, user and project, tested over the kind table — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **writer-class** — every object records its writer class (seed, api, descriptor, controller); a delete from another class is refused — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **public-surface-stability** — every public surface listed with its version and guarded against incompatible change from the version 1 freeze; the extension contracts listed at level preview or stable — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **unit-supervision** — the node agent supervises every unit; each stops, starts and restarts alone, with one runtime contract (notify socket, identity files, host socket) — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **unit-process-class** — a signed host binary as a unit, confined by its signed policy and measured — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **static-units** — units started from a signed package manifest in the node package before the store is reachable — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **measurement-register** — one launch-measurement register interface over a TPM PCR, an SEV-SNP-bound vTPM or a TDX runtime register — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **unit-identity** — an instance's identity and secrets released only on its attested launch measurement — DC: [docs/unit-identity/](docs/unit-identity/) — open
- **unit-config** — parameters and secrets as environment or files, resolved at launch — DC: [docs/unit-config/](docs/unit-config/) — open
- **unit-composition** — init, main and sidecar containers in one sandbox, each a measured launch — DC: [docs/unit-composition/](docs/unit-composition/) — open
- **unit-health** — liveness, readiness and startup probes; restart policy — DC: [docs/unit-health/](docs/unit-health/) — open
- **service-scale** — replica counts and per-node services, stable identity, minimum available and rolling bounds — DC: [docs/service-scale/](docs/service-scale/) — open
- **service-jobs** — run-to-completion units with parallelism and retries, started by the scheduler's `service-job` handler — DC: [docs/service-jobs/](docs/service-jobs/) — open
- **native-descriptor** — the signed native descriptor as the tenant's stored desired state, converged, diffed and pruned through a kind registry, with no Kubernetes code in the build — DC: [docs/native-descriptor/](docs/native-descriptor/) — open
- **unit-isolation** — an isolation class per unit; the confidential-vm class through a sandbox provider, with the Confidential Containers class names as aliases — DC: [docs/unit-isolation/](docs/unit-isolation/) — open
- **image-encryption** — images encrypted per layer in the ocicrypt format with layer keys in go-xkms, decrypted only inside the node agent — DC: [docs/image-encryption/](docs/image-encryption/) — open
- **kubernetes-build-tag** — the Kubernetes surface behind the shared `kubernetes` build tag, off by default — DC: [docs/kubernetes-build-tag/](docs/kubernetes-build-tag/) — open
- **kubernetes-cri** — the CRI runtime and image services, stats and the streaming server over the node agent's runtime; `critest` passes — DC: [docs/kubernetes-cri/](docs/kubernetes-cri/) — open
- **system-units** — every service outside the core as a system-tenant unit with a plugin manifest and its own principal; all-in-one, split and units modes from one manifest — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **agent-handover** — the agent restarts and upgrades without stopping any unit — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **openapi-generated** — the OpenAPI document generated from the service descriptors and checked against them in CI — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **single-descriptor-services** — every service this project owns is served from its descriptor through the go-qrdb module seam, with no per-transport handler, route table, tool table or permission table here — DC: [#3802](../../issues/3802) — blocked: waits on go-qrdb `module-single-descriptor`, `module-shared-request-policy` and `module-transport-coverage-assert`, and on row `composition`
- **single-descriptor-clients** — the SDK and the CLI call every service through its generated client over go-qrdb's connections, with no per-transport client here — DC: [#3803](../../issues/3803) — blocked: waits on go-qrdb `module-client-connections` and `module-embedded-derivation`, and on row `composition`
- **iac-contract-extended** — the infrastructure-as-code contract for keys, CA definitions, object-storage backends, quotas, parameters and secret references — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **state-backend** — an endpoint that speaks the OpenTofu `http` state backend protocol, stored through object storage with a lock in go-qrdb — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **fleet-node-enrolment** — a fleet node enrolled from a declared object and a join credential — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **remote-qrdb** — one go-qrdb client, embedded or a dedicated go-qrdb cluster — PDC: [docs/SPEC.md](docs/SPEC.md) — open
- **remote-xkms** — one go-xkms client for every operation, embedded or a dedicated go-xkms cluster — PDC: [docs/SPEC.md](docs/SPEC.md) — open
- **plugin-namespace** — the plugin namespaces reserved on every surface and guarded in both directions — DC: [docs/plugin-namespace/](docs/plugin-namespace/) — open
- **plugin-manifest** — the signed package and its manifest; a managed service and a plugin are one mechanism — DC: [docs/plugin-manifest/](docs/plugin-manifest/) — open
- **plugin-capabilities** — a default-deny capability grant bound as a role, a delegation and signed policy — DC: [docs/plugin-capabilities/](docs/plugin-capabilities/) — open
- **plugin-host** — the extension host: a plugin's surface served on every transport behind the one front door — DC: [docs/plugin-host/](docs/plugin-host/) — open
- **plugin-call-context** — a plugin acting for a user is held to the intersection of its grant and that user's permissions — DC: [docs/plugin-call-context/](docs/plugin-call-context/) — open
- **plugin-kinds** — registered kinds served by the host, reconciled by the plugin — DC: [docs/plugin-kinds/](docs/plugin-kinds/) — open
- **plugin-events** — change feeds per kind with resume, compaction recovery and a bounded window — DC: [docs/plugin-events/](docs/plugin-events/) — open
- **plugin-data** — a plugin's own storage namespaces and key ring in the enabling tenant — DC: [docs/plugin-data/](docs/plugin-data/) — open
- **plugin-lifecycle** — install, enable, configure, upgrade with automatic return, disable, export and uninstall — DC: [docs/plugin-lifecycle/](docs/plugin-lifecycle/) — open
- **plugin-admission** — publisher signature, transparency-log entry, provenance and isolation floor checked at install and launch — DC: [docs/plugin-admission/](docs/plugin-admission/) — open
- **plugin-revocation** — a signed deny list enforced on every node, and one fleet-wide disable verb — DC: [docs/plugin-revocation/](docs/plugin-revocation/) — open
- **plugin-observability** — plugin logs, metrics, traces and audit records labelled; health reported per plugin — DC: [docs/plugin-observability/](docs/plugin-observability/) — open
- **plugin-kit** — `sdk/go/plugin`, the test harness, scaffolding and a reference plugin — DC: [docs/plugin-kit/](docs/plugin-kit/) — open
- **plugin-conformance** — one command checks a built package; the result is signed and bound to its digest — DC: [docs/plugin-conformance/](docs/plugin-conformance/) — open
- **plugin-catalog** — the list of installed and available packages with publisher, capabilities and conformance — DC: [docs/plugin-catalog/](docs/plugin-catalog/) — open
- **plugin-commands** — plugin command tables rendered in the CLI, with no plugin code on the caller's machine — DC: [docs/plugin-commands/](docs/plugin-commands/) — open
- **plugin-metering** — declared usage dimensions recorded per tenant and handed to the usage-record seam — DC: [docs/plugin-metering/](docs/plugin-metering/) — open
- **plugin-providers** — DNS-01 and notification providers supplied by a plugin, passing the built-in suite — DC: [docs/plugin-providers/](docs/plugin-providers/) — open
- **transparency-log** — go-quicbaas's records appended to go-xkms's transparency log through `sdk/go` — DC: [#1341](../../issues/1341) — blocked: waits on go-xkms's transparency log
- **release-signing-key** — the tenant release signing key as the default signer of images and CoRIM, with a key named per repository, re-exported through `sdk/go` — DC: [#1834](../../issues/1834) — blocked: waits on go-xkms#1697
- **devices** — the go-xkms device permission family and the tenant-scoped paired-device registry re-exported through the mounted xkms module; no device permission or registry of go-quicbaas's own — [docs/SPEC.md](docs/SPEC.md) — blocked: code lands after the release candidate
- **unified-login** — one implementation per sign-in method and one session authority per node; the pins move to the go-qrdb and go-xkms releases with the ceremony — [#3768](../../issues/3768) — blocked: waits on #3027 and the go-qrdb and go-xkms releases
- **sdlc-entity-stores** — the SDLC module's records behind go-qrdb's `GenericDAO`, with guarded writes that hold across nodes — [#2783](../../issues/2783) — blocked: waits on the pin move and go-qrdb `tenant-dao-opener`
- **orchestration-entity-stores** — the orchestration records behind go-qrdb's `GenericDAO`, each in its tenant's store — [#2762](../../issues/2762) — blocked: waits on the pin move and go-qrdb `tenant-dao-opener`
- **engine-profiles** — the engine carries profiles and the SDLC is the first; a server without it serves no SDLC surface — [#2694](../../issues/2694) — blocked: after the factory milestone
- **ca-issuing-hierarchy** — the root signs intermediates only; a platform intermediate issues leaves and a sibling EK issuer issues EK certificates — [#3410](../../issues/3410) — blocked: waits on row `composition`
- **vtpm-reexport** — the go-xkms vTPM verbs on the six transports; results carry the anchor class and policy can refuse the weaker ones — [#3417](../../issues/3417) — blocked: waits on the go-xkms vTPM rows
- **failover-fencing** — after a promotion every store and unit start refuses the previous fencing epoch — [#3373](../../issues/3373) — blocked: after dev complete; waits on go-qrdb `async-replica`

## Future
- **identity-refactor** — the identity surface layered over go-qrdb's primitives; authentication on UI routes — [docs/SPEC.md](docs/SPEC.md) — open
- **websocket** — the WebSocket server mounted on a listener — [docs/websocket/api.md](docs/websocket/api.md) — open
- **tenant-agent** — a Tenant Agent: a tenant-level agent that works as the coordinator for its tenant; configuring a tenant creates its default Tenant Agent on its provider's default account — [milestone 33](../../milestone/33) — open
- **provider-accounts** — one default model-provider account per frontier provider (Anthropic and OpenAI now, more later), its credential set at first login and never shown again — [#2470](../../issues/2470) — open
- **agents** — users create their own agents, any name, each with its account and model — [#2471](../../issues/2471) — open
- **project-agents** — a new software-factory project chooses its agents and accounts, reusing an existing agent or creating a project-specific one — [#2472](../../issues/2472) — open
- **agent-sessions** — session-only options at session start: reasoning effort, context window size and similar — [#2473](../../issues/2473) — open
- **ai-native-sdlc** — the AI-native SDLC built in: managed settings, OpenTelemetry session export, weekly security scans and a first responder, notifying over Signal (preferred) and Slack — [#2463](../../issues/2463) — open

## Dependencies
- Up, pinned to release tags (`make check-library-pins`): go-xkms v0.49.0-alpha (the release without a firmware dependency is needed, [#1185](../../issues/1185)), go-qrdb v0.30.1-alpha, go-quicraft v0.15.0-alpha (indirect), go-signal v0.2.0-alpha (a `pkg/*` import), go-libsignal v0.2.0-alpha, go-objstore v0.3.0-alpha (a direct require: go-objstore owns all object storage and go-quicbaas re-exports it; buckets and multipart wait on go-objstore #89 and #90), go-enclave v0.6.1-alpha, go-auth v0.4.0-alpha, go-codec v1.4.0; the latest go-qrdb and go-xkms, embedded and remote: [#2370](../../issues/2370). Down: go-trusted-platform and go-recountly
- Seam waits on go-qrdb#1128: the compliance-mode switch, read through sdk/go, that the iam row's SO separation of duties follows
- Seam waits on go-xkms#1697: the per-repository signing-key binding, tenant release key by default, that the release-signing-key row re-exports
- Standards watch: draft-ietf-oauth-v2-1 (The OAuth 2.1 Authorization Framework), pinned at revision -16, implemented by `pkg/iam` ([copy and index](docs/reference/README.md))
- Standards watch: draft-ietf-webtrans-http3 (WebTransport over HTTP/3), pinned at revision -16, for the server endpoint and the sdk/typescript QUIC client (#1534) ([copy and index](docs/reference/README.md))
