# Multiprotocol API — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Task-oriented usage, in the order tasks are done. Feature folder: `docs/multiprotocol-api/`.

This page tells you how to reach the QuicBaaS services: choose a transport, log in, and find the page that lists the operations of a service. It does not repeat the operation lists.

## Choose a transport

Not every operation is served on every transport. The `api.md` of each feature lists its operations per transport and marks the ones a transport does not serve. See [Where the transports are documented](../README.md#where-the-transports-are-documented).

| Transport | Where | Best for |
|-----------|-------|----------|
| gRPC | `--grpc-port`, default `9443`; `0` serves gRPC on the Unix socket only | Service-to-service calls, streaming |
| REST | `--http-port`, default `8443`; `0` turns REST off | Web applications, curl, debugging |
| QUIC | The REST port: REST over HTTP/3, when TLS is configured | High-latency or lossy networks |
| Unix socket | `--unix-socket`, default `$HOME/quicbaas.sock`: gRPC on the same host | Local clients |
| MCP | `/mcp` on the MCP listener, when `server.mcp.enabled` is `true` | AI assistants |
| Embedded | The server runs in the client's own process | Testing, embedded use |

[Selecting a transport](architecture.md#selecting-a-transport) tells how the `quicbaas` client chooses one.

## Authenticate

REST, QUIC, gRPC, the Unix socket and MCP accept a bearer token or a client certificate. There are no API keys. The Unix socket also has file permissions (mode `0660`), which limit who can open it; they do not replace the credential.

Examples for each credential: [Authentication & Authorization](architecture.md#authentication--authorization).

## Choose a consistency level

A key-value read can name a consistency level:

- `linearizable` - Linearizable read through ReadIndex; the default
- `strong` - Goes through Raft consensus; the slowest
- `eventual` - Can return stale data; the fastest

## Find an operation

The commands of the `quicbaas` client are in the [command reference](cli.md#command-reference). The operations of each service, with their REST routes, gRPC methods and MCP tools, are in the feature folders:

### Core data

| Service | What it does | Pages |
|---------|--------------|-------|
| Key-value, batch, transaction, query | Entities by type and ID, atomic batches, compare-and-swap, secondary indexes | [operations](../data-services/api.md), [commands](../data-services/cli.md), [guide](../data-services/user.md) |
| Time series | Points, range queries, aggregation, retention | [operations](../timeseries/api.md), [commands](../timeseries/cli.md), [guide](../timeseries/user.md) |
| Vector | Namespaces, vectors, similarity and hybrid search | [operations](../vector/api.md), [commands](../vector/cli.md), [guide](../vector/user.md) |

### Cluster and node

| Service | What it does | Pages |
|---------|--------------|-------|
| Cluster | Membership and rebalance (served by go-qrdb). Migration, [node replacement](../cluster/user.md#replace-a-failed-node) and upgrade are not implemented; they refuse every valid request | [operations](../cluster/api.md), [commands](../cluster/cli.md), [guide](../cluster/user.md) |
| Health and metrics | Health, liveness, readiness | [operations](../observability/api.md), [commands](../observability/cli.md), [guide](../observability/user.md) |
| Cache | Statistics, configuration, invalidation | [operations](../cache/api.md), [commands](../cache/cli.md), [guide](../cache/user.md) |
| Backup | Create, list, restore, delete, verify | [operations](../backup-restore/api.md), [commands](../backup-restore/cli.md), [guide](../backup-restore/user.md) |
| Scheduler | One-time, recurring and delayed jobs | [operations](../scheduler/api.md), [commands](../scheduler/cli.md), [guide](../scheduler/user.md) |

### Security

| Service | What it does | Pages |
|---------|--------------|-------|
| Barrier | Status, seal, unseal, rekey, recovery keys | [operations](../barrier/api.md), [commands](../barrier/cli.md), [guide](../barrier/user.md) |
| KMS and crypto | Key lifecycle; encryption, signing and HMAC with a named key | [operations](../kms/api.md), [commands](../kms/cli.md), [guide](../kms/user.md) |
| Tenant data keys | The per-tenant data encryption keyring | [operations](../data-encryption-keys/api.md), [commands](../data-encryption-keys/cli.md), [guide](../data-encryption-keys/user.md) |
| Secrets | Versioned secrets, rotation, dynamic credentials with leases | [operations](../secrets/api.md), [commands](../secrets/cli.md), [guide](../secrets/user.md) |
| Certificates | Issue, sign, revoke, verify | [operations](../certificate-authority/api.md), [commands](../certificate-authority/cli.md), [guide](../certificate-authority/user.md) |
| Attestation | Evidence and its verification | [operations](../attestation/api.md), [commands](../attestation/cli.md), [guide](../attestation/user.md) |

### Identity and access

| Service | What it does | Pages |
|---------|--------------|-------|
| IAM | Tenants, users, applications, policies, sessions, audit, GDPR | [operations](../iam/api.md), [commands](../iam/cli.md), [guide](../iam/user.md) |
| Roles and permissions | Roles, role assignment, the decision on each transport | [operations](../authorization/api.md), [commands](../authorization/cli.md), [guide](../authorization/user.md) |
| OAuth2 and OIDC | Tokens for applications | [operations](../oauth2-oidc/api.md), [commands](../oauth2-oidc/cli.md), [guide](../oauth2-oidc/user.md) |

### Storage

| Service | What it does | Pages |
|---------|--------------|-------|
| Object storage | Objects, policies, quotas, archive, backends | [operations](../object-storage/api.md), [commands](../object-storage/cli.md), [guide](../object-storage/user.md) |
| Parameter store | Parameters by path, with encryption and TTL | [operations](../parameter-store/api.md), [guide](../parameter-store/user.md) |

### AI

| Service | What it does | Pages |
|---------|--------------|-------|
| Embeddings | Embedding generation and its providers | [operations](../embeddings/api.md), [commands](../embeddings/cli.md), [guide](../embeddings/user.md) |
| Ollama | Local models on an Ollama server | [operations](../ollama/api.md), [commands](../ollama/cli.md), [guide](../ollama/user.md) |
| Retrieval | Index files and query them | [operations](../rag/api.md), [commands](../rag/cli.md), [guide](../rag/user.md) |

The other features are in the [documentation index](../README.md).

## Call the services from Go

The Go SDK groups the services by area. IAM, for example, is reached with `Identity().IAM()`, and the tenant keyring with `Security().TenantDEK()`. See the [Go SDK guide](../go-sdk/user.md).

## Call the services from an AI assistant

The MCP server offers operations as tools. Each call is authorized against the permission of its tool, and a tool without a permission mapping is refused. See [connecting an assistant](../mcp-server/user.md#connecting-an-assistant) and the [tool list by category](../mcp-server/api.md#available-tools).

## Source files

| Part | Source |
|------|--------|
| Service interface | `pkg/service/service.go` and the `*_service.go` files next to it |
| SDK client interface | `sdk/go/quicbaas.go` |
| SDK request and response types | `sdk/go/service/types.go` |
| SDK REST transport | `sdk/go/transport/rest/transport.go` |
| SDK QUIC transport | `sdk/go/transport/quic/transport.go` |
| SDK IAM client | `sdk/go/client/iam/client.go` |
| MCP server | `pkg/api/mcp/` |
