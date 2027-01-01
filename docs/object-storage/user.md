# Object Storage — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Turning object storage on and working with objects. Feature folder: `docs/object-storage/`.

Object storage keeps files of any kind under a key you choose, on one or more
storage backends. Use the REST API, gRPC or the MCP tools. The
`quicbaas object` commands do not reach a server yet: see [cli.md](cli.md).

## Turn It On

```yaml
object_storage:
  enabled: true
  primary_backend: hot
  backends:
    hot:
      type: local
      config:
        path: /var/lib/quicbaas/objects
```

Give `primary_backend` when you configure more than one backend: the server does
not start without it. With `enabled: true` and no backends, objects are kept in
memory and lost at restart.

`local` and `memory` work in every binary. `s3`, `gcs` and `azure` need
a binary built with that provider. An S3-compatible server is type `s3` with its
`endpoint`; set `forcePathStyle: "true"` when the server does not resolve
`<bucket>.<endpoint>`.

## Store and Read an Object

The examples use your bearer token in `$TOKEN`. Your tenant comes from the
token.

```bash
API=https://quicbaas.example.com/api/v1

# Store
curl -X PUT "$API/objects/docs/report.pdf" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/pdf" \
  --data-binary @report.pdf

# Read
curl "$API/objects/docs/report.pdf" -H "Authorization: Bearer $TOKEN" -o report.pdf

# List
curl "$API/objects/?prefix=docs/&limit=50" -H "Authorization: Bearer $TOKEN"

# Delete
curl -X DELETE "$API/objects/docs/report.pdf" -H "Authorization: Bearer $TOKEN"
```

There are no buckets: `docs/` above is only the start of the key. A delete is
immediate and permanent. Storing to an existing key replaces the object, and
the old content cannot be read again.

## Keep Copies on Another Backend

```bash
# Copy now
curl -X POST "$API/objects/docs/report.pdf/replicate" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"targets":["archive"]}'

# Check every copy
curl -X POST "$API/objects/docs/report.pdf/verify" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" -d '{}'
```

`migrate` moves the object to another backend. `archive` copies it to the
backend you name in `target_store` and marks it archived; `restore` makes it
active again. Do not set `delete_from_primary` on an archive: the object can
then be neither read nor restored. Verify reports a damaged copy but does not repair it; an administrator
repairs it.

A read uses a copy only when the primary backend is not registered on the
server. It does not switch to a copy when the primary fails.

## Delete Objects Automatically

```bash
curl -X PUT "$API/objects/docs/report.pdf/policy" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"retention_policy":{"enabled":true,"retention_days":365}}'
```

The server looks for expired objects every hour. An archive policy is stored but
does not archive objects by age.

## Limits per Tenant

```bash
curl "$API/tenants/tenant-acme/usage" -H "Authorization: Bearer $TOKEN"
curl "$API/tenants/tenant-acme/quotas" -H "Authorization: Bearer $TOKEN"
```

A store over the limit fails with status 429. Limits are kept in the memory of
one server: set them again after a restart, and on each server.

## Good to Know

- Objects are written as you send them. Choose a backend that encrypts at rest,
  or encrypt the content before you store it.
- A server reads a whole object into memory to store it.

## Troubleshooting

| Symptom | Cause |
|---|---|
| Status 503 | Object storage is off |
| The server refuses to start and lists the backends | Several backends and no `primary_backend` |
| A backend is missing from `GET /object-backends` | It failed to register at startup; the server log has the reason |
| Status 403 | The permission is missing, or the request names another tenant |
| Status 404 for an object that exists | It belongs to another tenant |

All endpoints, fields and permissions are in [api.md](api.md).
