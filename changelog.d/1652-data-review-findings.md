### Fixed

- `PUT` and `POST /api/v1/kv/{type}/{key}` answer 400 for an empty body and for a body that is not valid UTF-8, and store nothing. An empty body used to replace the stored value with null; to store a null, send the JSON `null` (#1652).
- `quicbaas ts` commands over gRPC honour `--max-retries` and `--retry-backoff` (#1652).
- `quicbaas txn execute` sends the stored session as its bearer token, over `https` only; a redirect to another host is refused (#1652).
- The Go SDK's `Query().Execute` and `quicbaas data query` work over REST and QUIC: they use the served route `GET /api/v1/query/{type}/{index}` (#1652).
