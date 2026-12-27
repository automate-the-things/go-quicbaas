# Desktop GUI — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Implementation contract for the Wails desktop application and its bindings.
> Feature folder: `docs/desktop-gui/`.

## Start-up

`main` in `cmd/quicbaas/main.go` decides before cobra parses anything:

1. `isGUIOnly` is true when the arguments hold no subcommand and no help or
   version request. Global flags and their values are skipped.
2. `hasDisplay` looks for a display. Without one the process prints
   `cannot launch desktop GUI — no graphical display detected` and exits **2**.
3. `launchGUI` opens the window. In a build without the `desktop` tag it
   returns `GUIUnavailableError`, the process says to rebuild, and exits **2**.

| System | A display is present when |
|---|---|
| Linux | `DISPLAY` or `WAYLAND_DISPLAY` is set, or an X11 or Wayland socket exists |
| macOS | `SSH_TTY` is not set |
| Windows | always |

Both cases of exit 2 are part of the contract: a wrapper can tell "cannot start
here" from an ordinary failure (exit 1).

## Building

| Target | Result |
|---|---|
| `make build-cli` | `quicbaas` with the desktop application, tags `desktop production webkit2_41` added to the default ones; needs CGO, `libgtk-3-dev` and `libwebkit2gtk-4.1-dev` |
| `make build-daemon` | `quicbaasd` with the web console |
| `make build` | both, and `quicbaas-git-sign` |
| `make build-desktop`, `make build-desktop-linux` | aliases of `make build-cli` |
| `make build-desktop-mac`, `make build-desktop-windows` | not wired: they fail and say to build on that system |
| `make test-desktop` | the Go tests of the desktop-tagged client |

`cmd/quicbaas/gui_desktop.go` carries `//go:build desktop` and
`cmd/quicbaas/gui_stub.go` the opposite.

## Assets are embedded

The console is built in
[automate-the-things/quicbaas-console](https://github.com/automate-the-things/quicbaas-console),
not here. This repository keeps a placeholder `index.html` in two embed
directories:

| Directory | Embedded in | By |
|---|---|---|
| `cmd/quicbaas/frontend/dist` | `quicbaas` | `cmd/quicbaas/gui_desktop.go` |
| `pkg/api/rest/ui/dist` | `quicbaasd` (tag `rest`) | `pkg/api/rest/ui/embed.go` |

**Whatever is in `dist` is shipped without a warning.** A release build copies
the console's `dist/` into both directories before the Go build.

The server answers an unknown path under `/ui/` with `index.html`. The entry
page is sent with `Cache-Control: no-cache`; files under `assets/` are cached
as immutable for one year.

## The eight bindings

| Binding | Constructor | Surface it fronts |
|---|---|---|
| Connection | `NewConnectionBinding(log)` | server address and transport |
| Orchestrator | `NewOrchestratorBinding(log, conn)` | orchestration operations |
| Sessions | `NewSessionBinding(log, conn)` | spawn, prompt, close, history, conversation, event subscription |
| Fleet | `NewFleetBinding(log, conn)` | fleet registry queries and heartbeat |
| Embedded server | `NewEmbeddedServerBinding(log)` | in-process server control |
| Fleet deploy | `NewFleetDeployBinding(log, conn)` | remote deployment |
| SSH keys | `NewSSHKeysBinding(log)` | server-held SSH keys |
| Agent catalog | `NewAgentCatalogBinding(log, conn)` | agent definitions and pools |

A binding that reads the connected server takes `conn`. If it built its own
client, half the panes would talk to one server and half to another.

- `ConnectionBinding.Connect` takes an address, a transport and a tenant ID.
  The transport is `grpc` (also when empty), `rest`, `quic`, `unix` or
  `mcp`. The tenant ID is not used. An `http://` or `https://` address with
  `grpc` uses REST. It passes no TLS configuration and no credential to the
  client. The SDK's `grpc` and `unix` transports require a TLS configuration,
  so connecting with them fails.
- `EmbeddedServerBinding` runs one server at a time with in-memory storage and
  REST with TLS; the other API listeners are off. The CA is created in the data
  directory:

| Start option | Default |
|---|---|
| `data_dir` | a temporary directory, removed on stop |
| `host` | `127.0.0.1` |
| `rest_port` | `0`: a free port |
| `log_level` | `error` |

- `SSHKeysBinding` gets its client the way `quicbaas ssh` does, with every
  global flag at its default: the Unix socket in the home directory, the CA
  certificate from `./data/certs/ca-chain.crt` and the session saved by a CLI
  login. Keys are in the `user` scope; the owner is `$USER`, else `$LOGNAME`,
  else `default`.

Failed calls reach the console as `{code, status, message}` when the error is a
`QBError`, else as plain text (`formatGUIError`).

A changed binding signature breaks the console at run time, not at compile
time: change `sdk/typescript/src/wails.ts` with it.

## Logging

`extractLogFileFlag` reads `--log-file` from `os.Args`, because cobra has not
parsed flags yet. A change to the flag's spelling is made there and at the
cobra definition. Level and format are fixed to `info` and `json`.

## Window

Title `QuicBaaS`, 1600 by 1000.

## Tests

The console's unit and end-to-end tests live in its own repository. This
repository tests the Go side with `make test-desktop`, against the placeholder.
