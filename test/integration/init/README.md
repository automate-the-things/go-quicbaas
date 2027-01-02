# `quicbaasd init` integration tests

These tests run the real `quicbaasd` and `quicbaas` binaries: they initialize a
data directory, start the daemon on it and reach it over each transport. The
flags and the start contract are in [Bootstrap — CLI](../../../docs/bootstrap/cli.md).

## What the tests cover

### Barrier strategy and transport

`TestCanonicalInit_Matrix` runs 13 cells:

| Barrier strategy | Transports |
|---|---|
| `none` | `rest`, `grpc`, `quic`, `mcp`, `unix` |
| `passphrase` | `rest`, `grpc`, `quic`, `mcp`, `unix` |
| `shamir` | `rest`, `grpc`, `unix` |

A sealed `shamir` node serves `mcp` and `quic` only after its officers'
ceremony, and this matrix does not run the ceremony.

### Storage backend and transport

`TestBackendMatrix` runs 15 cells: the backends `memory`, `file` and `pebble`,
each over the five transports, with the barrier strategy `none`. A cell logs in
as the first administrator, writes a value with `quicbaas data put` and reads it
back with `quicbaas data get`.

`TestBackendMatrix_InitHonoursConfiguredBackend` checks that `quicbaasd init`
completes on each backend, and that `file` and `pebble` leave state on disk.

### Single tests

| Test | Checks |
|---|---|
| `TestCanonicalInit_NoneRejectsPINs` | `--so-pin` with `--barrier-strategy none` is refused |
| `TestCanonicalInit_UnsupportedHardwareGracefulSkip` | `pkcs11`, `tpm2`, `awskms`, `gcpkms`, `azurekv` and `vault` are refused as not yet wired |
| `TestCeremonyE2E_ShamirInitLeavesNothingOnDisk` | A `shamir` init records 2 of 3 and writes no share and no administrator certificate |
| `TestCeremonyE2E_SealedDaemonServesTheCeremonyOverCLI` | A sealed daemon answers `quicbaas init status`, and its sealed window does not refuse `quicbaas init officer register` |
| `TestCeremonyE2E_InitHelpDocumentsTheFlow` | `quicbaas init --help` names the ceremony commands |

`helpers_test.go` and `sdk_verify_test.go` test the helpers of this directory
and start no daemon.

## Steps of a barrier cell

1. **Init**: `quicbaasd init --config <file> --barrier-strategy <s> --data-dir <dir>`.
   The config file sets `iam.spiffe_trust_domain`. `passphrase` also gets
   `--so-pin`, `--user-pin` and `--passphrase`; `shamir` gets the two PINs,
   `--shares 3` and `--threshold 2`.
2. **Marker**: `<dir>/.quicbaasd_init_done` holds the strategy, the shares and
   the threshold. For `shamir`, no share is on disk.
3. **Start**: `quicbaasd start --data-dir <dir> --http-port <p> --grpc-port <p>
   --unix-socket <path>`. The gRPC port is `0` except in the `grpc` cells. MCP is
   turned on through `QUICBAAS_SERVER_MCP_ENABLED` and `QUICBAAS_SERVER_MCP_PORT`.
4. **Unseal** (`passphrase` only): the daemon starts sealed, and
   `quicbaas barrier unseal --passphrase` opens it over REST.
5. **Readiness**: `<dir>/certs/ca-chain.crt` exists,
   `https://127.0.0.1:<rest>/api/v1/health/ready` answers 200, and the listener
   of the transport answers. QUIC is REST over HTTP/3 on the UDP side of the
   REST port; the daemon has no other QUIC port.
6. **Certificates**: `ca-chain.crt` and `server.crt` are in `<dir>/certs`.
7. **SDK call**: `Health.Liveness` through the Go SDK over the transport. An
   `mcp` cell first checks that an `initialize` without credentials gets 401,
   then calls with the session of the first administrator.
8. **Marker defaults**: `credential_strategy` is `barrier` and `completed_at` is
   set.
9. **Stop**: `SIGTERM`, then `SIGKILL` after 20 seconds, which fails the cell.

## Running the tests

The tests need both binaries. `make integration-test-init` builds only
`quicbaasd`, so build the CLI first, or point `QUICBAAS_BINARY` at one:

```bash
make build-cli
make integration-test-init
```

To run the tests against binaries that are already built:

```bash
INTEGRATION_TEST=1 QUICBAASD_BINARY=$(pwd)/bin/quicbaasd \
    go test -v -tags integration -timeout 5m -count 1 \
    ./test/integration/init/...
```

## Environment variables

| Variable | Purpose |
|---|---|
| `INTEGRATION_TEST` | Required by every test that runs a binary; such a test fails without it. The make target sets it |
| `QUICBAASD_BINARY` | Path of `quicbaasd`; default `bin/quicbaasd` of the repository. The make target sets it |
| `QUICBAAS_BINARY` | Path of the `quicbaas` CLI; default `bin/quicbaas` of the repository |
| `QUICBAAS_TEST_TPM2_SOCKET`, `QUICBAAS_TEST_SOFTHSM2_MODULE` | When either is set, `TestCanonicalInit_UnsupportedHardwareGracefulSkip` skips |

The tests never look for a binary in `PATH`.

## Isolation

- Each cell has its own temporary data directory. The store, the keys, the
  certificates and the Unix socket (`d.sock`) are inside it.
- Ports are reserved for the length of a cell through `pkg/testutil/netport`.
- The daemon listens on 127.0.0.1, with discovery and the scheduler off.
- `t.Cleanup` stops the daemon when a cell fails, and prints the last 100 lines
  of its log.

## Files

| File | Content |
|---|---|
| `init_matrix_test.go` | The barrier matrix and the refusal tests |
| `backend_matrix_test.go` | The storage backend matrix |
| `ceremony_e2e_test.go` | The `shamir` init and the sealed daemon, through the CLI |
| `helpers.go` | Init, daemon start and stop, ports, probes and the marker |
| `sdk_verify.go` | The SDK `Health.Liveness` check of each transport |
| `officer_material.go` | The certificate signing request of a test officer |
| `exec_init.go` | Runs `quicbaasd` for the refusal tests; reads the hardware variables |
| `helpers_test.go`, `sdk_verify_test.go` | Tests of the helpers |
