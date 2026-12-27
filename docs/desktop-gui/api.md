# Desktop GUI — API

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Feature folder: `docs/desktop-gui/`.

**No capability of its own.** The desktop application and the web console are
clients: everything they display is fetched from a feature that documents its
own transports. `sdk/go/client/` has no GUI service. The one route this feature
adds to the server serves the console's files.

| Capability | REST | gRPC | QUIC | MCP | Unix socket | Embedded SDK | Permission |
|---|---|---|---|---|---|---|---|
| Serve the web console | `GET /ui/*`; `/ui` redirects (302) to `/ui/` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | `MISSING` | none: the files are public, the API calls the page makes are not |

## The internal binding surface

The desktop application exposes Go methods to the console through the Wails
runtime, called in-process, never over a socket. `launchGUI` in
`cmd/quicbaas/gui_desktop.go` constructs eight binding objects:

| Binding | Fronts | Documented in |
|---|---|---|
| `ConnectionBinding` | server address and transport | [`../multiprotocol-api/`](../multiprotocol-api/api.md) |
| `OrchestratorBinding` | jobs, tasks, attention items, session and node lists, backends, spend and cost settings, inference, worker image; no workflow methods | [`../software-factory/`](../software-factory/api.md) |
| `SessionBinding` | spawn, prompt and close a session; its history, conversation and event subscription | [`../software-factory/`](../software-factory/api.md) |
| `FleetBinding` | fleet registry queries and heartbeat | [`../agent-fleet/`](../agent-fleet/api.md) |
| `EmbeddedServerBinding` | in-process server control | [`../composition/`](../composition/api.md) |
| `FleetDeployBinding` | remote fleet node deployment | [`../agent-fleet/`](../agent-fleet/cli.md#fleet-deploy) |
| `SSHKeysBinding` | server-held SSH keys | [`../ssh/`](../ssh/api.md) |
| `AgentCatalogBinding` | agent definitions and agent pools | [`../software-factory/`](../software-factory/api.md) |

These are **not a public API**: they are not versioned and not reachable from
outside the process. Programs use the Go SDK
([`../go-sdk/`](../go-sdk/api.md)) or one of the transports.

## Where the data comes from

The orchestrator, session, fleet, fleet-deploy and agent-catalog bindings share
the one `ConnectionBinding`, so their panes talk to the same server over the
same transport. A fleet deploy itself runs over SSH from the desktop process and
uses the connection only to wait for the node to come online. `EmbeddedServerBinding` and `SSHKeysBinding` do not use that
connection; see [engineering](engineering.md#the-eight-bindings).

In a browser the console calls the REST API of the server that served it. The
permissions that apply are those of the signed-in principal, as at the CLI.
