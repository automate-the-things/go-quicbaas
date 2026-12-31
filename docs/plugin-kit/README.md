# Plugin kit

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists. Plan: [3571](../plans/3571.md).

## Scope

`sdk/go/plugin` is what a plugin author imports. The contract (the manifest schema, `plugin.v1`, the plugin and host types, the test host) is go-qrdb's and is re-exported here; go-quicbaas adds a host client configured from the plugin channel and the plugin's identity, with a test harness that runs a plugin against the test host. The helpers for kinds, change feeds and the call context arrive with their own features.

## On main

- The [API proto artifact](#api-proto-artifact).
- `WithHostSocket` in `sdk/go` configures a client from a unit's environment: the Unix transport to `$QUICBAAS_HOST_SOCKET`, with mutual TLS from `$QUICBAAS_IDENTITY_CERT`, `$QUICBAAS_IDENTITY_KEY` and `$QUICBAAS_IDENTITY_CA`. The certificate and key are read again on every handshake. Nothing on main sets these variables or serves that socket yet.
- `sdk/go/plugin` and the `quicbaas plugin` commands do not exist.

## Acceptance

This feature is done when all of the following hold.

`sdk/go/plugin` re-exports go-qrdb's plugin contract and adds what go-quicbaas serves. It builds a plugin that passes the conformance suite using only `sdk/go` imports, and the same source runs in process or sandboxed; the harness runs it against the test host with no privileges; the reference plugin passes on every merge

An architecture test in the kit's template refuses an import outside `sdk/go`. The manifest schema and the `plugin.v1` protos are go-qrdb's and are published as their own versioned artifact, so a plugin in another language needs only gRPC on the plugin channel, its identity, the call-context token and the `plugin.v1` handshake, and no SDK of ours; go-qrdb `plugin-contract` proves it with a reference plugin in a language we ship no SDK for. The TypeScript SDK is the second kit

`quicbaas plugin init`, `plugin run` (against the test host), `plugin package` and `plugin conformance`

The helpers for kinds, change feeds and the call context are added to the kit by `plugin-kinds`, `plugin-events` and `plugin-call-context`

Seam (consumer row): go-qrdb `plugin-contract`

Depends on `plugin-manifest` and `plugin-namespace`

## API proto artifact

`make proto-publish` builds the API proto artifact. The release workflow runs it and attaches the artifact to the release. The artifact is `go-quicbaas-protos-<version>.tgz` with its `.sha256`: every `.proto` under `api/proto` and the go-qrdb protos they import (`pkg/api/grpc/proto/qrdbv1/authz.proto`), each at its import path, with `descriptor_set.binpb` (imports and source info included) and `VERSION`. The well-known types are left out because protoc ships them. A plugin in any language compiles its own proto against the unpacked artifact alone (`protoc -I <unpacked>`). The builder, `scripts/release/protopack`, refuses an artifact that is missing a file one of its protos imports, whose descriptor set does not list exactly its protos, or that carries anything else; `go run ./scripts/release/protopack -check <artifact>` checks one alone. `make integration-test-plugin-kit` packs the tree and compiles a fixture plugin proto against the artifact, and runs the `WithHostSocket` tests.
