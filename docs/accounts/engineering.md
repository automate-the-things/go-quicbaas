# Accounts — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Exported surface, invariants, errors, configuration, tests and known gaps. Feature folder: `docs/accounts/`. Conflicts with this document are defects.

The design is in [architecture.md](architecture.md). This page is the
contract a change has to keep. All code is in `pkg/orchestration` unless a path
says otherwise.

## Exported surface

### Account pool

| Symbol | File | Notes |
| --- | --- | --- |
| `Account`, `AccountStatus`, `AccountRefreshPolicy` | `account_types.go` | Metadata only; no credential field. `MarshalJSON` adds the derived `credential_health`. |
| `AccountCredential` | `account_types.go` | The envelope. `Generation` names the copy. |
| `AccountCredentialExpiryWarning` | `account_types.go` | 24h: the `expiring` health threshold |
| `AccountStore`, `UpdateIfUnchanged` | `account_store.go` | Compare-and-swap writes; five re-apply attempts in the service |
| `AccountSecretStore` | `account_secret_store.go` | `Replace` stamps the generation |
| `AccountResolver`, `ResolvedAccountCredential` | `account_resolver.go` | `maxClaimAttempts` = 8 |
| `AccountStrategyRegistry`, `NewBalancedAccountStrategyRegistry` | `account_strategy.go` | `least_usage` (default), `static` |
| `AccountSessionReserver`, `NewAccountSessionCounter` | `account_balancing.go` | `AccountSessionReservationTTL` 15m, `AccountCredentialExpiryBuffer` 2m |
| `AccountTokenManager`, `RegisterOAuthRefreshers`, `WithAccountProviders` | `account_refresher.go` | Single-flight renewal per tenant and account |
| `OAuth2TokenRefresher` | `account_refresher_oauth2.go` | RFC 6749 §6 |
| `AccountCredentialLeaser`, `AccountDeliveryGrantor`, `DefaultAccountDeliveryTTL` | `account_lease.go` | 1h |
| `AccountLimitClassifier`, `DefaultAccountLimitBackoff`, `MaxAccountLimitBackoff` | `account_limit_classifier.go` | 5h, 24h |
| `TurnAccountAuthRejectedError` | `account_auth_rejection.go` | |
| `RotateSessionAccount` | `orchestrator_account_rotation.go` | |
| `SessionRecord.CanRotateAccount`, `OpenAccountSegment` | `session_store.go` | |
| `reportAccountPoolExhausted` | `account_pool_exhaustion.go` | Audit, metric, log |
| `service.AccountService` | `pkg/service/account_service.go` | Tenant-enforced CRUD, release, reservations |
| `service.NewAccountSecretResolver` | `pkg/service/account_secret_ref.go` | Resolves in the account's tenant |
| `materialize` | `pkg/service/account_materialize.go` | The release verb's body |
| `fleet.NewAccountPool` | `pkg/fleet/account_pool.go` | The daemon's resolver |

### Spend and cost

| Symbol | File | Notes |
| --- | --- | --- |
| `ConsumptionLedger`, `ConsumptionEntry` | `account_ledger.go` | Guarded-create writes; `SpendUnattributed` is `-` |
| `AccountSpendPolicy` | `account_spend_policy.go` | `Quota`, `Breaker` |
| `SpendLimits`, `QuotaWindow`, `QuotaAuthority` | `account_quota.go` | Sliding windows |
| `BreakerPolicy` | `account_breaker.go` | |
| `SpendAuthority` | `account_spend_authority.go` | `spendProbeTTL` 1m |
| `TenantSpendPolicy`, `TenantSpendPolicyStore` | `tenant_spend_policy.go` | `orch/spendpolicy/{tenant}` |
| `ScopeSpendReader`, `NewScopeSpendAdmission`, `WithScopeSpendReporting` | `admission_spend.go` | |
| `AdmissionAxisProjectSpend`, `AdmissionAxisTenantSpend` | `admission_spend.go` | `project_spend`, `tenant_spend` |
| `PriceBook` | `price_book.go` | `Stamp`, `Lists` |
| `AccountBilling`, `FeeShare` | `account_billing.go` | 30.436875-day month |
| `CostSettings` | `cost_settings.go` | `orch/costsettings/{tenant}` |
| `ReadSpendReport` | `spend_report.go` | |
| `config.PricingConfig` | `pkg/config/pricing.go` | |

### Job admission

