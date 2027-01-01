# Testing: engineering

> **Status: REFERENCE** · Last verified: 2026-12-27
> How to write and run go-quicbaas tests: every transport, the server suites,
> module downloads in test images, test ports, and the UI wire contract.

## Multi-Protocol Integration Test Guide

A feature served on several transports is tested on each of them with the same
assertions.

### Overview

| Protocol | Transport | SDK client option |
|----------|-----------|-------------------|
| **Embedded** | In-process call | `quicbaas.WithEmbedded(svc)` |
| **REST** | JSON over HTTPS | `quicbaas.WithREST()` |
| **gRPC** | HTTP/2 and Protobuf, TLS | none (the default) |
| **QUIC** | The REST API over HTTP/3, on the UDP side of the REST port | `quicbaas.WithQUIC()` |
| **Unix Socket** | gRPC over a Unix domain socket, with TLS | `quicbaas.WithUnix(socketPath)` |
| **MCP** | JSON-RPC 2.0 over HTTPS | `quicbaas.WithMCP()` |

### Authenticating Data-Plane Calls

`helpers.IntegrationTLSConfig()` gives you server trust only. It sends no client
certificate and no bearer. Every entity and batch RPC or route is
permission-gated, so a call made over it alone is refused as `Unauthenticated`
(gRPC) or `401` (REST) before any handler runs. Only public methods such as
Health succeed.

Suites that read or write entities act as the **data-plane principal**:

- `helpers.DataPlaneGRPCCredentials(t)`: pass it to the dial as
  `grpc.WithPerRPCCredentials(...)`.
- `helpers.NewDataPlaneHTTPClient(t, timeout)`: the `NewHTTPClient` client
  with the bearer set on every request.
- `helpers.AuthDataPlane(t, baseURL)`: the raw bearer.

On first use in a test process, the system admin creates three things on the
first REST endpoint's cluster:

1. a tenant named `itest-dp-<unixnano>`;
2. a role named `integration-data-plane` (id `integration-data-plane-<tenant>`,
   because qrdb claims role ids across all tenants) holding exactly
   `dataplane.Permissions`
   (`kv:get`, `kv:put`, `kv:delete`, `kv:list`, `kv:range`, `batch:execute`);
3. a PIV user bound to that role.

`helpers.DataPlaneGRPCCredentialsE(ctx)` returns an error instead of failing the
test, for use in a goroutine. `helpers.DataPlaneTenantID` gives the tenant.

A suite that uses these helpers calls `helpers.ReleaseDataPlaneTenants()` in its
`TestMain`, after `m.Run`, so that the tenant is removed.

The bearer is cached and renewed by PIV login when it expires. The principal
is neither anonymous nor the system admin, so a test still fails if a route
starts requiring a permission outside that set.
`pkg/api/grpc`'s `TestAuthorizationInterceptor_IntegrationDataPlaneRole` pins
`dataplane.Permissions` to the server's authorization mapping in the unit tier.

### Protocol Adapter Template

#### File Structure

```
test/integration/myfeature/
├── main_test.go           # TestMain
├── multiprotocol_test.go  # the same tests on every protocol
└── helpers.go             # feature-specific helpers (optional)
```

The build tag is `//go:build integration`. Add another tag only when the code
under test needs it.

#### Complete Template

`test/integration/cache/multiprotocol_test.go` is a complete suite to copy.
Its shape is one interface, one adapter type for each protocol, and tests that
see only the interface:

```go
type myFeatureProtocol interface {
	Setup(t *testing.T, ctx context.Context) error
	Teardown(t *testing.T) error
	DoOperation(ctx context.Context, req *MyRequest) (*MyResponse, error)
	Name() string
}

func TestMultiprotocol_MyFeature(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	for _, protocol := range getAllProtocols() {
		t.Run(protocol.Name(), func(t *testing.T) {
			err := protocol.Setup(t, ctx)
			require.NoError(t, err, "%s protocol must be available", protocol.Name())
			defer func() { assert.NoError(t, protocol.Teardown(t)) }()

			testBasicOperation(t, ctx, protocol)
		})
	}
}
```

