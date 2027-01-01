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
- **A storage failure** is an internal error. It is never reported as a missing
  parameter or as an empty list: a list or search whose scan fails returns the
  error.
- **A record that cannot be decoded** is an error to read; a list or search logs
  a warning and leaves it out.
- **A value that cannot be read** after the scan, in a list or search with
  values, is left out of the page, and nothing is logged.

## Tenant isolation

The tenant comes from the authenticated caller, never from the path. On the
embedded client it comes from the context of the call or the client's default
tenant; a call that names no tenant and no caller acts as the system tenant.

| Caller | Stored path for `/app/x` | What a list covers |
|---|---|---|
| A tenant | `tenant/{tenantID}//app/x` | That tenant's parameters |
| The system tenant | `/app/x` | Every parameter when no prefix is given; with a prefix such as `/app`, its own |

Permissions are the `parameters:*` strings in [api.md](api.md). The service does
not check them. They are enforced before it is called:

- **REST, QUIC and MCP**: the route or the tool names the permission, and
  go-qrdb's authorizer decides.
- **gRPC and Unix**: the authorization interceptor maps the method to the
  permission, checks the scope of the token, and then asks go-qrdb's authorizer.
- **Embedded client**: no permission is checked. The call passes no network
  transport, and the program that links the SDK is trusted.

See [authorization](../authorization/architecture.md). On a network transport there are no permissions on
single paths: a caller with `parameters:read` reads every parameter of its
tenant.

## Data flow

- **Write.** The service checks the path and the value and works out the expiry
  time. The manager stores the value and its metadata as one JSON record.
- **Read.** One record lookup. An expired parameter answers as not found.
- **List.** There is no secondary index. A list reads every parameter record,
  keeps those under the tenant's prefix that match, sorts them by path and
  returns one page. The cursor is the last stored path of the page. Parameters returned with their values are in
  no fixed order inside the page.
- **Search.** Reads every parameter record in the same way and compares the tags
  of those under the prefix. Its cost grows with the number of parameters
  stored; a prefix narrows the answer, not the records read.
- **Batch.** One operation after another, with no transaction around them. A
  batch set stops at the first parameter it cannot store and leaves the earlier
  ones stored. A batch get and a batch delete go on past a failure and report it
  per path.

## Expiry

`ttl_seconds` sets an expiry time. Reads and searches refuse an expired
parameter, but nothing removes it: it stays stored, and appears in a list
without values, until it is deleted or overwritten.
