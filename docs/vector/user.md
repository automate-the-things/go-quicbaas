# Vector — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

A vector is a list of numbers that stands for a text or an image. Two vectors
that are close have a similar meaning. A namespace holds vectors of one length.

## Prerequisites

- A running server with vectors enabled, and a login. See
  [getting started](../bootstrap/user.md).
- Vectors of one length. To make them from text, see
  [embeddings](../embeddings/user.md).

## First run

```bash
quicbaas vector namespace create demo --dimension 3
quicbaas vector upsert demo 1 --vector "0.1,0.2,0.3" --metadata title=first
quicbaas vector upsert demo 2 --vector "0.9,0.8,0.7" --metadata title=second
quicbaas vector search similar demo --vector "0.1,0.2,0.25" --k 1
```

The search returns vector `1`. The score is a distance: the smaller, the
closer.

## Common tasks

**Load many vectors.** Write a JSON file and load it.

```json
[
  {"id": "10", "vector": [0.1, 0.2, 0.3], "metadata": {"lang": "en"}},
  {"id": "11", "vector": [0.4, 0.5, 0.6], "metadata": {"lang": "de"}}
]
```

```bash
quicbaas vector batch-upsert demo --file vectors.json
```

**Search with a filter.** Every filter must match exactly.

```bash
quicbaas vector search hybrid demo --vector "0.1,0.2,0.3" --k 5 --filter lang=en
quicbaas vector search by-metadata demo --filter lang=en
```

**Change the metadata of a vector.** The vector itself stays the same.

```bash
quicbaas vector update-metadata demo 10 --metadata reviewed=yes
```

**Copy a namespace to a file and back.** Create the target namespace with the
same dimension first.

```bash
quicbaas vector admin export demo --output demo.json
quicbaas vector namespace create demo2 --dimension 3
quicbaas vector admin import demo2 --input demo.json
```

**Delete.** This happens at once and cannot be undone.

```bash
quicbaas vector delete demo 1
quicbaas vector namespace delete demo
```

All commands and flags are on [the CLI page](cli.md).

## From Go

The Go SDK has two vector clients, and they do not share namespaces.
`Search().Vector()` is the service this guide describes, with text IDs.
`Search().QRDBVector()` is go-qrdb's own vector service, with `uint64` IDs, on
REST, gRPC, QUIC, MCP, the Unix socket and the embedded node:

```go
vectors, err := client.Search().QRDBVector()
if err != nil {
    return err
}
_, err = vectors.UpsertVector(ctx, &quicbaas.QRDBUpsertVectorRequest{
    Namespace: "docs", ID: 1, Vector: []float32{1, 0, 0},
})
```

- Each call needs its own permission, for example `vector:upsert`, and carries
  the credentials of the SDK client. Over gRPC and the Unix socket it sends only
  the client's own bearer.
- An embedded client has no login. A call acts for the tenant its context names
  with `transport.ContextWithTenant(ctx, tenantID)` or the tenant of the
  authenticated user on the context, else for the client's `WithTenant` tenant.
  Two different tenants on one context, or an authenticated user without a
  tenant, are refused as forbidden; a call with no tenant as invalid input.
- A namespace of another tenant is reported as not found, never as forbidden.
- Over MCP an option the tool cannot carry is refused as invalid input, never
  dropped; [the API page](api.md) says which.
- While the server is sealed every call is refused, also on a client taken
  before the seal; after unseal it works again. After `client.Close()` every
  call returns a closed-client error.
- A client built with `NewClientWithTransport` gets a vector client only from a
  REST, QUIC or MCP transport.

## Troubleshooting

| What you see | What to do |
|---|---|
| The dimension of a vector is refused | Send vectors of the length given to `namespace create`. If you changed the embedding model, create a new namespace and load the vectors again |
| A search returns nothing | Check the namespace name with `namespace list`. Remove `--min-score`: it drops everything farther than its value |
| A search on one node of a cluster misses new vectors | They were written through another node. Run `index rebuild` for the namespace on the node that you search |
| A hybrid search returns fewer results than `--k` | The filter is applied after the search. Raise `--k` |
| `unsupported Vector method` on export or import | Use `--transport grpc` or the Unix socket |
| A progress call does not find the operation | The server was restarted, or another node ran the job. Start it again |