`MyRequest`, `MyResponse` and `getAllProtocols` belong to the suite.

Each adapter takes its endpoint and connection from
`test/integration/helpers`:

| Protocol | Endpoint | Environment variable, node *n* (1 to 3) | Connection |
|---|---|---|---|
| gRPC | `GetClusterEndpoints()` | `QUICBAAS_NODEn_GRPC`, then `QUICBAAS_NODEn` | `SetupGRPCConnectionToEndpoint(t, ctx, endpoint, opts...)` |
| REST | `GetRESTEndpoints()` | `QUICBAAS_NODEn_URL` | `NewHTTPClient(timeout)` or `NewDataPlaneHTTPClient(t, timeout)` |
| QUIC | `GetQUICEndpoints()` | `QUICBAAS_NODEn_QUIC` | SDK client with `QUICTLSConfig(base)` |
| MCP | `GetMCPEndpoints()` | `QUICBAAS_NODEn_MCP` | SDK client |
| Unix Socket | `GetUnixSocketEndpoints()` | `QUICBAAS_NODEn_UNIX` | gRPC dial or SDK client, `ServerName` set to `localhost` |
| Embedded | none | `QUICBAAS_EMBEDDED_ENABLED=true` | `SetupEmbeddedServer()`, then `GetEmbeddedService(t)` |

- Every network client needs the TLS configuration of
  `helpers.IntegrationTLSConfig()`: a plain `http.Client` does not trust the
  integration CA.
- `SetupGRPCConnectionToEndpoint` sets TLS but no credential. Pass
  `grpc.WithPerRPCCredentials(helpers.DataPlaneGRPCCredentials(t))`.
- `QUICTLSConfig` clears the ALPN list, so that the SDK selects HTTP/3.

An SDK client on one transport, here MCP:

```go
tlsCfg, err := helpers.IntegrationTLSConfig()
require.NoError(t, err)

client, err := quicbaas.NewClient(helpers.GetMCPEndpoints()[0],
	quicbaas.WithMCP(),
	quicbaas.WithTLSConfig(tlsCfg),
	quicbaas.WithAuthToken(token),
)
require.NoError(t, err)
```

### Testing Patterns

#### Table-Driven Tests

```go
func testBasicOperation(t *testing.T, ctx context.Context, protocol myFeatureProtocol) {
	tests := []struct {
		name    string
		req     *MyRequest
		wantErr bool
	}{
		{name: "valid request", req: &MyRequest{Field: "value"}},
		{name: "empty request", req: &MyRequest{}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := protocol.DoOperation(ctx, tt.req)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, resp)
		})
	}
}
```

#### Concurrent Operations

Collect errors in the goroutines and report them from the test goroutine:
`require` and `t.Fatal` must not run in any other goroutine.

```go
func testConcurrentOperations(t *testing.T, ctx context.Context, protocol myFeatureProtocol) {
	const concurrency = 10
	var wg sync.WaitGroup
	errs := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := protocol.DoOperation(ctx, &MyRequest{Field: "value"}); err != nil {
				errs <- err
			}
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent operation failed: %v", err)
	}
}
```

### Best Practices

1. **Include every protocol that serves the feature.**
2. **Use typed errors**, never an inline `fmt.Errorf`, for error returns.
3. **Fail when a protocol is not available.** A setup error is a test failure,
   not a skip: a skipped transport hides a broken one.
4. **Keep assertions protocol-agnostic.** The test logic is the same for all.
5. **Clean up in `Teardown`.** Close every connection and client.
6. **Use the helpers** for endpoints, trust and credentials.
7. **Set a timeout on every context** (5 minutes is typical).

### Embedded Protocol Notes

- The embedded client needs a `service.QuicBaaS` in the same process.
  `helpers.SetupEmbeddedServer()` starts one in `TestMain` when
  `QUICBAAS_EMBEDDED_ENABLED` is `true`; call `helpers.TeardownEmbeddedServer`
  when the suite ends. `helpers.IsEmbeddedAvailable()` tells whether to include
  the protocol.
