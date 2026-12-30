# State backend API

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-26
> Conflicts with this document are defects. Fix them here first.

REST only: the client is the stock OpenTofu `http` backend, which speaks HTTP and nothing else. There is no gRPC, QUIC, MCP, Unix, SDK or CLI surface.

## Routes

All five methods are on `/api/v1/state/{name}`. A name is 1 to 128 characters of `A-Z a-z 0-9 . _ -` and starts with a letter or a digit.

| Method | Permission | Body | Effect |
|---|---|---|---|
| GET | `objstore:get` | none | Returns the stored state, byte for byte |
| POST | `objstore:put` | the state | Stores the state; `?ID=` names the lock the caller holds |
| DELETE | `objstore:delete` | none | Removes the state; `?ID=` as for POST; an absent state answers 200 |
| LOCK | `objstore:put` | lock info | Takes the state's lock |
| UNLOCK | `objstore:put` | lock info, or none | Releases the lock whose `ID` the body names. With an empty body (`tofu force-unlock`), releases the lock the state holds, whoever took it |

While a state is locked, a POST or DELETE is admitted only with the holder's lock id. While it is not locked, one that names no lock id is admitted.

Lock info is the JSON object OpenTofu sends: `ID` (required), `Operation`, `Info`, `Who`, `Version`, `Created` and `Path`.

The OpenAPI document lists LOCK and UNLOCK under the extension keys `x-quicbaas-lock` and `x-quicbaas-unlock`, because OpenAPI 3.0 has no operation for them.

## Authentication and tenant

- The client must present a certificate that the listener verified. A request without one is refused, whatever other credential it carries: a valid bearer token without a certificate answers 403.
- The tenant is the authenticated principal's. No header, parameter or name selects another one: two tenants' states of one name are two states with two locks.

## Answers

| Status | When |
|---|---|
| 200 | The operation took effect; GET returns the state |
| 400 | The name is malformed, or the lock info is not a JSON object with an `ID`, or it is larger than 64 KiB. Only an `UNLOCK` may have an empty body |
| 401, 403 | The caller is not authenticated, presents no verified client certificate, has no tenant, or lacks the permission |
| 404 | GET: no state is stored under the name |
| 409 | The named lock is not held, or an `UNLOCK` with an empty body finds no lock held |
| 413 | The state is larger than 64 MiB, or than the server's upload body limit when that is lower |
| 423 | Another lock is held; the body is the holder's lock info |
| 503 | The backend is not running on this node, the node is shutting down, or the write guard was busy or lost. A client may retry; a write cut short can still have taken effect, so read the state first |
| 500 | Any other failure. The body holds only the status text; the node's log holds the cause |
