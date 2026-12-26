# RAG — API

> **Status: NORMATIVE** · Last verified: 2026-08-19
> The capability on every transport, with permissions. Feature folder: `docs/rag/`.


## Transport matrix

Every row below is derived from source, not from prose. The columns mean:

- **SDK method** — the method name `sdk/go/client/<pkg>` passes to
  `transport.Request(ctx, serviceName, "<method>", req)`.
- **REST route (transport)** — where `sdk/go/transport/rest` sends it.
- **Served?** — whether that exact method+path pair is registered in the
  server's route table (`pkg/api/rest/*.go`). A **no** is a live SDK-to-server
  mismatch, not a documentation gap.
- **gRPC** — whether `sdk/go/transport/grpc` routes the service through a typed
  handler. **Unix inherits this column exactly**: the Unix transport is gRPC
  over `AF_UNIX` and delegates every `Request` to it
  (`sdk/go/transport/unix/transport.go:114`).
- **QUIC** is likewise not a separate column: `sdk/go/transport/quic` embeds
  `*rest.Transport` and swaps only the `http.Client` for an `http3.Transport`
  (`sdk/go/transport/quic/transport.go:86`), so every QUIC row is its REST row
  carried over HTTP/3. See the caveat in
  [../multiprotocol-api/architecture.md](../multiprotocol-api/architecture.md):
  **no component in this repository serves HTTP/3 today.**
- **MCP** — whether the SDK routes the service to an MCP tool; the registered
  server-side tool names are listed above the table.
- **Embedded** — the `service/method` key registered in
  `sdk/go/transport/embedded/transport.go`.
- **Permission** — `resource:action` from
  `pkg/api/rest/routes_permissions_generated.go`.

### `quicbaas.RAG` — SDK package `sdk/go/client/rag`

Dedicated transport handlers: rest=yes, grpc=yes, mcp=derived; embedded routes registered: 2 (`rag` builds).

MCP tools: `quicbaas_rag_v1_RAGService_BuildContext`, `quicbaas_rag_v1_RAGService_Query` (derived from `RAGService`)

| SDK method | REST route (transport) | Served? | gRPC | MCP | Embedded | Permission |
|---|---|---|---|---|---|---|
| `BuildContext` | `POST /api/v1/rag/context` | yes | yes | yes | yes | `rag:query` |
| `Query` | `POST /api/v1/rag/query` | yes | yes | yes | yes | `rag:query` |

One service, every transport (#1611): `pkg/rag/ragservice` holds the only
`Query` and `BuildContext`. The REST handlers, the node's gRPC `quicbaas.rag.v1.RAGService` (`pkg/api/grpc/server_rag.go`,
registered by `registerRAGService`, authorized as `rag:query`) and the
embedded routes `quicbaas.RAG/Query` and `quicbaas.RAG/BuildContext`
(`sdk/go/transport/embedded/handlers_rag.go`) only convert their own types
and call it. Its typed errors come back as invalid input (no query, no
namespace, no results) or unavailable (Ollama or the vector store not
configured), on every transport.

The node also serves go-qrdb's own RAG service (`qrdb.v1` RAG) on REST,
gRPC, QUIC, Unix, MCP and the embedded transport, built over its go-qrdb
embedding service; each caller's documents live in the caller's own
(tenant, database). The Go SDK re-exports go-qrdb's `RAGClient` as
`quicbaas.QRDBRAGClient` (built with the `qrdb_vector` tag), reached with
`quicbaas.QRDBRAG(client)`: over REST and QUIC it uses the SDK's REST
transport, over MCP the SDK's MCP session, over gRPC and Unix go-qrdb's
client with the `WithAuthToken` bearer as authorization metadata, and
in-process the embedded servicer. `Client.RAG()` remains QuicBaaS's own RAG
pipeline.

On a clustered node `RAGIngestDocument` and `RAGDeleteDocument` are refused
with FailedPrecondition before any write: go-qrdb does not yet offer a write
that checks the document lease atomically, so two nodes could interleave the
chunks of one document. Queries and context assembly are served on a cluster;
ingest and delete are served on a single node. Over MCP an ingest with a
nonzero `ChunkMinSize` is refused with `QRDBRAGUnsupportedFieldError` before
any tool call, since go-qrdb's MCP ingest tool does not yet accept the field;
REST, gRPC, QUIC, Unix and the embedded transport forward it. The rag row
stays `in progress` until clustered ingest and delete are served and the MCP
tool forwards `ChunkMinSize` (#1672).

```go
// Build with -tags qrdb_vector.
rc, err := quicbaas.QRDBRAG(client)
if err != nil {
	return err
}
if _, err := rc.RAGIngestDocument(ctx, &quicbaas.QRDBRAGIngestRequest{
	DocumentID: "handbook",
	Namespace:  "docs",
	Text:       handbookText,
}); err != nil {
	return err
}
resp, err := rc.RAGQuery(ctx, &quicbaas.QRDBRAGQueryRequest{
	Query:     "How do I rotate a key?",
	Namespace: "docs",
	TopK:      3,
})
if err != nil {
	return err
}
for _, r := range resp.Results {
	fmt.Printf("%s#%d %.2f %s\n", r.DocumentID, r.ChunkIndex, r.Score, r.ChunkText)
}
```

## MCP

The node serves RAG over MCP on the two tools it derives from
`quicbaas.rag.v1.RAGService`, which the SDK's MCP transport calls for
`Query` and `BuildContext`:

| Tool | Description |
|------|-------------|
| `quicbaas_rag_v1_RAGService_Query` | All-in-one: embed → search → build context |
| `quicbaas_rag_v1_RAGService_BuildContext` | Build context from caller-provided results |

A tool's arguments are the gRPC request message (`RAGQueryRequest`,
`RAGBuildContextRequest` in `api/proto/rag.proto`) in protobuf JSON form,
and its result is the response message in the same form. Both are authorized
as `rag:query`. As over gRPC and REST, an omitted `minScore` takes the
server's default threshold and a sent `0` disables the filter.

```json
{
  "tool": "quicbaas_rag_v1_RAGService_Query",
  "arguments": {"query": "How does Raft work?", "namespace": "docs", "topK": 10, "includeCitations": true}
}
```

The indexing tools (`quicbaas_rag_index_file`, `quicbaas_rag_index_project`,
`quicbaas_rag_index_status`) have no gRPC method and stay registered by name.

## Performance Tips

1. **Appropriate top_k**: Start with 10, increase if context quality is low
2. **Token limits**: Match your LLM's context window (minus prompt/response)
3. **min_score**: Higher values (0.8+) for precision, lower (0.5+) for recall
4. **Batch queries**: For multiple queries, consider parallel tool calls

## Integration with Vector Tools

RAG tools work seamlessly with vector tools:

```
1. quicbaas_vector_upsert      - Index documents with embeddings
2. quicbaas_rag_v1_RAGService_Query - Search and build context
3. quicbaas_vector_get         - Retrieve specific vectors
```

See Vector Tools Reference for vector operations.
