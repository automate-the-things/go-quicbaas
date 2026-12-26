# Parameter Store — Architecture

> **Status: NORMATIVE** · Last verified: 2026-08-19
> Design, component boundaries and data flow. Feature folder: `docs/parameter-store/`.

This document describes the internal architecture and design of QuicBaaS's Parameter Store service.

## Overview

The Parameter Store is implemented as a service layer component that provides hierarchical parameter management with support for encryption, TTL, tagging, and multi-tenancy.

```
┌─────────────────────────────────────────────────────────────────┐
│                        Protocol Layer                           │
│    REST API   │   gRPC   │  Unix IPC  │  QUIC  │    MCP        │
└───────────────┴──────────┴────────────┴────────┴───────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────────┐
│                    Authorization Layer                          │
│              RBAC Provider  │  ABAC Provider                    │
│                    ParameterContext extraction                  │
└─────────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────────┐
│                 ParameterStoreService                           │
│  • Request validation                                           │
│  • Metadata management                                          │
│  • ABAC context injection                                       │
│  • Metrics collection                                           │
└─────────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────────┐
│                   ParameterManager                              │
│  • Storage operations                                           │
│  • KMS encryption/decryption                                    │
│  • TTL enforcement                                              │
│  • Tag indexing                                                 │
└─────────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────────┐
│                     Storage Layer                               │
│                   PebbleDB + Raft                               │
└─────────────────────────────────────────────────────────────────┘
```

## Storage Design

### Key Format

Parameters are stored using a tenant-scoped key format:

```
__t:{tenant_id}:parameters:{normalized_path}
```

**Examples:**
- `__t:acme-corp:parameters:/app/database/host`
- `__t:default:parameters:/shared/config/timeout`

### Value Format

Parameter values are stored as Protocol Buffer encoded messages containing:

```protobuf
message StoredParameter {
  bytes value = 1;              // Raw value or ciphertext
  string type = 2;              // string, number, json, binary
  string description = 3;
  map<string, string> tags = 4;
  string kms_key_id = 5;
  bool is_encrypted = 6;
  int64 ttl_seconds = 7;
  google.protobuf.Timestamp expires_at = 8;
  bool audit_enabled = 9;
  google.protobuf.Timestamp created_at = 10;
  google.protobuf.Timestamp updated_at = 11;
  string created_by = 12;
  string updated_by = 13;
}
```

### Indexes

**Path Index** - For prefix listing:
```
__t:{tenant_id}:param_index:path:{path_segment} → [parameter_paths...]
```

**Tag Index** - For tag-based search:
```
__t:{tenant_id}:param_index:tag:{key}:{value} → [parameter_paths...]
```

## Encryption Flow

When a parameter is stored with encryption enabled:

```
                    ┌─────────────────┐
                    │  Plaintext      │
                    │  Parameter      │
                    └────────┬────────┘
                             │
                             ▼
                    ┌─────────────────┐
                    │  KMS Manager    │
                    │  Envelope       │
                    │  Encryption     │
                    └────────┬────────┘
                             │
              ┌──────────────┼──────────────┐
              │              │              │
              ▼              ▼              ▼
       ┌──────────┐   ┌──────────┐   ┌──────────┐
       │  DEK     │   │Encrypted │   │ Metadata │
       │  (wrapped)│  │  Value   │   │  (clear) │
       └──────────┘   └──────────┘   └──────────┘
              │              │              │
              └──────────────┼──────────────┘
                             │
                             ▼
                    ┌─────────────────┐
                    │  Storage        │
                    │  (PebbleDB)     │
                    └─────────────────┘
```

**Encryption process:**
1. Generate Data Encryption Key (DEK) using KMS
2. Encrypt parameter value with DEK (AES-256-GCM)
3. Wrap DEK with KMS Master Key
4. Store wrapped DEK + ciphertext + metadata

**Decryption process:**
1. Retrieve stored data from PebbleDB
2. Unwrap DEK using KMS
3. Decrypt ciphertext with unwrapped DEK
4. Return plaintext value

## TTL Enforcement

TTL (Time-To-Live) is enforced using lazy expiration:

1. **On Write**: Calculate `expires_at` from `ttl_seconds`
2. **On Read**: Check if `expires_at < now()`, return `ErrParameterExpired`
3. **Background Cleanup**: Periodic job removes expired parameters

```go
// Lazy expiration check
if metadata.ExpiresAt != nil && time.Now().After(*metadata.ExpiresAt) {
    return nil, ErrParameterExpired{Path: path}
}
```

## Authorization Integration

### ABAC Context

The service injects `ParameterContext` into the request context for ABAC policy evaluation:

