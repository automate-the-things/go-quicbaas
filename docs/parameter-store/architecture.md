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

## Tenant isolation

The tenant comes from the authenticated caller, never from the path.

| Caller | Stored key for `/app/x` | What a list covers |
|---|---|---|
| A tenant | `param:tenant/{tenantID}//app/x` | That tenant's parameters |
| The system tenant | `param:/app/x` | Every parameter when no prefix is given; with a prefix such as `/app`, its own |

Permissions are the `parameters:*` strings in [api.md](api.md), checked by the
transport before the service is called. See
[authorization](../authorization/architecture.md). There are no permissions on
single paths: a caller with `parameters:read` reads every parameter of its
tenant.

## Data flow

- **Write.** The service checks the path and the value and works out the expiry
  time. The manager stores the value and its metadata as one JSON record.
- **Read.** One key lookup. An expired parameter answers as not found.
- **List.** A scan of the prefix, paged in the order of the paths. The cursor is
  the last stored path of the page. Parameters returned with their values are in
  no fixed order inside the page.
- **Search.** A scan that reads every parameter under the prefix and compares
  its tags. Its cost grows with the number of parameters, so give a prefix.
- **Batch.** One operation after another, with no transaction around them.

## Expiry

`ttl_seconds` sets an expiry time. Reads and searches refuse an expired
parameter, but nothing removes it: it stays stored, and appears in a list
without values, until it is deleted or overwritten.