- A unit test can pass its own implementation of the interface.
- `WithEmbedded` covers the QuicBaaS services. The go-qrdb sub-client needs
  `quicbaas.WithEmbeddedQRDB` as well.

```go
client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(svc))
```

See also the [integration test overview](../../test/integration/README.md).

## ARM64 node roles

The `arm64-node-roles` job in `ci.yml` runs the Raspberry Pi control-plane,
compute, and gateway cases on native Linux ARM64. It starts a fresh embedded
QuicBaaS node for each role using the file-backed standalone profile shared by
the Pi templates. Each node must start, expose its datastore, and pass the
embedded readiness check. [Raspberry Pi 4 role templates](https://github.com/automate-the-things/go-trusted-platform/tree/main/configs/platform/templates/dedicated/raspberrypi/rpi4)

From the repository root, run this with the project's Go toolchain on a Linux
ARM64 machine:

```sh
make integration-test-arm64-node-roles
```

On Linux x86-64 with `qemu-aarch64` installed, run the same ARM64 build under
user-mode emulation:

```sh
GOFLAGS=-exec=qemu-aarch64 make integration-test-arm64-node-roles
```

## Phase F Integration Tests: Standalone + Cluster + Seal/Hardware

These suites run quicbaas on go-qrdb with real services.

### Test suites

`make integration-test` runs every package under `test/integration/` plus the integration-tagged end-to-end tests in `cmd/quicbaasd` (the SDLC loop and webhook suites); `make integration-test-quicbaasd` runs that package alone.

#### Standalone (no-Raft, in-process)

Location: `test/integration/standalone/` (`TestStandalone_*`). The cases need
no container, but each starts a real embedded `server.Server` backed by the
qrdb engine on PebbleDB in its own `t.TempDir()` data directory, so they run in
the integration tier, not the unit tier. `make integration-test-standalone`
(the generic `integration-test-%` rule) runs `./test/integration/standalone/...`
in the integration container; the `go test` line runs the same cases directly:

```
make integration-test-standalone
go test -count=1 -tags integration -run 'TestStandalone_' ./test/integration/standalone/
```

Covers:
- KV put/get/delete and prefix scan through the real qrdb engine
- Data persistence across a server restart (PebbleDB recovery)
- Secrets store/get/delete (KV-backed secrets manager)
- Scheduler job create / get (KV-backed persistence)
- Passphrase-sealed start: `TestStandalone_PassphraseSealedStartServesKV` —
  a server started under a passphrase barrier unseals and serves KV.
- At rest: `TestStandalone_AtRest_SentinelAbsentFromDisk` restarts a
  passphrase-sealed server so PebbleDB flushes its WAL into a table, then
  scans every file for a plaintext sentinel.

#### Clustered (3-node Raft, docker-compose)

Location: `test/integration/cluster/`. The stack is
`test/integration/docker-compose.cluster.yml`; it needs Docker with Compose v2.

| Target | What it does |
|---|---|
| `make integration-test-cluster` | Builds and starts nodes 1 to 3, adds node 4 through the AddNode API, runs the package with the `integration` tag, removes the stack |
| `make integration-test-cluster-failover` | Builds one image, starts nodes 1 to 3, checks formation and a replicated write, stops the leader's container, then checks that the survivors elect a leader, keep the data and accept writes |
| `make integration-test-cluster-scheduler` | Checks that a cluster-wide scheduler job fires once per tick, before and after the leader's container is stopped |
| `make integration-test-cluster-membership` | Runs only `TestQRDBCluster_DynamicMembership`, against a cluster that already runs |

The failover tests carry the build tag `deployment_proof` and the scheduler
tests `scheduler_proof`, so only their own targets compile them. The Makefile
stops the leader, because the test runner has no access to the Docker socket.

The targets that start a stack set these variables. Set them yourself for
`integration-test-cluster-membership` or a direct `go test`:

| Variable | Purpose | When it is not set |
|---|---|---|
| `QUICBAAS_NODE1_URL`, `QUICBAAS_NODE2_URL`, `QUICBAAS_NODE3_URL` | REST endpoints of nodes 1 to 3 | The `TestQRDBCluster_*` tests are skipped |
| `QUICBAAS_NODE4_URL` | REST endpoint of node 4 | The dynamic-membership test is skipped |
| `QUICBAAS_NODE{1,2,3}_DATADIR` | Host paths of the node data directories | The at-rest check is skipped |

The `TestQRDBCluster_*` tests cover:

- 3-node replication: write on node 1, read from nodes 2 and 3.
- At-rest encryption on nodes 1 to 3: the sentinel is absent from the raw files.
- Dynamic membership: node 4 joins, catches up, and its writes replicate back.

`TestQRDBCluster_LeaderFailoverRecovers` stops no node itself. The proof that
the cluster survives the loss of its leader is
`integration-test-cluster-failover`.

#### Seal / Hardware (cloud KMS + hardware HSM)

Location: `test/integration/seal/`

| Target | Barrier strategies | Stack |
|---|---|---|
| `make integration-test-seal` | awskms (against an emulator) and Vault | `docker-compose.seal.yml` |
| `make integration-test-seal-hardware` | TPM 2.0 (swtpm) and PKCS#11 (SoftHSM2) | `docker-compose.seal-hardware.yml` |

The strategies come from the server's own factories. TPM 2.0 is always compiled
in (`pkg/server/seal_factories.go`). AWS KMS, Azure Key Vault, GCP KMS, PKCS#11
and Vault are each behind a build tag (`pkg/server/seal_factory_<backend>.go`),
and the tests of a strategy carry its tag too, so the images are built with the
tags of the strategies under test.

### Configuration: deployment_id

All nodes in a Raft cluster **must agree on the same `deployment_id`**.
Set it explicitly in the quicbaas YAML configuration:

```yaml
raft:
  node_id: 1
  deployment_id: 42      # must match on every node in the cluster
  raft_address: "node1:63101"
  join_addresses:
    - "1=node1:63101"
    - "2=node2:63101"
    - "3=node3:63101"
```

If `deployment_id` is omitted, it is `node_id`, or 1 when that is also zero.
This suits a single node only. **Do not rely on this fallback in a
cluster**: nodes with different `node_id` values would derive different
`deployment_id` values and refuse to cluster.

`quicbaasd` also reads it from the environment variable
`QUICBAAS_RAFT_DEPLOYMENT_ID`.

### Passphrase barrier auto-unseal

A server with a passphrase barrier unseals itself at start when it is given the
passphrase at construction:

```go
srv, err := server.NewServer(cfg,
    server.WithSealPassphrase([]byte("my-operator-passphrase")),
)
```

`quicbaasd init --barrier-strategy=passphrase` does this for the server it
starts to bootstrap IAM. The daemon itself reads no passphrase.

Without a passphrase:

- an embedded server refuses to start, with `EmbeddedSealedBootError`;
- a daemon starts sealed. It serves only the barrier, ceremony and health
  surface until an operator unseals it with `quicbaas barrier unseal` or
  `quicbaas barrier unseal-shares`.

## Private modules in the Docker test builds

The integration, seal and e2e images run `go mod download` during their build,
against the module proxy and the checksum database. Every module resolves from
there, so no module needs a credential and none reaches an image build.

### The gomodauth secret file

The compose files hand BuildKit a `gomodauth` secret, and the Dockerfiles mount
it for their module download. Both keep that secret mount and its path, so the
file must exist when a build starts.

`make stage-gomodauth` creates it at `$(GOMODAUTH_ENV)` (default
`/tmp/quicbaas-<run id>-gomodauth.env`, outside the build context), empty and
0600. An existing file is emptied and chmodded to 0600 rather than reused as it
was. Nothing is written into it, whatever credential the environment holds.

A file CI hands in through `MODULE_ENV_FILE` belongs to the caller: no target
stages into it or empties it, so it is left as it was handed over. When
that variable is set, `GOMODAUTH_ENV` is that file.

Override (make variable or environment):

- `GOMODAUTH_ENV`: where the secret file is staged. The default differs for
  each run, because a run empties its file when its build finishes. Keep the
  paths distinct when two runs share a host. A compose file used without `make`
  falls back to `/tmp/quicbaas-gomodauth.env`.

### Which targets stage it

- `integration-test`, and so every `integration-test-<pkg>`
- `integration-test-sdk-go`
- `integration-test-merge-result`
- `integration-test-seal`
- `integration-test-tenantbarrier`
- `integration-test-containerruntime`
- `integration-bench`
- `integration-images`
- `deps-check` and `it-image-gocache`, unless `MODULE_ENV_FILE` is set

The test targets empty the file once their images are built, and also from an
EXIT trap armed before the build starts, so a failed build, a Ctrl-C or a
cancelled job empties it too. `make clear-gomodauth` empties it by hand (and
creates it 0600 when it is absent).

Every image those targets build is handed the secret by its compose file and
mounts it for its module download -- including the seal stack's
`Dockerfile.seal`, which builds its siblings from the `workspace` context and
fetches every other module through the proxy.

### The gate

`make verify-gomodauth` pins this contract against a faked Docker. It needs
`GOMODAUTH_TOKEN_FILE`, the path of a decoy token file relative to the gate's
own temporary home directory:

```
make verify-gomodauth GOMODAUTH_TOKEN_FILE=.gate/tokens.env
```

It checks that:

- no credential reaches an image build, whatever the environment holds: the
  file stays empty, and nothing reaches the log or a docker command line;
- the file mode, 0600, including over an existing world-readable file;
- each target's build sees an empty file and leaves it empty, also when it is
  interrupted mid-build;
- every image built from the staged compose files mounts the secret, so each
  keeps a path to the file.

It drives `integration-test` with `GOMOD_BACKUP`/`SDK_GOMOD_BACKUP` pointed
inside its own workspace, so a real run's go.mod backups are never touched.

## Allocating Ports in Tests

Tests that hand a port number to a server which binds it later must draw the
number from `pkg/testutil/netport`. Do not listen on `:0` and close the
listener.

### Why not `:0`

Listening on `127.0.0.1:0`, reading the kernel's choice and closing the listener
is check-then-act where the check *releases* the resource. From the close until
the server binds, the port is genuinely free and anything on the host may take
it. Nothing in the caller can shrink that interval to zero.

`pkg/server` starts many servers in its tests, and several test runs can share
one machine. A lost port then fails a test with `bind: address already in use`
in a package the change never touched.

### What `netport` guarantees

`netport.Reserve` hands back a port that is

1. **outside the kernel's ephemeral range** (read from
   `/proc/sys/net/ipv4/ip_local_port_range`), so no `:0` bind and no outbound
   connection anywhere on the host can be assigned it;