| Symbol | File | Notes |
| --- | --- | --- |
| `JobLease`, `DefaultJobLeaseTTL` | `job_lease.go` | 90s |
| `CountsAgainstBudget`, `HoldsSlot`, `HoldsWorker`, `ClaimsWorker` | `job_lease.go` | |
| `NewTransactionJobLeaseStore`, `NewProcessJobLeaseStore`, `NewProjectCapacityJobLeaseStore` | `job_lease.go` | |
| `JobLeaseStore.Rebudget` | `job_lease.go` (project and fleet), `job_lease_backend_capacity.go` (backend) | |
| `CountLiveJobLeases` | `task_dispatcher.go` | A budget count |
| `JobRun.Park` | `job_run.go` | |
| `operatorFaultClasses`, `OperatorFaultClass`, `ParkAwaitsAnAnswer` | `task_attempt.go` | |
| `resolverFaultClasses` | `task_attempt.go` | |
| `DefaultAttemptBudget`, `MaxConsecutiveEnvironmentFaults` | `task_attempt.go` | Both 3 |
| `Task.ChargedAttempts`, `Task.BudgetExhausted`, `Task.AttemptHistory` | `task_attempt.go` | |
| `NewJobReaper` | `job_reaper.go` | |
| `NewJobStallDetector`, `DefaultJobIdleThresholds`, `JobIdleThresholdsFrom` | `job_stall.go` | |
| `KnownJobStates` | `job_runner.go` | |
| `DefaultShutdownDrainTimeout` | `shutdown.go` | 10s |

## Invariants

A change that breaks one of these is a defect, whatever its tests say.

**Credentials**

1. No response other than the release verb's carries credential material. No
   lease, log line or audit event carries any field of `AccountCredential`.
2. A spawn RPC to a fleet node never carries a credential; it carries selectors.
3. The released envelope carries no refresh token, token endpoint or client id.
4. A secret reference resolves in the account's own tenant, never the caller's.
5. A referenced account is `refresh_policy: none`; its release is `single_use`;
   `rotate` on it is refused.
6. A failed secret read never exposes the secrets service's error, through the
   message or the error chain.
7. The daemon never persists a released credential.
8. A release without a lease manager wired is the only unleased release.
   Otherwise a release that cannot obtain a grant fails.

**Records**

9. Every write of an existing account record is a compare-and-swap against the
   bytes read. A store without compare-and-swap is refused.
10. `Account.Default` is derived from the scope pointer and never stored.
11. `defaultMu` is a leaf lock.
12. Deleting the default promotes nobody.
13. No automatic stamp replaces `revoked`.

**Selection and spend**

14. The session cap is applied before the tenant-wide fallback decision.
15. A resolution that selects an account reserves on it.
16. Spend is checked before the credential is resolved on both release paths.
17. Every spend reader fails closed with an error, never with an admit and never
    with a refusal.
18. An unconfigured spend policy is unmetered; an unknown model is unpriced; an
    unconfigured billing mode is unknown. None of them is zero.
19. The ledger is append-only except for late pricing, which prices and never
    re-prices.
20. Quota planes are written before the attribution plane.

**Job admission**

21. No job side effect happens before its lease is acquired.
22. A task-bound job keeps its lease until `concludeAttempt` has written the
    task.
23. A task accepts a conclusion only from the job named in `SpawnedJobID`.
24. An unrecognized fault class or terminal reason is charged.
25. The shutdown drain never cancels the loops it waits for.

## Errors

Every error is a typed struct with a sentinel reachable through `errors.Is`.

**Transport mapping.** REST maps service errors in `accountErrorStatus`
(`pkg/api/rest/handlers_account.go`) and gRPC in `convertAccountError`
(`pkg/api/grpc/server_account.go`):

