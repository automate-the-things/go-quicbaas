# RAG — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

RAG finds the stored texts that fit a question and puts them into one block of
context. Give that block to a language model together with the question.

## Prerequisites

- A running server with vectors, and an Ollama server with an embedding model. See
  [Ollama](../ollama/user.md).
- A login with `rag:query`, and the permissions to write
  [vectors](../vector/user.md) and make [embeddings](../embeddings/user.md).

## First run

1. Embed a text. The answer holds the vector.

   ```bash
   quicbaas embedding generate "The office opens at nine." --output json
   ```

2. Create a namespace with the length of that vector, and store the vector with its
   text under the metadata key `content`:

   ```bash
   quicbaas vector namespace create docs --dimension 768
   quicbaas vector upsert docs 1 --vector "<the numbers>" \
     --metadata content="The office opens at nine."
   ```

3. Ask:

   ```bash
   quicbaas rag query "When can I visit the office?" --namespace docs --min-score 0
   ```

Embed the texts and the questions with the same model.

## Common tasks

| Task | How |
|---|---|
| Load many texts | Write a file with vectors and `content`, then `quicbaas vector batch-upsert docs --file vectors.json` |
| Show the sources | Store `file_path`, `start_line` and `end_line` too, and add `--include-citations` |
| Get context as JSON | `--template json` |
| Fit a small model | Lower `--max-tokens` |
| Use results from another search | `quicbaas rag context --results results.json`; see [the CLI page](cli.md) |
| Use RAG from an AI assistant | The MCP tool `quicbaas_rag_v1_RAGService_Query`; see [the API page](api.md#mcp-tools) |

## Troubleshooting

| What you see | Do this |
|---|---|
| No results | Lower `--min-score`, or set it to 0. The default 0.7 is strict, most of all in a namespace with L2 distance |
| Results without text | The vectors have no `content` in their metadata. Files loaded by the MCP index tools have none |
| Results that do not fit the question | Check that texts and questions use the same model |
| Ollama is not configured | See [Ollama](../ollama/user.md#1-configure-ollama) |
| The dimension is refused | Create the namespace with the vector length of your model |
| An index tool is refused | Set `rag.ingest_root` on the server to the folder that it may read, and restart |