2. **locked host-wide** with `flock(2)` on a per-port file under a per-user temp
   directory, so no other cooperating test binary of the same user draws it. The
   kernel drops the lock when the process dies, so a killed run leaves nothing
   stale; and
3. **proven free on both TCP and UDP** at draw time — a qrdb REST listener takes
   TCP *P* and its HTTP/3 sibling takes UDP *P*, and the two namespaces are
   independent.

A reservation lasts until `Release`. `MustReserve` registers the release as a
test cleanup, which runs *after* the test's own cleanups — that is, after the
server holding the port has shut down.

What remains is a process deliberately binding a specific port in the reserved
window mid-run. That is not a race decided by chance.

### Using it

```go
port := netport.MustReserveOne(t)              // one port, released at test end
ports := netport.MustReserve(t, 3)             // n distinct ports
addr := netport.MustReserveLoopbackAddr(t)     // "127.0.0.1:<port>"

ports, err := netport.Reserve(1)               // no *testing.T available
defer netport.Release(ports...)
```

Inside `pkg/server`, `getFreePort` / `getFreePorts` already delegate here; keep
using them.

### In the integration tree

`test/integration` reserves through `netport` too: the matrix's
`allocPortBundle` and every suite that hands a Raft port to an embedded server.
The container boundary does not make the reservation moot. The integration
suite execs its daemons, and boots its embedded servers, inside the same
container as the test binary, so they share its `os.TempDir()` and with it the
lock directory; parallel test packages in that container coordinate through it
the same way unit packages on a host do. Helpers that run from `TestMain`, with
no `*testing.T`, call `netport.Reserve(1)` and hold the reservation for the life
of the process.

