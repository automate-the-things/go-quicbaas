# State backend engineering

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-26
> Conflicts with this document are defects. Fix them here first.

## Parts

| Part | Role |
|---|---|
| `pkg/statebackend` | The protocol handler, the lock and the write guard |
| `pkg/api/rest` `HandleStateBackend` | The route: refuses a request without a verified client certificate, then calls the handler the node set |
| `pkg/server` `lifecycle_statebackend.go` | Builds the handler over the node's object-storage service and its catalog's KV |
| `pkg/server` `stateBackendGate` | Stops the backend before the catalog closes |

go-qrdb's unified REST server authenticates the client and authorizes the route's permission before `HandleStateBackend` runs.

## The state

The state `{name}` is the object `_tfstate:{name}` of its tenant. The object-storage service refuses every write to that keyspace that does not come from the state backend; reads stay open to callers with `objstore:get`.

At-rest protection is the object store's. Its algorithms are identified parameters per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); the endpoint adds none and fixes none.

## The lock

The lock is the record `statebackend/lock/{tenant}/{name}` in the KV of the object catalog, which is go-qrdb's. LOCK inserts it only if it is absent, and UNLOCK deletes it only if it still holds the bytes that were read. An UNLOCK that names an id deletes only that lock; one with an empty body, which `tofu force-unlock` sends, deletes the lock that is held, whoever took it. The store arbitrates, so of two concurrent applies one holds the lock, whichever nodes they call.

## The write guard

A lock check followed by a write would leave a gap in which another apply could take the lock. Every POST, DELETE, LOCK and UNLOCK therefore runs under a second record, `statebackend/guard/{tenant}/{name}`, which holds a random token and an expiry.

- The guard's record is a condition of the catalog transaction itself. A write whose guard was lost commits nothing and answers 503. Lock changes carry the same condition.
- A POST reads its whole body before it takes the guard, so a slow upload holds up nobody.
- The conditions need go-qrdb's transaction plane. A standalone node without it refuses guarded operations with 503 instead of running them unguarded.

| Limit | Value |
|---|---|
| Guard expiry | 2 minutes |
| Work under a guard | 1 minute |
| Wait for a busy guard | 30 seconds |
| Release of a guard | 5 seconds |
| State | 64 MiB |
| Lock info | 64 KiB |

## Shutdown

The REST listeners outlive the catalog on shutdown. Before the catalog manager closes, the gate refuses new state requests with 503 and lets those in flight finish for up to 5 seconds. It then cancels the rest and waits up to 10 seconds more. A canceled request takes no guard, so it takes no lock.

## Known limits

- States that an earlier build stored as `tfstate:{name}` are not served. `statebackend.MigrateLegacyStates` moves the ones an operator names; no command calls it.
- There is no state history and no workspace listing.

## Tests

- `pkg/statebackend`: the protocol, the lock and the guard, over a memory KV
- `pkg/api/rest` (`TestStateBackendRoutes_*`): permissions, dispatch and the certificate requirement
- `pkg/server` (`TestStateBackend*`): the wiring through `buildRESTServer`, a real catalog and the shutdown gate
- `make integration-test-state-backend`: the stock `tofu` binary against a real cluster over mutual TLS. It covers apply, lock contention, force-unlock, delete, a caller without a certificate and another tenant
