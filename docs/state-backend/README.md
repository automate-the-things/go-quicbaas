# State backend

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-26
> Conflicts with this document are defects. Fix them here first.

## Scope

One go-quicbaas endpoint, `/api/v1/state/{name}`, speaks the protocol of the stock OpenTofu `http` state backend. A state is an object of the object-storage service, so the deployment's go-objstore backend holds it. Its lock is a compare-and-swap record in go-qrdb. Clients authenticate by mutual TLS.

- [api.md](api.md): the routes, their permissions and every answer
- [engineering.md](engineering.md): the storage, the lock and the write guard, limits and tests

## Use it

The endpoint needs a node with [object storage](../object-storage/user.md) enabled, and a client certificate for a principal of the tenant that owns the state. The principal needs `objstore:get`, `objstore:put` and `objstore:delete`; the tenant's built-in Operator role holds them.

```hcl
terraform {
  backend "http" {
    address        = "https://node1.example.com:8080/api/v1/state/prod"
    lock_address   = "https://node1.example.com:8080/api/v1/state/prod"
    unlock_address = "https://node1.example.com:8080/api/v1/state/prod"
  }
}
```

`lock_address` and `unlock_address` must be set: OpenTofu does not lock without them. Its default methods, `LOCK` and `UNLOCK`, are the ones the endpoint serves. Pass the certificate, its key and the cluster CA in the environment, so that they stay out of the configuration:

```sh
export TF_HTTP_CLIENT_CERTIFICATE_PEM="$(cat operator.crt)"
export TF_HTTP_CLIENT_PRIVATE_KEY_PEM="$(cat operator.key)"
export TF_HTTP_CLIENT_CA_CERTIFICATE_PEM="$(cat cluster-ca.crt)"
tofu init
```

Object storage without a configured backend falls back to a memory backend of each node. A state kept there is lost on a restart and is not visible on another node: configure a durable backend before you keep a state here.

## Release a stuck lock

An apply that was killed leaves its lock behind. Release it with the lock id that OpenTofu prints in "Error acquiring the state lock":

```sh
tofu force-unlock <lock id>
```

Do this only once the apply that took the lock is known to be dead. `tofu force-unlock` does not send the id: its `UNLOCK` names no lock, and the endpoint releases whichever lock the state holds. An apply that loses its lock this way can write nothing more: its next write answers 409, or 423 once another apply holds the lock.

To release one lock and no other, name it in the request. The endpoint answers 423 when another lock is held:

```sh
curl --cert operator.crt --key operator.key --cacert cluster-ca.crt \
  -X UNLOCK -d '{"ID":"<lock id>"}' \
  https://node1.example.com:8080/api/v1/state/prod
```