| Error | REST | gRPC |
| --- | --- | --- |
| `service.AccountNotFoundError` | 404 | `NotFound` |
| `service.AccountInvalidError` (every write-time validation failure); a refused list parameter (`ErrPageParamInvalid`, `ErrPageSortFieldUnknown`) | 400 | `InvalidArgument` |
| `AccountSessionCountChangedError` (`ErrAccountSessionCountChanged`) | 412 | `Aborted` |
| `AccountsSaturatedError` (`ErrAccountsSaturated`) | 409 | `ResourceExhausted` |
| `service.AccountNotReleasableError` (revoked, errored or held account) | 409 | `FailedPrecondition` |
| `AccountSecretRefUnresolvedError` | 409, `fault_class: credential_not_found` | `FailedPrecondition` |
| `lease.LeaseRevokedError` (a revoked delivery grant presented) | 409 | `FailedPrecondition` |
| `AccountQuotaExhaustedError` (a spent spend window) | 409 | `ResourceExhausted` |
| `AccountBreakerOpenError`, `AccountBreakerTrialHeldError` | 409 | `Unavailable` |
| `AccountLimitedError` | 409 | `FailedPrecondition` |
| `AccountSpendUnknownVerdictError`, `SpendAuthorityConfigError` (the spend authority cannot decide) | 503 | `Unavailable` |
| `service.AccountProjectScopeError`, `ErrAccountTenantScope`, `tenantctx.MissingTenantError` (the caller carries no tenant) | 403 | `PermissionDenied` |
| `AccountVersionConflictError` (`ErrAccountVersionConflict`), including an overtaken rotation | 409 | `Aborted` |
| `service.AccountUsageTrackerNotConfiguredError`, `AccountTokenManagerNotConfiguredError`, `AccountSessionReserverNotConfiguredError`, `AccountSecretResolverNotConfiguredError` | 503 | `Unavailable` |
| Anything else | 500 | `Internal` |

**Write-time validation** (all surface as `AccountInvalidError`, with the
domain sentinel reachable through `errors.Is`):
`AccountRefreshTokenRequiredError` (an `oauth2` account with no refresh token),
`AccountProviderEndpointUnresolvedError` (no token endpoint from the account or
its provider), `AccountStaticTokenRefreshableError` (a `none` account carrying a
refresh token), `AccountCredentialEmptyError` (a `none` account whose credential
holds no `access_token`, `env` or `files`: nothing a spawn could use; on rotate
this also stops an empty envelope from erasing the stored one),
`AccountCredentialModeInvalidError` (an unknown refresh policy).

**Resolution errors** surface on the spawn path as fault classes, not
transport statuses:

| Error | Fault class | Accounting |
| --- | --- | --- |
| `NoAccountAvailableError` | `no_provider_account` | Refunded, blocked |
| `AccountRefresherNotConfiguredError` | `account_refresher_missing` | Refunded, blocked |
| `AccountSecretRefUnresolvedError` (`ErrAccountCredentialNotFound`) | `account_credential_missing` | Refunded, blocked; the account goes to `error` |
| `AccountsCoolingDownError` (`account_errors.go`) | `accounts_cooling_down` | Refunded, requeued at `AvailableAt` |
| `AccountsSaturatedError` | `accounts_saturated` | Refunded, requeued |
| `AccountsSpentError` | `accounts_spent` | Refunded, requeued at `AvailableAt` |
| `AccountLimitedError`, `TurnAccountLimitedError` | `account_limited` | Refunded, requeued |
| `TurnAccountAuthRejectedError` (`ErrAccountAuthRejected`) | `account_auth_rejected` | Refunded, requeued; the account goes to `error` |
| `AccountQuotaExhaustedError` | `account_quota_exhausted` | Requeued until the window frees |
| `AccountBreakerOpenError`, `AccountBreakerTrialHeldError` | `account_breaker_tripped` | Requeued |
| `AgentSpendExhaustedError` | — | Refused at spawn for a named Agent |
| `AccountSessionCountError`, `AccountCredentialExpiringError`, `AccountLeaseScopeError`, `AccountCredentialSourceChangedError` | — | Fail the resolution or write |

**Admission** (`admission_spend.go`): `AdmissionConfigError` (nil quota or
tenants store, or a project with no tenant), `AdmissionUndecidableError` (a
spend policy or window that could not be read).

**Job admission**: `JobLeaseError` (`ErrJobLeaseInvalidInput`,
`ErrJobLeaseUnreadable`, `ErrJobLeaseSubjectMismatch`, `ErrJobLeaseBackend`),
`JobLeaseTakenError`, `JobSupersededError`,
`JobLeaseNotFoundError`, `ProjectCapacityExceededError` (`job_lease.go`, also a refused
`Rebudget`, on which the job waits), `FleetCapacityExceededError`
(`ErrFleetCapacityExceeded`), `AttemptConcludedError`, `JobStalledError`,
`JobIdleThresholdError`, `DrainTimeoutError` (`ErrDrainTimeout`),
`ServiceShuttingDownError` (`ErrServiceShuttingDown`), `StoreClosedError`
(`ErrStoreClosed`).

