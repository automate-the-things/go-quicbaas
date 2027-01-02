# Codec — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> How values are encoded, on the wire and in storage. Feature folder: `docs/codec/`.

The codec is go-qrdb's. go-quicbaas embeds a go-qrdb node and neither selects
nor configures the node's codec. For the formats and their settings see
[go-qrdb](https://github.com/jeremyhahn/go-qrdb).

```
client ──(transport encoding)──▶ go-quicbaas ──(entities or JSON bytes)──▶ embedded go-qrdb node ──▶ storage
```

## Transport encoding

Each transport has a fixed encoding. No setting changes it:

| Transport | Encoding |
|---|---|
| REST, QUIC (HTTP/3) | JSON, except where the content has its own format: object contents, event streams, OAuth form requests and the API documentation, for example |
| gRPC, Unix socket | Protocol Buffers. The Unix transport is gRPC over a local socket |
| MCP | JSON-RPC |
| Embedded | None: Go values are passed in the process |

Nothing is encoded between an embedded client and the service, so code must not
rely on what a round trip through JSON or Protocol Buffers does to a value: its
field order, zero values or number precision. See
[the transport model](../multiprotocol-api/architecture.md).

A REST handler encodes a JSON body with `RespondJSON` or `encoding/json`. A gRPC
handler returns its generated message. Neither picks a codec.

## Storage encoding

go-quicbaas writes records to the node in two ways:

- **Through a go-qrdb DAO** (`NewDAO` of go-qrdb's `sdk/go`): go-quicbaas hands
  over an entity and the DAO encodes it. `pkg/sdlc`, `pkg/fleet` and
  `pkg/profile` do this. None of them passes a codec option, so go-qrdb's
  default applies.
- **As JSON bytes in the key-value store**: the package encodes its own record
  with `encoding/json` and the node stores the bytes. The IAM storage backend
  (`pkg/iam`) does this.

## What go-quicbaas does not have

- No codec service, SDK client or CLI command. The `--output` flag of a command
  group (`json`, `yaml`, `table`) chooses how the CLI prints a result, not how
  data is stored: `quicbaas data get users user1 --output json`, for example.
- No `codec:` configuration block. A `codec:` block left in a configuration file
  is ignored; delete it.
- No codec negotiation. No served method reads a codec preference, in a REST
  header or parameter or in gRPC metadata.

These tests guard the configuration, the SDK, REST and the imports of
`pkg/codec`. No guard test covers the other transports:

| Test | Package | Fails when |
|---|---|---|
| `TestConfig_NoCodecBlock` | `pkg/config` | `Config` has a `Codec` field or a `codec` key, or a `Codec*` type is declared |
| `TestSDK_NoCodecSurface` | `sdk/go` | the package declares a `Codec*` name, or `client/codec` exists |
| `TestREST_NoCodecSurface` | `pkg/api/rest` | a function is named `HandleGetOptimized` or `setContentType`, or has `Codec` in its name |
| `TestCodec_NoImporters` | `pkg/codec` | a non-test file outside `pkg/codec` imports it |

## The package `pkg/codec`

`pkg/codec` is a parallel implementation (JSON, YAML, MessagePack and Protocol
Buffers) that nothing imports. Do not use it. Its removal waits for approval and
is part of the `codec` row of the [SPEC](../SPEC.md).

## Not this feature

- A messaging channel has a `codec` label for its payloads (`json`, `msgpack`,
  `protobuf`). That is a [messaging](../messaging/) setting.
- `pkg/storage/file` takes only its codec type from
  `github.com/jeremyhahn/go-codec`, to choose the file extension. It writes each
  value as the bytes it was given. Only tests import that package.