### When you do not need it

A server that binds `127.0.0.1:0` **itself** and reports its address afterwards
has no window to lose — there is no interval in which the port is unheld. Prefer
that shape when the API allows it, and reserve a number only when the port has
to be known before the bind.

Better still, bind nothing. A `pkg/server` test that never talks to the network
should set `cfg.Server.REST.Enabled`, `GRPC.Enabled` and `MCP.Enabled` to
`false`. Standalone mode has no Raft host, so the embedded node then opens no
listener and the test has no port to lose.

### Bounds

The window is 8192 ports immediately below the ephemeral range (24576–32767 on a
default Linux kernel), falling back to the space above the range on a host whose
ephemeral range starts too low. `ExhaustedError` splits its count into ports
already reserved (a leak, or too many tests in flight) and ports occupied by
something outside the mechanism (the window overlaps a service range on this
host).

The package is unix-only: the cross-process reservation is `flock(2)`.

## The UI wire contract

`pkg/uicontract` compares the TypeScript SDK's hand-written response types
against the Go structs the server serialises, and fails when the two disagree
about a field name.

Run it with `make test-uicontract`. It has no build tag, so `make test` runs it
too.

### The defect class it exists for

The Go structs are mirrored by hand in the TypeScript SDK
(`sdk/typescript/src/types.ts`, `agents.ts` and `sdlc.ts`), and a mirror that
drifts still compiles. For example:

