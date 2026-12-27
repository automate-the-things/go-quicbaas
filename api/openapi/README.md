# QuicBaaS OpenAPI Documentation

This directory contains the OpenAPI 3.0 specification for the QuicBaaS REST API.

## Files

- `quicbaas-v1.yaml` - the OpenAPI 3.0 document of the QuicBaaS REST API,
  generated from the REST route table (`Routes()` in `pkg/api/rest`, the base
  build's routes). Never edit it by hand: `make openapi` rewrites it, and CI
  fails when it and the route table differ (`TestOpenAPIDocument_MatchesRouteTable`,
  run alone by `make check-openapi`). Each operation carries its auth posture
  (`x-quicbaas-auth`: `public`, `session` or `permission`) and, for a
  permission route, its RBAC permission (`x-quicbaas-permission`). A server
  serves the document generated from its own route table at `/docs/openapi.yaml`,
  so a build with a feature tag (such as `rag`) serves that tag's routes too.

## Viewing the Documentation

### Option 1: Swagger UI (Recommended)

When running a QuicBaaS server, navigate to:

```
http://localhost:8080/docs/
```

This will display an interactive Swagger UI where you can:
- Browse all available endpoints
- View request/response schemas
- Try out API calls directly from the browser
- Download the OpenAPI specification

### Option 2: Swagger Editor

Open [Swagger Editor](https://editor.swagger.io/) and import `quicbaas-v1.yaml` to view and edit the specification.

### Option 3: Command Line

View the raw spec:
```bash
curl http://localhost:8080/docs/openapi.yaml
```

Or use a tool like `swagger-cli`:
```bash
npm install -g @apidevtools/swagger-cli
swagger-cli validate quicbaas-v1.yaml
```

## API Overview

The routes are under `/api/v1` (for example `GET /api/v1/entities/{type}/{id}`
and `GET /api/v1/health`), with root mounts for OAuth2/OIDC (`/oauth2`,
`/.well-known`), ACME (`/acme`), the OCI registry (`/v2`), the docs (`/docs`)
and the web UI (`/ui`). `quicbaas-v1.yaml` lists every one of them, tagged by
its first path segment after the version prefix.

## Consistency Levels

QuicBaaS supports two consistency levels:

- **local** (default) - Reads/writes are performed on the local node only. Fastest, but may return stale data during network partitions.
- **quorum** - Requires majority acknowledgment. Ensures linearizability at the cost of latency.

Specify via query parameter:
```bash
curl 'http://localhost:8080/api/v1/entities/user/123?consistency=quorum'
```

## Response Format

All responses are in JSON format.

### Success Response

```json
{
  "id": 12345,
  "data": { ... },
  "version": 1,
  "timestamp": "2025-10-05T10:30:00Z"
}
```

### Error Response

```json
{
  "error": "INVALID_INPUT",
  "message": "Invalid entity type",
  "request_id": "req-abc123",
  "timestamp": "2025-10-05T10:30:00Z"
}
```

## Updating the Specification

When adding new endpoints or modifying existing ones, change the route table
in `pkg/api/rest`, run `make openapi`, and commit the regenerated
`quicbaas-v1.yaml` with the route change.

## Tools & Resources

- [OpenAPI Specification](https://spec.openapis.org/oas/v3.0.3)
- [Swagger Editor](https://editor.swagger.io/)
- [Swagger UI](https://swagger.io/tools/swagger-ui/)
- [Swagger CLI](https://github.com/APIDevTools/swagger-cli)
