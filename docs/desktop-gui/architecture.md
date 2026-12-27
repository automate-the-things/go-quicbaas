# Desktop GUI — Architecture

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Design, component boundaries and data flow. Feature folder: `docs/desktop-gui/`.

One Svelte console runs in two shells:

| Shell | Started by | How it reaches a server |
|---|---|---|
| Desktop window (Wails) | `quicbaas` with no subcommand | Go bindings in the same process, which call the Go SDK |
| Web console | `quicbaasd`, at `/ui/` | REST and server-sent events, to the server that served the page |

```
              console (one bundle, @quicbaas/sdk)
             /                                   \
   window.go bindings                        fetch + SSE
           |                                       |
   quicbaas process                          quicbaasd REST
   Go SDK client --- rest/quic/mcp ---> server
```

## Where the parts live

| Part | Place |
|---|---|
| Views, components, build and tests of the console | [automate-the-things/quicbaas-console](https://github.com/automate-the-things/quicbaas-console) |
| `@quicbaas/sdk` | `sdk/typescript/` |
| Desktop window and bindings | `cmd/quicbaas/gui_desktop.go`, `cmd/quicbaas/bindings_*.go` |
| Web console handler | `pkg/api/rest/ui/embed.go` |

This repository holds only a placeholder page in the two embed directories, so
a build made without the console's files shows that placeholder. See
[engineering](engineering.md#assets-are-embedded).

## Transport selection

`createClient` in `@quicbaas/sdk` returns the same `Client` interface for each
transport. Without a `transport` it picks `wails` when `window.go` exists, else
`rest`.

| `transport` | State |
|---|---|
| `rest` | implemented |
| `wails` | connection, SSH keys, and orchestration without workflows, creating or deleting tasks, and enabling, disabling or removing nodes; sign-in methods do nothing or refuse; every other family refuses the call |
| `mcp` | orchestration, projects, SDLC, accounts, prompts, barrier and ceremony; every other family refuses the call |
| `grpc-web`, `unix`, `quic` | stubs: calls to the server are refused |

So the desktop window covers those parts of orchestration and fleet, and SSH
keys. Everything else needs the web console.

## Trust boundary

- The files under `/ui/` are public. Each API call the page makes is
  authenticated and authorized by the server like any other REST call.
- The desktop window has no login. Its connection sends no credential and loads
  no TLS files. The Go SDK refuses to open a `grpc` or `unix` connection without
  a TLS configuration, so only `rest`, `quic` and `mcp` connect. Their TLS
  connections verify the server against the system's CA certificates; an
  `http://` address uses no TLS.
- SSH keys do not use that connection. They use the CLI's client: its default
  socket and the session saved by a CLI login, if there is one.
- The server embedded in the desktop process listens on the loopback address
  unless its `host` option names another, and keeps its data in memory.
