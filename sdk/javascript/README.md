# QuicBaaS JavaScript SDK

JavaScript client for the QuicBaaS REST API.

## Installation

Build the client from this repository:

```bash
cd sdk/javascript
npm ci
npm run build
```

The build writes the client to `dist`.

## Quick Start

```javascript
import { QuicBaaS } from '@quicbaas/client';

// Create a client for the REST port of the server
const db = new QuicBaaS('https://localhost:8443');

// Authenticate every request with an access token
db.setAuthToken(accessToken);

// Key-Value operations
await db.kv().put('users', 'user1', { name: 'John', email: 'john@example.com' });
const user = await db.kv().get('users', 'user1');
console.log(user.value); // { name: 'John', email: 'john@example.com' }
```

## Features

The SDK has a client for each group below. Not every method of a client has a
route on the server: see [Methods without a server route](#methods-without-a-server-route).

### Core Data Operations
- **KV** - Key-value CRUD operations with consistency levels
- **Batch** - Atomic batch operations (put, get, delete)
- **Transaction** - Compare-and-swap transactions
- **Query** - Secondary index queries

### Cluster Operations
- **Cluster** - Cluster status, rebalancing, shard management
- **Health** - Health checks (liveness, readiness)
- **Operations** - Data migration, node replacement/upgrade

### Security
- **Auth** - Token refresh, token validation and logout

### Cryptographic Services
- **KMS** - Key management (generate, rotate, revoke)
- **Secrets** - Secret storage with versioning and rotation
- **Crypto** - Encryption, signing, hashing
- **DynamicSecrets** - Lease-based credential generation
- **Certificate** - PKI operations (issue, sign CSR, revoke)

### Identity Management
- **IAM** - Tenants, users, roles, policies, OAuth2 apps, sessions, audit log and GDPR requests

`db.iam()` calls the tenant-scoped routes under `/api/v1/tenants/{tenant_id}`
and the audit log at `/api/v1/iam/audit`. List methods page with `limit` and
`offset`. There are no group methods: the server serves no group routes.

```javascript
const iam = db.iam();
await iam.createTenant('acme', 'Acme Corp');
const user = await iam.createUser('acme', 'alice@example.com', { username: 'alice' });
await iam.createRole('acme', 'editor', ['kv:write']);
await iam.createApp('acme', 'portal', ['https://portal.example.com/callback']);
const { users } = await iam.listUsers('acme', { limit: 50, offset: 0 });
const { events } = await iam.getAuditLog('acme', { actorId: user.id });
```

### Specialized Data
- **Vector** - Vector embeddings and similarity search
- **TimeSeries** - Time-series data with aggregation
- **Backup** - Backup and restore operations

### Storage
- **ObjectStorage** - Object storage with replication and archival
- **ObjectStorageAdmin** - Storage backends, statistics, garbage collection and repair
- **ObjectTransfer** - Object fetches between shards
- **ParameterStore** - Hierarchical parameter management

### AI/ML Services
- **Embedding** - Multi-provider embedding generation
- **Ollama** - Local LLM integration

### Cache Management
- **Cache** - Cache statistics and configuration

### Messaging and Scheduling
- **Messaging** - Channels, publishing and subscriptions
- **Scheduler** - Jobs: create, trigger, pause, resume, cancel and history

### Methods without a server route

The server has no route for the address these methods call, so they fail
against it:

| Client | Methods |
|--------|---------|
| `auth()` | `login`, `getCurrentUser` |
| `query()` | all |
| `operations()` | all |
| `backup()` | all |
| `dynamicSecrets()` | all |
| `objectStorageAdmin()` | all |
| `objectTransfer()` | all |
| `objectStorage()` | `headObject`, `listBackends`, `getBackendHealth`, `getTenantUsage`, `getTenantQuotas` |
| `parameterStore()` | `searchByTags` |
| `secrets()` | `updateSecretStatus`, `watchSecretsByPrefix` |
| `embedding()` | `setDefaultProvider`, `clearCache` |
| `cluster()` | `getLeader`, `addNode`, `removeNode`, `createShard`, `getRebalanceProgress` |
| `crypto()` | `encrypt`, `decrypt`, `sign`, `verify`, `hmac`, `deriveKey` |
| `certificate()` | `signCSR` |
| `kms()` | `updateKeyMetadata` |
| `vector()` | every method on vectors, searches and index rebuilds; only the namespace methods have a route |
| `timeSeries()` | `writeBatch`, `aggregate` |
| `messaging()` | `publish`, `publishDelta`, `unsubscribe`, `getDedupStats` |
| `ollama()` | `isAvailable`, `getDefaultModel`, `getBaseURL` |

These methods reach a route that expects another request:

- `batch()` (all methods), `transaction().transaction()`,
  `vector().createNamespace()` and `timeSeries().query()` send a body whose
  fields the server does not read, and the server refuses it.
- `secrets().storeSecret()` and `secrets().setRotationPolicy()` send `PUT`,
  which on a secret only changes its status; the server answers 404.
- `secrets().listSecretVersions()`, `rollbackSecret()`, `rotateSecret()`,
  `getRotationPolicy()` and `getSecretsByPrefix()` add a word to the path that
  the server takes as part of the secret's name.

Call the REST API for these; the [OpenAPI document](../../api/openapi/README.md)
has the routes and bodies.

## Usage Examples

### Time-Series Data

```javascript
// Write a data point
await db.timeSeries().writePoint('temperature', 72.5, new Date(), {
  location: 'office',
  sensor: 'sensor-1',
});
```

### IAM Role Assignment

`db.iam()` assigns and revokes a tenant user's roles. Both calls resolve to
nothing on success and reject with the SDK's error types (for example
`NotFoundError`) when the server refuses; authorization is enforced server-side.

```javascript
// Assign a role to a user: POST /api/v1/tenants/{tenant_id}/users/{user_id}/roles
await db.iam().assignRole('tenant-1', 'user-1', 'role-1');

// Revoke it: DELETE /api/v1/tenants/{tenant_id}/users/{user_id}/roles/{role}
await db.iam().revokeRole('tenant-1', 'user-1', 'role-1');
```

## Browser Usage

For a page that loads the client with a script tag, `npm run build` makes
`dist/quicbaas.browser.min.js`:

```html
<script src="dist/quicbaas.browser.min.js"></script>
<script>
  const db = new QuicBaaS.QuicBaaS('https://api.example.com');
  // Use the SDK...
</script>
```

## API Reference

The clients are in [src/clients](./src/clients).

## License

`AGPL-3.0-only` (version 3 only), or a commercial license.

Copyright (c) 2025 Jeremy Hahn, Automate The Things, LLC
