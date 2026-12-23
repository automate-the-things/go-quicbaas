# QuicBaaS OpenAPI Documentation

> **Status: NORMATIVE** · Last verified: 2026-12-23

This directory holds the OpenAPI 3.0 documents of the QuicBaaS REST API. The
API reference, with every capability on every transport, is
[docs/multiprotocol-api/api.md](../../docs/multiprotocol-api/api.md).

## Files

- `quicbaas-v1.yaml` is the OpenAPI 3.0 document of the REST API. It is
  generated from the REST route table (`Routes()` in `pkg/api/rest`, the base
  build's routes). Never edit it by hand: `make openapi` rewrites it, and
  `make check-openapi` (the test `TestOpenAPIDocument_MatchesRouteTable`) fails
  when it and the route table differ. Each operation carries its auth posture
  (`x-quicbaas-auth`: `public`, `session` or `permission`) and, for a
  permission route, its RBAC permission (`x-quicbaas-permission`). A server
  serves the document generated from its own route table at
  `/docs/openapi.yaml`, so a build with a feature tag (such as `rag`) serves
  that tag's routes too.
- `vector.yaml` is a hand-written document of a vector API. It is not generated
  and not checked against the route table, and its paths (`/namespaces/...`)
  are not the server's routes. The vector routes the server has are in
  `quicbaas-v1.yaml` under `/api/v1/vector`.

## Viewing the documentation

A running server serves (the REST listener's default port is 8443,
`server.rest.port`):

- `GET /docs/`: Swagger UI over the server's own document;
- `GET /docs/openapi.yaml`: the document itself;
- `GET /docs`: a redirect to `/docs/`.

```bash
curl https://localhost:8443/docs/openapi.yaml
```

Without a server, open `quicbaas-v1.yaml` in the
[Swagger Editor](https://editor.swagger.io/), or validate it:

```bash
npm install -g @apidevtools/swagger-cli
swagger-cli validate quicbaas-v1.yaml
```

## API overview

The routes are under `/api/v1` (for example `GET /api/v1/entities/{type}/{id}`
and `GET /api/v1/health`), with root mounts for OAuth2/OIDC (`/oauth2`,
`/oauth2/register`, `/.well-known`), ACME (`/acme`), the OCI registry (`/v2`),
the docs (`/docs`) and the web UI (`/ui`). `quicbaas-v1.yaml` lists every one
of them, tagged by its first path segment after the version prefix.

## Read consistency

`GET /api/v1/entities/{type}/{id}` takes a `consistency` query parameter:

| Value | Meaning |
|-------|---------|
| `linearizable` (default) | A Raft ReadIndex read. |
| `strong` | A read through full Raft consensus. |
| `eventual` | A local read that may be stale. |

Any other value is refused with `400`. The same request takes `timeout_ms`
(default 5000).

```bash
curl 'https://localhost:8443/api/v1/entities/user/123?consistency=strong'
```

## Response format

Bodies are JSON. A read of an entity returns:

```json
{
  "id": 123,
  "entity_type": "user",
  "data": { },
  "timestamp": "2025-10-05T10:30:00Z"
}
```

An error returns `ErrorResponse`. A read of a missing entity returns `404` with:

```json
{
  "error": "resource not found: user/123",
  "timestamp": "2025-10-05T10:30:00Z",
  "request_id": "req-abc123",
  "retryable": false
}
```

`code` is the QuicBaaS error code; it is absent for an error that has none,
as here. `details` carries the error's context when there is one. `fault_class` is present only on a
failed fleet spawn.

## Updating the specification

To add or change an endpoint, change the route table in `pkg/api/rest`, run
`make openapi`, and commit the regenerated `quicbaas-v1.yaml` with the route
change.

## Tools

- [OpenAPI Specification](https://spec.openapis.org/oas/v3.0.3)
- [Swagger Editor](https://editor.swagger.io/)
- [Swagger UI](https://swagger.io/tools/swagger-ui/)
- [Swagger CLI](https://github.com/APIDevTools/swagger-cli)