```go
type ParameterContext struct {
    Path         string            // e.g., "/app/database/host"
    Type         string            // string, number, json, binary
    IsEncrypted  bool
    Tags         map[string]string
    Owner        string
    TenantID     string
    Operation    string            // get, set, delete, list, search
    BatchSize    int               // For batch operations
    AuditEnabled bool
}
```

### Policy Evaluation

```
Request → Extract JWT → Build Subject
                            │
                            ▼
         Build AuthorizationRequest:
         - Subject (ID, roles, groups, tenant)
         - Resource ("parameters:/app/database/host")
         - Action ("parameter:read")
         - Context (ParameterContext)
                            │
                            ▼
         AuthorizationService.Authorize()
                            │
              ┌─────────────┴─────────────┐
              ▼                           ▼
         RBACProvider                ABACProvider
         (role check)              (policy evaluation)
              │                           │
              │    ParameterContext used  │
              │    for conditions like:   │
              │    - path prefix matching │
              │    - tag-based access     │
              │    - encryption policies  │
              │                           │
              └─────────────┬─────────────┘
                            │
                            ▼
                  AuthorizationDecision
```

## Batch Operations

Batch operations are handled atomically where possible:

### Batch Set

```go
// All parameters in batch are stored in a single Raft transaction
func (m *Manager) StoreBatch(ctx context.Context, entries []*ParameterEntry) error {
    batch := m.storage.NewBatch()
    for _, entry := range entries {
        key := m.buildKey(entry.Path)
        value := m.encodeParameter(entry)
        batch.Set(key, value)
        m.updateIndexes(batch, entry)
    }
    return m.storage.WriteBatch(batch)
}
```

### Batch Get

```go
// Parallel retrieval with goroutines
func (m *Manager) GetBatch(ctx context.Context, paths []string) (map[string]*Result, error) {
    results := make(map[string]*Result, len(paths))
    var wg sync.WaitGroup
    var mu sync.Mutex

    for _, path := range paths {
        wg.Add(1)
        go func(p string) {
            defer wg.Done()
            result, err := m.Get(ctx, p)
            mu.Lock()
            results[p] = &Result{Value: result, Error: err}
            mu.Unlock()
        }(path)
    }

    wg.Wait()
    return results, nil
}
```

## Metrics

The service exposes Prometheus metrics:

| Metric | Type | Description |
|--------|------|-------------|
| `quicbaas_parameters_set_total` | Counter | Parameters created/updated |
| `quicbaas_parameters_get_total` | Counter | Parameters retrieved |
| `quicbaas_parameters_deleted_total` | Counter | Parameters deleted |
| `quicbaas_parameters_listed_total` | Counter | List operations |
| `quicbaas_parameters_bytes_written_total` | Counter | Bytes written |
| `quicbaas_parameters_bytes_read_total` | Counter | Bytes read |
| `quicbaas_parameters_operation_duration_seconds` | Histogram | Operation latency |
| `quicbaas_parameters_operation_errors_total` | Counter | Errors by operation/type |
| `quicbaas_parameters_expired_total` | Counter | Expired parameters encountered |
| `quicbaas_parameters_encrypted_ops_total` | Counter | Encrypted operations |

## Error Handling

All errors are typed for proper handling:

| Error Type | HTTP Status | Description |
|------------|-------------|-------------|
| `ParameterNotFoundError` | 404 | Parameter does not exist |
| `ParameterExistsError` | 409 | Parameter exists (no overwrite) |
| `InvalidPathError` | 400 | Invalid path format |
| `ParameterExpiredError` | 410 | Parameter TTL expired |
| `ParameterEncryptionError` | 500 | KMS encryption/decryption failure |
| `ParameterValidationError` | 400 | Validation failure |

## Thread Safety

The Parameter Store service is fully thread-safe:

- Uses atomic operations for service state
- Read-write mutex for configuration changes
- Lock-free operations where possible
- All storage operations are handled by PebbleDB's internal synchronization

## See Also

- README - Overview and quick start
- API Reference - Complete API documentation
- Access Control - RBAC/ABAC policies

## Service-Layer Tenant Isolation

The parameter manager keeps each parameter in the store of the tenant the call was authorized for (`tenantScope` in `pkg/service/kv_parameter_manager.go`).

### Key Scoping

The tenant is part of the key as well, because tenants without a barrier of their own share one store:

```
_qb/parameters/{tenantID}/{path}
```

The tenant comes from the authorized call, never from the path. Every operation, listing and tag search included, reads and writes the keys of that tenant only, and responses carry the path as the caller gave it.

### ABAC Integration

The ABAC audit layer receives the path as the caller gave it, not the key. This ensures audit logs and policy evaluations reference paths as callers specified them.

### Calls Without a Caller or a Tenant

A call with no authenticated caller, or with no tenant, is refused before a store is opened. The platform's own work is the exception to the first rule: it marks its context and names the tenant it works in.