- the browser reads `session.last_active`,
- TypeScript confirms the field is declared,
- at runtime the server sends `last_activity`,
- the component renders `undefined` as a dash,
- every layer reports success.

### Why the Go structs are the source

They are what `encoding/json` writes onto the wire. The TypeScript types are a
*claim* about that wire, and the frontend store's own interfaces are a second
claim about the first. A test driven from either TypeScript layer would miss
the defect, because the TypeScript does declare the field the UI reads.

So the Go side is read by reflection — exact, not parsed — and the TypeScript
side is read as text.

### What it checks

For each binding (a TypeScript interface paired with a Go struct):

1. **Every field the interface declares is a field the struct writes.**
2. **A rename is allowed only if it is declared *and* performed.** The SDKs
   deliberately expose `SessionInfo.state` as `status` and
   `SessionInfo.last_activity` as `last_active`. The Go client does the rename
   in `SessionStatusWire.Response()` and the Wails binding does it in
   `OrchestratorBinding.ListSessions`; the TypeScript SDK does it in
   `sdk/typescript/src/rest.ts`. A declared rename with no mapping in the
   TypeScript SDK fails.
3. **`absent` entries are debts, not passes.** A field the server provably
   does not send may be recorded with the reason, and the test asserts it
   really is missing — so the entry must be deleted the moment the server
   starts sending it.

### What it cannot check

Name drift only. A field can exist and mean something other than what the
reader assumes. `spawned_job_id` and `assigned_to` both exist on the Go `Task`,
and both can be empty on a completed task:

- `spawned_job_id` is the **open** attempt. `recordAttemptHistory` clears it
  when an attempt concludes.
- `assigned_to` is the **claimant**. The dispatcher's own path never writes it.

A component test that asserts what the column renders for a completed task
guards that. The console and its component tests are in the
[quicbaas-console](https://github.com/automate-the-things/quicbaas-console)
repository.

### Adding a binding

Add an entry to `bindings()` in `pkg/uicontract/wire_contract_test.go`. The
parse only reads flat interfaces and fails loudly on a nested one rather than
silently skipping fields, and `TestBindingsNameRealTypes` fails if a binding
names a type that no longer exists — a contract test that checks nothing is
worse than none, because it reports success.