## Configuration

All keys are under `orchestration` in `quicbaas.yaml` (`pkg/config/config.go`).

```yaml
orchestration:
  account_delivery_ttl: 1h  # delivery-lease backstop
  account_providers:
    - name: claude
      override: true              # required to override a built-in
      token_endpoint: https://auth.example.com/v1/oauth/token
      client_id: <client-id>
    - name: acme-llm              # a provider QuicBaaS does not ship
      display_name: ACME LLM
      token_endpoint: https://id.acme.example/oauth2/token
      access_token_env_key: ACME_LLM_TOKEN
      scopes: [inference]
  reap_lease_ttl: 90s  # 0 = default
  idle_thresholds:  # 0 = default, negative = do not watch
    executing: 3h
    reviewing: 30m
  pricing:  # config.PricingConfig
    version: "v1"                 # required once any model is priced
    models:
      - model: claude-opus-4-5-20251101
        aliases: [claude-opus-4-5]
        provider: anthropic
        input_per_mtok: 5.00
        output_per_mtok: 25.00
        cache_read_per_mtok: 0.50
        cache_write_per_mtok: 6.25
      - model: qwen3-8b
        engine: openvino          # engine-specific beats the generic entry
        provider: local
        power_watts: 12
    electricity_price_per_kwh: 0.12  # default 0.12
    engine_power_watts:
      ollama: 250
    engine_devices:  # no default binding
      ollama: gpu
      openvino: npu
    telemetry_retention: 336h  # 14 days, zero is the default
    tenants:
      acme:
        electricity_price_per_kwh: 0.30
        models:
          - {model: claude-opus-4-5-20251101, provider: anthropic, input_per_mtok: 4, output_per_mtok: 20}
```

**Provider validation** (`config.Validator`) rejects an empty name, a duplicate
name, a name that shadows a built-in without `override: true`, `override: true`
on a name that is not built in, a token endpoint that is relative, not `https`
or has no host, and a custom provider that declares no defaults.

**Thresholds.** An `idle_thresholds` key that is not a state in
`KnownJobStates()` is refused at config validation and again at wiring.

**Pricing.** A malformed table fails startup. Names match exactly, plus
aliases.

The runtime cost settings and the tenant spend policy are not configuration;
they are KV records set through the API ([api.md](api.md)).

## Metrics

| Metric | Labels |
| --- | --- |
| `quicbaas_orch_account_pool_exhausted_total` (`pkg/metrics/metrics.go`) | `tenant`, `provider`, `reason` (`cooling_down`, `saturated`, `spent`, …) |
| `quicbaas_orch_account_limit_holds_total` | `tenant`, `provider` |
| `quicbaas_orch_account_refresh_stamp_failures_total` | `tenant`, `outcome` |
| `quicbaas_factory_tokens_total` | `tenant`, `project`, `kind`, `provider`, `backend`, `model`, `direction` (`input`, `output`, `cache_read`, `cache_write`) |
| `quicbaas_factory_cost_micros_total` | the same, with `basis` = `equivalent` or `billed` |
| `quicbaas_factory_spend_deferrals_total` | `tenant`, `project`, `axis` (`project_spend`, `tenant_spend`), `reason` (`token_limit`, `cost_limit`, `provider_hold`; any other quota reason, empty or `within_limits` is `other`), counted when a deferral starts or changes |

Every label is bounded. `model` is a name the price table lists (aliases
included, `PriceBook.Lists`) or `other`. `provider` is a vendor the table names,
`local` or `unknown`. `project` and `kind` are `none` for a turn with neither.
Host, agent, job, task and session are never labels; they are on the ledger
entry and in the spend report. The token and cost counters are incremented
after the ledger holds the turn, so the metrics and the spend report sum the
same turns.

## Wiring

`pkg/server/lifecycle_orchestration.go`:

- builds the account store, secret store, provider registry, token manager,
  OAuth refreshers, resolver and strategy registry, and hands the same token
  manager to `service.AccountService`;
- builds the ledger over the tenant-routed orchestration KV, so entries live
  inside the owning tenant's barrier, and attaches the spend authority to both
  release paths (`WithSpendAuthority` on the resolver, `SetSpendAuthority` on
  the account service) and to every turn (`SetSpendAuthority` on the agent
  service, asked in `runPromptTurn`);
- wires the scope spend reader into admission;
- selects the job lease store, starts the sweep goroutine and registers the
  drain step.

