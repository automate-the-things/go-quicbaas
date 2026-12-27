# Audit Logging — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Implementation contract: exported surface, invariants, errors, tests. Feature folder: `docs/audit-logging/`.

## Components

| Component | Role | Used by the server |
|---|---|---|
| `iam.NodeAuditLogger` (`pkg/iam/node_audit_logger.go`) | `iam.AuditLogger` over go-qrdb's sink | yes |
| `newQRDBAuditSink` (`pkg/server/qrdb_node.go`) | Opens the sink | yes |
| `security.AuditLogger` (`pkg/security/audit.go`) | File, syslog and SIEM logger with optional signatures | no |
| `service.KeyUseLogger` (`pkg/service/kms_key_use.go`) | Records each use of a KMS key; `iam.NodeAuditLogger` implements it | yes |
| `service.KMSAuditLogger` | Records of key generation, import, export and deletion | no; nothing sets one |

go-qrdb owns the sink and its file format:
[engineering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/audit/engineering.md).

## Recording an event

```go
err := logger.Log(ctx, &iam.AuditEvent{
    TenantID:  tenantID,
    EventType: iam.AuditEventAuthentication,
    Category:  iam.AuditCategoryAuthentication,
    Action:    "login",
    Outcome:   iam.AuditOutcomeSuccess,
    Actor:     &iam.AuditActor{UserID: userID},
})
```

The interface is `Log`, `LogAsync`, `Query`, `GetEvent`, `DeleteOlderThan` and
`Close`. Use the logger the server hands out; do not build a second one.

Invariants:

- A change that must not go unrecorded uses `Log`, before the change is stored,
  and stops when `Log` fails. `LogAsync` cannot report a loss.
- An event names its tenant. Secrets, tokens and passwords never go into
  `details`.
- No API deletes or rewrites a record.
- The API converts and delegates; it holds no audit logic of its own.

## Permissions

| Permission | Admin roles that grant it |
|---|---|
| `audit:read` | super admin, tenant admin, audit admin, read-only |
| `audit:export` | super admin, audit admin; no endpoint uses it |
| `audit_events:delete` | super admin |

These are the admin roles of `pkg/iam/admin_types.go`. The permission of each
route is in [api.md](api.md).

## Configuration

No key turns auditing on or off, forwards events to syslog or a SIEM, or signs
them. The configuration accepts `security.authorization.audit.enabled`,
`log_denied` and `log_allowed`, but no code reads them. Forwarding means shipping the log
file: see [Keep events for longer](user.md#keep-events-for-longer).

## Signed audit logger

`security.NewAuditLogger` is a library type that the server does not use. A
program that builds one gets signatures with `AuditConfig.SignLogs` and
`AuditConfig.SignKey`:

- `SignKey` is a `*secret.SecretValue`, never a string, of at least 14 bytes
  (`MinAuditSignKeyLen`). The logger keeps its own sealed copy and destroys it on
  `Close`.
- A missing key fails with `AUDIT_SIGN_KEY_REQUIRED`, a short one with
  `AUDIT_SIGN_KEY_TOO_SHORT`, and one written inline instead of as a credential
  reference with `AUDIT_SIGN_KEY_INLINE`.
- The signature is an HMAC-SHA256 over every persisted field except `signature`,
  each length-prefixed, after the version tag `quicbaas-audit-sig-v2`. Records
  signed in an earlier format do not verify.
- `VerifySignature` fails closed: with signing on, an unsigned record is
  unverified.

## Key-use records

Each use of a KMS key is a `key_use` event in the node's audit chain, on every
transport. The server sets the logger with `ServiceBuilder.WithKeyUseLogger`:

```go
type KeyUseLogger interface {
    LogKeyUse(ctx context.Context, use iam.KeyUse) error
}
```

| Event field | Value |
|---|---|
| `actor` | The authenticated subject; absent when the caller is not authenticated |
| `tenant_id` | The tenant that owns the key |
| `resource` | Type `kms_key`, ID the key ID |
| `details.key_version` | The key version; absent when it is not known |
| `action` | The operation, see below |
| `outcome` | `success`, `failure`, or `denied` for a refused use |

The event holds no key material, plaintext or ciphertext. A write that fails is
logged as an error and does not fail the operation, as for the key import and
export records.

| Operation | Events |
|---|---|
| Encrypt, EncryptBatch | One `encrypt` |
| Decrypt | One `decrypt` |
| DecryptBatch | One `decrypt` for each key version in the batch |
| Rewrap | One `decrypt` and one `encrypt`; when one is refused, only that one |
| Sign, Verify | One `sign` or `verify` |
| GenerateDataKey, GenerateWrappedDataKey | One `generate_data_key` |
| GenerateHMAC, VerifyHMAC | One `generate_mac` or `verify_mac` |
| Set, get or delete a rotation policy | One `set_rotation_policy`, `get_rotation_policy` or `delete_rotation_policy`, without a key version |

## Tests

| Area | Tests |
|---|---|
| Event model, logger, identities | `pkg/iam/audit_test.go`, `pkg/iam/node_audit_logger_test.go`, `pkg/iam/audit_dual_identity_test.go` |
| Record before change | `pkg/iam/admin_audit_order_test.go`, `pkg/iam/admin_audit_failure_test.go` |
| Key use | `pkg/iam/key_use_audit_test.go`, `pkg/service/kms_key_use_test.go`, `pkg/server/kms_key_use_audit_test.go` |
| Signatures and signing key | `pkg/security/audit_test.go`, `pkg/security/audit_signkey_test.go` |
| API and CLI on a running server | `test/integration/iam/audit_test.go`, `test/integration/cli/iam_audit_test.go` |

```bash
make test-unit GO_TEST_PKGS="./pkg/iam/... ./pkg/security/..."
make integration-test-iam
make integration-test QUICBAAS_TEST_FILTER="-run TestIAMAudit ./test/integration/cli/..."
```
