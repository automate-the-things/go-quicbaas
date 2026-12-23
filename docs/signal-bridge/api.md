# Signal Bridge — API

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Exposed surface. Feature folder: `docs/signal-bridge/`.

The feature adds no server endpoint and no permission.

| Capability | Go form (`pkg/signal`) | REST, gRPC, QUIC, MCP, Unix, SDK |
|---|---|---|
| Register, get, delete an account | `RegisterAccount`, `GetAccount`, `DeleteAccount` | `MISSING` |
| Send and fetch messages | `SendMessage`, `GetMessages` | `MISSING` |
| Store and fetch pre-keys | `StorePreKeys`, `GetPreKeys` | `MISSING` |
| Provision, deprovision, read a tenant | `ProvisionTenant`, `DeprovisionTenant`, `GetTenantConfig` | `MISSING` |
| Start and stop | `Start`, `Stop` | `MISSING` |

The bot calls the existing orchestrator service through the Go SDK; see
[engineering.md](engineering.md).

## Constructors

```go
func NewSignalService(
    kvClient qrdbtransport.KVClient,
    txnClient qrdbtransport.TransactionClient,
    log *logger.Logger,
    cfg *SignalConfig,
) SignalService

func NewEventBridge(ms messaging.Service, log *logger.Logger) *EventBridge
```

`txnClient` must belong to the same go-qrdb database as `kvClient`. Without it
every account, message and key operation fails with `ErrNoTransactions`.

## Behavior

- Account, message and key methods act in the tenant bound to the context. The
  tenant methods take the tenant ID as an argument.
- `RegisterAccount` counts the tenant's accounts first and creates the account
  with an Ed25519 identity key and a signed pre-key. The service does not keep
  the private keys.
- `SendMessage` stores the envelope as given. The caller encrypts the content.
- `GetPreKeys` consumes one one-time pre-key. If that fails for any reason other
  than an empty supply, the call fails.
- `DeprovisionTenant` removes the configuration only; accounts, messages and
  keys stay in the store.
- `Start` loads the tenant configurations, or does nothing when
  `SignalConfig.Enabled` is false. `Stop` only logs.

## Errors

| Error | Condition |
|---|---|
| `SignalNotEnabledError` | Signal is disabled globally or for the tenant |
| `TenantNotFoundError` | No tenant in the context, or the tenant is not provisioned |
| `TenantAlreadyProvisionedError` | `ProvisionTenant` on a provisioned tenant |
| `AccountQuotaExceededError` | The tenant has `MaxAccounts` accounts |
| `InvalidConfigError` | Empty tenant ID or invalid tenant configuration |
| `KeyGenerationError` | A key pair could not be generated |
| `ErrNoTransactions` | No transaction client |
