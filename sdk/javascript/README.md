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

// Create a client
const db = new QuicBaaS('https://localhost:8080');

// Authenticate
await db.auth().login(username, password);

// Key-Value operations
await db.kv().put('users', 'user1', { name: 'John', email: 'john@example.com' });
const user = await db.kv().get('users', 'user1');
console.log(user.value); // { name: 'John', email: 'john@example.com' }

// Batch operations
await db.batch().batchPut([
  { entityType: 'users', key: 'user2', value: { name: 'Jane' } },
  { entityType: 'users', key: 'user3', value: { name: 'Bob' } },
]);
```

## Features

The SDK provides access to all QuicBaaS services:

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
- **Auth** - Authentication (login, logout, token refresh)
- **Seal** - Database seal/unseal operations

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
- **ParameterStore** - Hierarchical parameter management

### AI/ML Services
- **Embedding** - Multi-provider embedding generation
- **Ollama** - Local LLM integration

### Cache Management
- **Cache** - Cache statistics and configuration

## Usage Examples

### Vector Similarity Search

```javascript
// Create a vector namespace
await db.vector().createNamespace('embeddings', 1536, {
  distanceMetric: 'COSINE',
  indexType: 'HNSW',
});

// Upsert vectors
await db.vector().upsertVector('embeddings', 'doc1', embedding, {
  metadata: { title: 'Document 1', category: 'tech' },
});

// Search similar vectors
const results = await db.vector().searchSimilar('embeddings', queryEmbedding, {
  k: 10,
  filter: { category: 'tech' },
  includeMetadata: true,
});
```

### Time-Series Data

```javascript
// Write data points
await db.timeSeries().writePoint('temperature', 72.5, new Date(), {
  location: 'office',
  sensor: 'sensor-1',
});

// Query with aggregation
const data = await db.timeSeries().query({
  metric: 'temperature',
  start: new Date(Date.now() - 3600000), // 1 hour ago
  end: new Date(),
  aggregation: 'AVG',
  interval: 'MINUTE',
  tags: { location: 'office' },
});
```

### Secrets Management

```javascript
// Store a secret
await db.secrets().storeSecret('/app/db/password', 'super-secret', {
  description: 'Database password',
  tags: { env: 'production' },
});

// Retrieve a secret
const secret = await db.secrets().getSecret('/app/db/password');
console.log(secret.value);

// Set rotation policy
await db.secrets().setRotationPolicy('/app/db/password', {
  enabled: true,
  interval: 'MONTHLY',
});
```

### Transactions

```javascript
import { TransactionClient } from '@quicbaas/client';

const txn = db.transaction();

// Atomic compare-and-swap
const result = await txn.transaction({
  conditions: [
    txn.compare('accounts', 'account1', 5), // Check revision
  ],
  success: [
    txn.putOp('accounts', 'account1', { balance: 100 }),
    txn.putOp('audit', 'txn-123', { action: 'debit', amount: 50 }),
  ],
  failure: [
    txn.putOp('errors', 'txn-123', { error: 'Concurrent modification' }),
  ],
});

console.log(result.succeeded); // true if conditions passed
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

AGPL-3.0-or-later

Copyright (c) 2025 Jeremy Hahn, Automate The Things, LLC
