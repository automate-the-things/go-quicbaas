# Codec — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How stored values are encoded. Feature folder: `docs/codec/`.

The codec is go-qrdb's. go-quicbaas embeds a go-qrdb node, and the node encodes
what it stores. For the formats and their settings see
[go-qrdb's documentation](https://github.com/automate-the-things/go-qrdb/blob/main/docs/).

```
client ──(transport encoding)──▶ go-quicbaas ──(Go values)──▶ embedded go-qrdb node
                                                              └─ go-qrdb codec ─▶ storage
```

Each transport has one fixed encoding:

| Transport | Encoding |
|---|---|
| REST | JSON |
| gRPC, Unix socket | Protocol Buffers |
| MCP | JSON-RPC |
| Embedded | None: Go values are passed in the process |

## What go-quicbaas does not have

- No codec service, SDK client or CLI command. `--output json` and
  `--output yaml` choose how the CLI prints a result, not how data is stored.
- No `codec:` configuration block.
- No codec negotiation on REST.

Tests keep it so: `TestConfig_NoCodecBlock` (`pkg/config`),
`TestSDK_NoCodecSurface` (`sdk/go`) and `TestREST_NoCodecSurface`
(`pkg/api/rest`).

## The package `pkg/codec`

`pkg/codec` is a parallel implementation that nothing imports.
`TestCodec_NoImporters` keeps it that way. Its removal is part of the `codec`
row of the [SPEC](../SPEC.md). Do not use it: hand Go values to the node and let
go-qrdb encode them.

A messaging channel has its own `codec` label for its payloads. That is a
[messaging](../messaging/) setting.