`pkg/server/ledger_pricing.go` registers the `ledger.pricing` system job
(`pkg/scheduler/handlers/ledger_pricing.go`).

The control plane attaches the resolver and the credential leaser to the
`claude`, `codex` and `opencode` backends with `attachAccountResolver`
(`pkg/server/lifecycle_account_backends.go`). `codex` is the server-local
`CodexExecBackend`: it folds an environment credential into the session and
names a file credential's `.codex` directory through `CODEX_HOME`.

On a worker, `cmd/quicbaas/fleet_serve.go` composes the resolver with
`fleet.NewAccountPool` and attaches it with `Runtime.SetAccountResolver` to
every backend that can draw an account, ACP or codex exec. The embedded fleet
node's codex gets it the same way.

## Tests

| Area | Tests |
| --- | --- |
| Store, defaults, locking | `pkg/orchestration/account_store*_test.go`, including `TestAccountStore_SetDefault_ConcurrentMutualDisplacement_DoesNotDeadlock` |
| End-to-end pool | `pkg/orchestration/account_spawn_e2e_test.go`: `TestAccountPool_Anthropic_StaticToken_EndToEnd`, `TestAccountPool_OpenAI_StaticToken_EndToEnd`, `TestAccountPool_OAuthRefresh_EndToEnd` (against a live local token endpoint) |
| Provider registry | `TestBuiltinAccountProviders_*`: fails if a vendor endpoint or client id is hardcoded |
| Codex exec backend | `pkg/orchestration/codex_exec_backend_account_test.go`: `TestCodexExecBackend_Spawn_*` (pinned env account, file account and `CODEX_HOME`, fail-closed, no account available, env conflicts); `TestAttachAccountResolver_ReachesCodexAndACP`; `TestRuntime_SetAccountResolverReachesCodexExec` |
| Delivery leases | `TestAccountCredentialLeaser_NoSecretInLeaseOrAudit` |
| Release verb | `TestMaterialize_AuditNamesTheGrantAndNeverTheCredential` |
| REST | `pkg/api/rest/handlers_account*_test.go` |
| gRPC | `pkg/api/grpc/server_account*_test.go` |
| MCP | `pkg/api/mcp/account_tools*_test.go` |
| Embedded | `sdk/go/transport/embedded/handlers_account*_test.go` |
| SDK transports | `sdk/go/transport/{rest,grpc,mcp}/account_handler_test.go`, `sdk/go/client/account/client_test.go` |
| CLI | `cmd/quicbaas/account_test.go` |
| Integration | `test/integration/cli/account_test.go`, `test/integration/fleet_enrollment/account_release_test.go` |

Run the unit tests of a package with
`make test-unit GO_TEST_PKGS="./pkg/orchestration/..."`, and the CLI integration
tests on every transport with `make integration-test-account`.

## Known gaps

Each item is a defect or limitation in the code, recorded here rather than
fixed in a docs change.

1. **Two code comments cite a missing document.** `account.proto` and
   `pkg/permission/permission.go` point at
   `docs/agent-orchestration/accounts.md`, which does not exist. The page is
   now [architecture.md](architecture.md#the-release-verb).
2. **The reservation table is per control-plane node.** It lives in process
   memory, so `max_concurrent_sessions` holds per node in a deployment with
   more than one control-plane node.
3. **No inbox reason for an exhausted pool.** Exhaustion is audited, counted
   and logged, but the attention inbox has no `account_pool_exhausted` reason.
4. **Usage needs orchestration.** `GetAccountUsage` answers 503
   (`AccountUsageTrackerNotConfiguredError`) when orchestration is disabled,
   although the account CRUD verbs work.
5. **Limit detection falls back to a text heuristic** when the CLI emits no
   structured signal. QuicBaaS does not sit between the CLI and the provider.
6. **No interactive OAuth enrollment, and no vendor endpoint or client id is
   shipped.** `oauth2` renewal needs both values supplied by the operator.
7. **Telemetry retention is not enforced by the engine.** The retention policy
   is set on every `fleet.device.*` series, but the time-series engine stores
   it without expiring points.
8. **TypeScript SDK gaps.** `AccountsClient` (`accounts.ts`) has no
   materialize, reserve or release. The gRPC-Web, QUIC and Unix-socket
   TypeScript transports do not implement rotate-account, the spend report,
   the spend policy and cost settings. The Wails transport does not implement
   rotate-account. Only REST and MCP implement all of them.
