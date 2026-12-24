# go-quicbaas roadmap
> **Status: REFERENCE** · Last verified: 2026-11-21 · Per handbook `software/conventions/roadmap.md`: the Software Department refreshes it; the project agent proposes changes by docs-only PR.
## Mission
Layer 4 of the stack, one product in layers: the application-layer framework and backend as a service. It embeds go-qrdb as a library, composes go-xkms on top with the hardware crypto passed in, re-exports every service of both through its SDK, and adds the application services. Every feature, its requirements and its status are in [docs/SPEC.md](docs/SPEC.md); what has shipped is in [CHANGELOG.md](CHANGELOG.md).

## Milestones
- [Dev complete](../../milestone/4) (DC) — target: RC, every SPEC row shipped and the API stable; the SPEC release criteria gate it, and its eight named SPEC gates (#195, #392, #486, #524, #637, #718, #723, #769) are priority:high — 261 open, 234 closed — due 2026-11-16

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
- **peer-attestation-reexport** — go-xkms's attested-peer verifier re-exported by alias in `sdk/go/xkms` for go-trusted-platform — [#2611](../../issues/2611), release 0.7.0-alpha — done

## Now
- **iam** — account administration over go-qrdb's users, roles, tenants and auth factors on six transports and the CLI: suspension and separation of duties from go-qrdb, role administration through go-qrdb's role service, own user, role and policy storage removed as each replacement is pinned, the second factor re-exported from go-xkms, the GDPR records and login routing behind go-qrdb — DC: [#1657](../../issues/1657) — blocked: #3027 (pins), row `authorization` (role and user storage), go-qrdb #2761 `abac-policy-paging-quota` (policy storage), go-xkms #3543 `second-factor` (TOTP)
- **scheduler** — guarded (CAS) writes for abandoned-run recovery and triage release — [#1676](../../issues/1676) — open
- **orchestration** — RPCs always authenticated and gated by the role matrix; the session log neither overwrites events nor strands a conclusion; a pending task is claimed once across nodes — [#1677](../../issues/1677), [docs/plans/1677.md](docs/plans/1677.md) — open
- **accounts** — the spend cap is checked per turn — [#1678](../../issues/1678) — open
- **agent-fleet** — agent images published to the registry — [#1680](../../issues/1680) — open
- **sdlc** — webhook reviews, one-verb onboarding, adoption mode, the e2e gate and transport parity — [#1688](../../issues/1688) — open
- **mcp-server** — the public MCP tool set matches its specification and is guarded — [#1692](../../issues/1692) — open
- **software-factory** — triage, workers, review and merge run on QuicBaaS; company agents as standing MCP principals; MCP signing replaces the signing socket — [#1694](../../issues/1694); parity: [#2358](../../issues/2358), [#2359](../../issues/2359), [#2360](../../issues/2360), [#2361](../../issues/2361), [#2362](../../issues/2362), [#2363](../../issues/2363), [#2364](../../issues/2364), [#2365](../../issues/2365), [#2366](../../issues/2366), [#2367](../../issues/2367), [#2368](../../issues/2368); exit gate: [#2369](../../issues/2369) — open
- **acme** — re-export the go-xkms ACME service; the own `/api/v1/acme/*` verbs are removed — DC: [#1662](../../issues/1662) — blocked: see issue
- **audit-logging** — the audit signing key is held in protected memory — DC: [#23](../../issues/23) — blocked: see issue
- **authorization** — REST permissions derive from the operation; every local role, permission and check is replaced by go-qrdb's — DC: [#338](../../issues/338) — blocked: see issue
- **builtin-roles-reexport** — go-qrdb's `BuiltInRoles` re-exported by alias in `sdk/go`, for go-trusted-platform — DC: [#2611](../../issues/2611) — open
- **certificate-authority** — re-export the go-xkms CA, with device identity issued by it; the CA is built by the go-xkms host entry point and kept in the database; the own certificate service is removed — DC: [#1661](../../issues/1661) — blocked: see issue
- **ca-sign-csr-permission** — CSR signing through the CA authorized by the `ca:sign-csr` permission, tenant-scoped, on all six transports, for go-trusted-platform — DC: [#2611](../../issues/2611) — open
- **composition** — the node starts through the go-xkms host entry point, with no node, seal, sealed window, cluster transport, CA or first boot built here; the module route-collision guard does not depend on registration order — DC: [#1648](../../issues/1648) — blocked: waits on go-xkms `host-node`
- **oauth2-oidc** — `acr` / `amr` emitted as documented; an xkms-issued FIDO2 login token verifies against the published JWKS — DC: [#392](../../issues/392), [#486](../../issues/486) — blocked: see issue
- **object-storage** — object storage and dynamic secrets are tenant-isolated as the compliance model claims — DC: [#32](../../issues/32) — blocked: see issue
- **secrets** — rotation policies are performed, not only stored — DC: [#723](../../issues/723) — blocked: see issue
- **security-hardening** — the scoped FIPS gate runs on push; webhook fixtures use FIPS-strength HMAC keys — DC: [#769](../../issues/769), [#524](../../issues/524) — blocked: see issue
- **release-readiness** — no private host, path or lab value in the published tree; docs meet the handbook rules; CI mounts no host Docker socket — DC: [#1130](../../issues/1130), [#1258](../../issues/1258), [#1168](../../issues/1168) — open
- **maintenance** — the standing maintenance row: dependency updates and CI configuration, never gating a release date — [#2713](../../issues/2713) — standing
- **mcp-kv-expected-version** — compare-and-set put and conditional delete on the MCP key-value tools — [#2715](../../issues/2715)

## Next
- **attestation** — no firmware module in the dependency graph — DC: [#1185](../../issues/1185) — blocked: see issue
- **backup-restore** — re-export go-qrdb's backup service; the own backup manager is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **barrier** — passphrases, shares, recovery keys and PINs off argv and out of plain strings — DC: [#237](../../issues/237) — blocked: see issue
- **bootstrap** — first-boot re-entry delivers the admin credential — DC: [#64](../../issues/64) — open
- **cluster** — no hardcoded bind, advertise or upstream addresses — DC: [#185](../../issues/185) — open
- **codec** — the unused own codec package is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **daemon-rest-plane-authentication-and-authorisation** — go-trusted-platform's daemon REST plane authenticates and authorises with go-quicbaas IAM, JWT, WebAuthn, PIV, mTLS and RBAC/ABAC through `sdk/go`, with no auth model of its own; non-system tenant login through the SDK — [docs/SPEC.md](docs/SPEC.md) — open
- **data-encryption-keys** — re-export go-qrdb's DEK service; the own DEK store is removed — [#1321](../../pulls/1321) — blocked: held for approval
- **data-services** — the own data clients and the second store beside the qrdb node are removed — [#1321](../../pulls/1321) — blocked: held for approval
- **deployment** — one command creates, wipes and re-creates the 3-node cluster from the `node` module and a signed seed; formation, smoke and leader failover pass on one tag — [milestone 1](../../milestone/1) — open
- **declarative-placement** — fleet role placement: the spec, its store, the host inventory and the drift report are built; actuation and attested capability requirements remain — [#1681](../../issues/1681) — blocked: see issue
- **measured-launch** — measured containers, the cluster manifest, provenance, default deny; one launch register and one implementation across the stack — DC: [#1346](../../issues/1346) — blocked: see issue
- **desktop-gui** — the Prompts page in the web UI — DC: [#806](../../issues/806) — blocked: see issue
- **go-sdk** — admin FIDO2 / PIV factor enrollment published in the SDK — DC: [#378](../../issues/378) — open
- **kms** — re-export go-xkms KMS; the own key store and backend router are removed — [#1321](../../pulls/1321) — blocked: held for approval
- **multi-tenancy** — `tenant barrier unseal-share` takes its share off argv — DC: [#488](../../issues/488) — blocked: see issue
- **multiprotocol-api** — go-qrdb's tenant and auth chain inherited on every transport — DC: [#1150](../../issues/1150), [#1141](../../issues/1141) — blocked: see issue
- **object-storage** — objects, buckets and multipart served through go-qrdb `tenant-object-storage` over go-objstore `object-catalog`; `pkg/catalog` removed; the Object storage navigation item after Dev complete — DC: [#1673](../../issues/1673) — blocked: go-qrdb `tenant-object-storage` (go-qrdb#2745) and go-objstore `object-catalog` (go-objstore#342) in the pinned tags
- **projects** — the project record serves the Software Factory on QuicBaaS — [milestone 2](../../milestone/2) — done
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
- **arm64-node-roles** — every node role go-trusted-platform's Raspberry Pi node runs served by the linux/arm64 build, with arm64 release artifacts and a CI job per role — DC: [#2611](../../issues/2611) — open
- **seed** — a signed seed brings a new cluster up with its cluster-wide settings, first tenants and automation principal — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **product-configuration** — go-quicbaas's keys declared once on its struct in the one configuration system; lower layers' keys under their owners' names; no loader, hand-bound environment name or settings store here — DC: [#3854](../../issues/3854), [docs/plans/3854.md](docs/plans/3854.md) — blocked: waits on go-xkms `product-configuration` and go-qrdb `stored-configuration`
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
- **native-descriptor** — the signed native descriptor as the tenant's stored desired state, converged, diffed and pruned through a kind registry, with no Kubernetes code in the build, driven by the `quicbaas` descriptor command — DC: [docs/native-descriptor/](docs/native-descriptor/) — open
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
- **fleet-node-enrolment** — a fleet node enrolled from a declared object over go-xkms's ACME, by its TPM or a single-use credential, whoever provisioned the machine, with no SSH — DC: [#3550](../../issues/3550), [docs/plans/3550.md](docs/plans/3550.md) — blocked: waits on `acme`, `iac-contract` and go-xkms `enrolment-admission-hook`, `enrolment-outcome-event`, `acme-binding-scope`, `acme-order-profile` and `enrolment-in-band`
- **node-link** — one QUIC link with mutual TLS 1.3 between a node and the members and between nodes of one tenant; the node dials; a node without standing is cut off — DC: [#3911](../../issues/3911), [docs/plans/3911.md](docs/plans/3911.md) — blocked: waits on go-qrdb `quic-link` and `attested-connection`, go-xkms `identity-standing` and `fleet-node-enrolment`
- **tls13-only** — TLS 1.3 only, from go-qrdb's constructor; the `min_version` field of the certificate API and the registry setting removed — DC: [#3912](../../issues/3912), [docs/plans/3912.md](docs/plans/3912.md) — blocked: waits on go-qrdb `tls13-only`
- **trusted-domains** — every DNS name a tenant configures is at or under one of its trusted domains, every use names its domain, and what is removed when a domain leaves a tenant — DC: [#3840](../../issues/3840) — blocked: waits on go-qrdb `tenant-login-routing` and go-xkms `domain-proof`
- **remote-qrdb** — one go-qrdb client, embedded or a dedicated go-qrdb cluster — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **remote-xkms** — one go-xkms client for every operation, embedded or a dedicated go-xkms cluster — DC: [docs/SPEC.md](docs/SPEC.md) — open
- **plugin-namespace** — the plugin namespaces reserved on every surface and guarded in both directions — DC: [#3555](../../issues/3555), [docs/plugin-namespace/](docs/plugin-namespace/) — open
- **plugin-manifest** — `plugin.yaml` and the signed package; a plugin is in process or sandboxed; a managed service and a plugin are one mechanism — DC: [#3556](../../issues/3556), [docs/plugin-manifest/](docs/plugin-manifest/) — blocked: waits on `services`, `native-descriptor`, `oci-registry`
- **plugin-capabilities** — installed by an operator, enabled per tenant; a default-deny grant bound as a role, a delegation and signed policy — DC: [#3559](../../issues/3559), [docs/plugin-capabilities/](docs/plugin-capabilities/), [docs/plans/3559.md](docs/plans/3559.md) — blocked: waits on `plugin-manifest`, `service-policy`
- **plugin-host** — the extension host: a plugin's surface served on every transport behind the one front door, over one channel inside its sandbox — DC: [#3557](../../issues/3557), [docs/plugin-host/](docs/plugin-host/), [docs/plans/3557.md](docs/plans/3557.md) — blocked: slice `host-package` waits on nothing; the rest waits on `plugin-manifest`, `plugin-namespace`, `container-runtime`, `unit-isolation`, `unit-identity`, `unit-supervision`, `system-units`
- **plugin-call-context** — a plugin acting for a user is held to the intersection of its grant and that user's permissions, in the tenant the host names — DC: [#3561](../../issues/3561), [docs/plugin-call-context/](docs/plugin-call-context/), [docs/plans/3561.md](docs/plans/3561.md) — blocked: waits on `plugin-host`, `plugin-capabilities`
- **plugin-kinds** — registered kinds served by the host from a closed schema, reconciled by the plugin — DC: [#3562](../../issues/3562), [docs/plugin-kinds/](docs/plugin-kinds/), [docs/plans/3562.md](docs/plans/3562.md) — blocked: waits on `native-descriptor`, `writer-class`, `iac-contract`, `plugin-host`
- **plugin-events** — change feeds per kind with resume, compaction recovery and a bounded window; a watch verb on every built-in kind — DC: [#3563](../../issues/3563), [docs/plugin-events/](docs/plugin-events/), [docs/plans/3563.md](docs/plans/3563.md) — blocked: waits on `plugin-kinds`, `plugin-capabilities`, `native-descriptor`, `iac-contract`
- **plugin-data** — a plugin's own storage namespaces and key ring in the enabling tenant — DC: [#3565](../../issues/3565), [docs/plugin-data/](docs/plugin-data/), [docs/plans/3565.md](docs/plans/3565.md) — blocked: waits on `plugin-capabilities`
- **plugin-lifecycle** — install, enable, configure, upgrade as a rollout with automatic return, disable, export by the host, remove and uninstall — DC: [#3566](../../issues/3566), [docs/plugin-lifecycle/](docs/plugin-lifecycle/), [docs/plans/3566.md](docs/plans/3566.md) — blocked: waits on `services`, `plugin-host`, `plugin-capabilities`, `plugin-admission`, `plugin-data`
- **plugin-admission** — publisher signature, transparency-log entry, provenance and isolation floor checked at install and launch — DC: [#3567](../../issues/3567), [docs/plugin-admission/](docs/plugin-admission/), [docs/plans/3567.md](docs/plans/3567.md) — blocked: waits on `plugin-manifest`, `service-policy`, `oci-registry`, `measured-launch`, `unit-isolation`
- **plugin-revocation** — a signed deny list enforced on every node, and a hold that disables a plugin for the whole deployment — DC: [#3569](../../issues/3569), [docs/plugin-revocation/](docs/plugin-revocation/), [docs/plans/3569.md](docs/plans/3569.md) — blocked: waits on `plugin-admission`, `plugin-lifecycle`
- **plugin-observability** — plugin logs, metrics, traces and audit records labelled by the host; health reported per plugin — DC: [#3570](../../issues/3570), [docs/plugin-observability/](docs/plugin-observability/), [docs/plans/3570.md](docs/plans/3570.md) — blocked: waits on `plugin-host`, `plugin-call-context`
- **plugin-kit** — `sdk/go/plugin` re-exporting go-qrdb's contract, the test harness, scaffolding and a reference plugin — DC: [#3571](../../issues/3571), [docs/plugin-kit/](docs/plugin-kit/) — blocked: waits on `plugin-manifest`, `plugin-namespace`
- **plugin-conformance** — one command checks a built package; the result is signed by its runner and bound to the digest; the admission policy says whose results count — DC: [#3572](../../issues/3572), [docs/plugin-conformance/](docs/plugin-conformance/), [docs/plans/3572.md](docs/plans/3572.md) — blocked: waits on `plugin-kit`, `plugin-admission`, `plugin-lifecycle`
- **plugin-catalog** — the list of installed and available packages with publisher, capabilities and conformance — DC: [#3573](../../issues/3573), [docs/plugin-catalog/](docs/plugin-catalog/) — blocked: waits on `plugin-admission`, `plugin-conformance`
- **plugin-commands** — plugin command tables rendered in the CLI, with no plugin code on the caller's machine — DC: [#3574](../../issues/3574), [docs/plugin-commands/](docs/plugin-commands/) — blocked: waits on `plugin-manifest`, `plugin-host`
- **plugin-metering** — declared usage dimensions recorded per tenant and handed to the usage-record seam — DC: [#3576](../../issues/3576), [docs/plugin-metering/](docs/plugin-metering/), [docs/plans/3576.md](docs/plans/3576.md) — blocked: waits on `plugin-manifest`, `plugin-host`, `plugin-call-context`
- **plugin-providers** — DNS-01 and notification providers supplied by a plugin, passing the built-in suite — DC: [#3577](../../issues/3577), [docs/plugin-providers/](docs/plugin-providers/) — blocked: waits on `plugin-host`, `plugin-capabilities`
- **dns** — the DNS service as a system unit: zones and records under a tenant's trusted domains, one provider per domain (`quicbaas.coredns` the default, API providers, `manual`) — DC: [#3841](../../issues/3841) — blocked: waits on `trusted-domains`, `system-units`, `plugin-providers`, `plugin-ingress` and `plugin-secrets`
- **plugin-secrets** — a plugin holds a handle to a secret; a control-plane member sends it in a request or a signature is made with it, and no plugin reads it — DC: [#3814](../../issues/3814), [docs/plugin-secrets/](docs/plugin-secrets/), [docs/plans/3814.md](docs/plans/3814.md) — blocked: waits on `plugin-host`, `plugin-capabilities`, `plugin-egress` and `plugin-data`
- **plugin-egress** — no network by default; outbound connections only to the hosts the manifest lists, the operator approved and, under a pattern, the tenant named — DC: [#3813](../../issues/3813), [docs/plugin-egress/](docs/plugin-egress/), [docs/plans/3813.md](docs/plans/3813.md) — blocked: waits on `plugin-manifest`, `plugin-host` and `plugin-capabilities`
- **plugin-ingress** — the host holds a plugin's listener on an approved address and port; the rate limit per client runs in the host — DC: [#3842](../../issues/3842) — blocked: waits on `plugin-manifest`, `plugin-host`, `plugin-capabilities`, `plugin-admission` and `service-policy`
- **unit-network** — on a node with no platform the node agent carries a unit's connections: service names, policy at every connection, exposure through the host's listener, outbound through the host's egress path — DC: [#3845](../../issues/3845) — blocked: waits on `container-runtime`, `service-policy`, `service-registry`, `native-descriptor`, `plugin-ingress`, `plugin-egress`, `trusted-domains` and `node-link`
- **plugin-ui** — a plugin's own web app on its own origin, shown in a sandboxed frame over a fixed bridge — DC: [#3815](../../issues/3815), [docs/plugin-ui/](docs/plugin-ui/) — blocked: waits on `plugin-host` and `plugin-call-context`
- **distribution-plugins** — a distribution's in-process plugins from one lock file; the binary reports the set — DC: [#3810](../../issues/3810) — blocked: waits on go-qrdb `plugin-lock`, `plugin-contract` and `feature-data-manifest`
- **extract-agents** — the agent base leaves core for `plugin-quicbaas-agents` — DC: [#3811](../../issues/3811) — blocked: waits on `distribution-plugins`
- **extract-software-factory** — the software factory leaves core for `plugin-quicbaas-software-factory` — DC: [#3812](../../issues/3812) — blocked: waits on `extract-agents`
- **extract-okta** — Okta leaves core as the first installed package, `plugin-quicbaas-okta` — DC: [#3816](../../issues/3816) — blocked: waits on `identity-provider`, `plugin-host`, `plugin-admission` and `plugin-lifecycle`
- **extract-signal** — the Signal bridge leaves core for `plugin-quicbaas-signal` — DC: [#3817](../../issues/3817) — blocked: waits on `distribution-plugins`
- **extract-websocket** — the WebSocket bridges leave core for `plugin-quicbaas-websocket` — DC: [#3818](../../issues/3818) — blocked: waits on `distribution-plugins`
- **extract-inference-backends** — the Ollama and OpenVINO backends leave core for their own plugin repositories — DC: [#3819](../../issues/3819) — blocked: waits on `distribution-plugins`
- **transparency-log** — go-quicbaas's records appended to go-xkms's transparency log through `sdk/go` — DC: [#1341](../../issues/1341) — blocked: waits on go-xkms's transparency log
- **release-signing-key** — the tenant release signing key as the default signer of images and CoRIM, with a key named per repository, re-exported through `sdk/go` — DC: [#1834](../../issues/1834) — blocked: waits on go-xkms#1697
- **devices** — the go-xkms device permission family and the tenant-scoped paired-device registry re-exported through the mounted xkms module; no device permission or registry of go-quicbaas's own — [docs/SPEC.md](docs/SPEC.md) — blocked: code lands after the release candidate
- **unified-login** — one implementation per sign-in method and one session authority per node; the pins move to the go-qrdb and go-xkms releases with the ceremony — [#3768](../../issues/3768) — blocked: waits on #3027 and the go-qrdb and go-xkms releases
- **sdlc-entity-stores** — the SDLC module's records behind go-qrdb's `GenericDAO`, with guarded writes that hold across nodes — [#2783](../../issues/2783) — blocked: waits on the pin move and go-qrdb `tenant-dao-opener`
- **orchestration-entity-stores** — the orchestration records behind go-qrdb's `GenericDAO`, each in its tenant's store — [#2762](../../issues/2762) — blocked: waits on the pin move and go-qrdb `tenant-dao-opener`
- **engine-profiles** — the engine carries profiles and the SDLC is the first; a server without it serves no SDLC surface — [#2694](../../issues/2694) — blocked: after the factory milestone
- **ca-issuing-hierarchy** — the root signs intermediates only; a platform intermediate issues leaves and a sibling EK issuer issues EK certificates — [#3410](../../issues/3410) — blocked: waits on row `composition`
- **vtpm-reexport** — the go-xkms vTPM verbs on the six transports; results carry the anchor class and policy can refuse the weaker ones — [#3417](../../issues/3417) — blocked: waits on the go-xkms vTPM rows
- **dice-root-class** — an attestation result anchored by a verified DICE chain names the DICE root class, for go-trusted-platform — [#2611](../../issues/2611) — blocked: waits on the go-xkms row that adds the DICE root type
- **failover-fencing** — after a promotion every store and unit start refuses the previous fencing epoch — [#3373](../../issues/3373) — blocked: after dev complete; waits on go-qrdb `async-replica`
- **identity-provider** — the identity provider contract; Okta behind it, still in core — DC: [#3808](../../issues/3808), [docs/identity-provider/](docs/identity-provider/) — blocked: waits on go-qrdb `idp-role-mapping`
- **reproducible-builds** — two builds of one commit are byte-identical; CI builds twice and compares — DC: [#3809](../../issues/3809) — open
- **identity-refactor** — the identity surface layered over go-qrdb's primitives; authentication on UI routes — DC: [#1666](../../issues/1666) — open
- **agents** — users create their own agents, any name, each with its account and model — DC: [#2471](../../issues/2471) — open
- **project-agents** — a new software-factory project chooses its agents and accounts, reusing an existing agent or creating a project-specific one — DC: [#2472](../../issues/2472) — open
- **ai-native-sdlc** — the AI-native SDLC built in: managed settings, OpenTelemetry session export, weekly security scans and a first responder, notifying over Signal (preferred) and Slack — DC: [#2463](../../issues/2463) — open

## Future
- **websocket** — the WebSocket server mounted on a listener — [docs/websocket/api.md](docs/websocket/api.md) — open
- **tenant-agent** — a Tenant Agent: a tenant-level agent that works as the coordinator for its tenant; configuring a tenant creates its default Tenant Agent on its provider's default account — [milestone 2](../../milestone/2) — open
- **provider-accounts** — one default model-provider account per frontier provider (Anthropic and OpenAI now, more later), its credential set at first login and never shown again — [#2470](../../issues/2470) — open
- **agent-sessions** — session-only options at session start: reasoning effort, context window size and similar — [#2473](../../issues/2473) — open

## Dependencies
- Up, pinned to release tags (`make check-library-pins`): go-xkms v0.49.0-alpha (the release without a firmware dependency is needed, [#1185](../../issues/1185)), go-qrdb v0.30.1-alpha, go-quicraft v0.15.0-alpha (indirect), go-signal v0.2.0-alpha (a `pkg/*` import), go-libsignal v0.2.0-alpha, go-objstore v0.3.0-alpha (a direct require: go-objstore owns all object storage and go-quicbaas re-exports it; buckets and multipart wait on go-objstore #89 and #90), go-enclave v0.6.1-alpha, go-auth v0.4.0-alpha, go-codec v1.4.0; the latest go-qrdb and go-xkms, embedded and remote: [#2370](../../issues/2370). Down: go-trusted-platform and go-recountly
- Seam waits on go-qrdb#1128: the compliance-mode switch, read through sdk/go, that the iam row's SO separation of duties follows
- Seam waits on go-xkms#1697: the per-repository signing-key binding, tenant release key by default, that the release-signing-key row re-exports
- Standards watch: draft-ietf-oauth-v2-1 (The OAuth 2.1 Authorization Framework), pinned at revision -16, implemented by `pkg/iam` ([copy and index](docs/reference/README.md))
- Standards watch: draft-ietf-webtrans-http3 (WebTransport over HTTP/3), pinned at revision -16, for the server endpoint and the sdk/typescript QUIC client (#1534) ([copy and index](docs/reference/README.md))
