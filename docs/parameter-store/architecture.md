# Parameter Store — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Design, component boundaries and data flow.

The parameter store keeps configuration values under hierarchical paths such as
`/app/prod/db/host`, with a type label, tags and an optional lifetime. It is for
configuration. Keep passwords, tokens and keys in the
[secrets engine](../secrets/user.md).

## Components

```
REST / QUIC   gRPC / Unix   MCP   embedded SDK
      \            |          |        /
       v           v          v       v
        parameter store service        path and value rules, defaults, metrics
                   |
        parameter manager              tenant scoping, listing, tag matching
                   |
        go-qrdb key-value store        replication and durability
```

The server always builds the service on its own go-qrdb node. There is no
configuration section for it, no cache, no index and no background worker.

## Records

Each parameter is one JSON entity of type `service_parameter`, read and written
through go-qrdb's `GenericDAO` (`pkg/service/kv_parameter_manager.go`). The
record holds its tenant-scoped path, its value and its metadata. Its ID is
derived from the path, so one path has one record, and every read checks the
path in the record it found.

- **Set with `overwrite: false`** is a conditional create that go-qrdb decides:
  of any number of concurrent callers, on any node, one stores its value and the
  others get `ParameterExistsError`.
- **A storage failure** keeps the code the store gave it; a sealed tenant is
  unavailable, and a failure without a code is internal. It is never reported as a missing
  parameter or as an empty list.
- **A record that cannot be decoded** is an error to read; a listing logs a
  warning and leaves it out.

## Tenant isolation

The tenant comes from the authorized call, never from the path. The manager keeps
each parameter in the store of that tenant (`tenantScope` in
`pkg/service/kv_parameter_manager.go`). The tenant is part of the stored path as
well, because tenants without a barrier of their own share one store:

```
_qb/parameters/{tenantID}/{path}
```

Every operation, listing and tag search included, reads and writes the
parameters of that tenant only. The system tenant is no exception. Answers and
the audit log carry the path as the caller gave it.

A call with no authenticated caller, or with no tenant, is refused before a store
is opened. The platform's own work is the exception to the first rule: it marks
its context and names the tenant it works in.

Permissions are the `parameters:*` strings in [api.md](api.md), checked by the
transport before the service is called. See
[authorization](../authorization/architecture.md). There are no permissions on
single paths: a caller with `parameters:read` reads every parameter of its
tenant.

## Data flow

- **Write.** The service checks the path and the value and works out the expiry
  time. The manager stores the value and its metadata as one JSON record.
- **Read.** One record lookup. An expired parameter answers as not found.
- **List.** There is no secondary index. A list reads every parameter record in
  the store, keeps the tenant's own that match, sorts them by path and
  returns one page. The cursor is the last path of the page. Parameters returned with their values are in
  no fixed order inside the page.
- **Search.** Reads every parameter record in the same way and compares the tags
  of the tenant's own under the prefix. Its cost grows with the number of
  parameters in the store; a prefix narrows the answer, not the records read.
- **Batch.** One operation after another, with no transaction around them. A
  batch set stops at the first parameter it cannot store and leaves the earlier
  ones stored. A batch get and a batch delete go on past a failure and report it
  per path.

## Expiry

`ttl_seconds` sets an expiry time. Reads and searches refuse an expired
parameter, but nothing removes it: it stays stored, and appears in a list
without values, until it is deleted or overwritten.
