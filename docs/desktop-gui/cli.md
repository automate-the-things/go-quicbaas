# Desktop GUI — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Feature folder: `docs/desktop-gui/`.

**There is no GUI subcommand.** `quicbaas` starts the desktop application when
its command line has no subcommand and no help or version request (`-h`,
`--help`, `help`, `-v`, `--version`, `version`).

```bash
# Start the desktop application.
quicbaas

# Same binary, CLI mode: any subcommand.
quicbaas iam user list
```

## Flags in GUI mode

| Flag | Effect |
|---|---|
| `--log-file <path>` | GUI logs are appended to this file |

Other global flags, such as `--log-level`, `--address`, `--transport` and
`--tls-ca`, are accepted without a subcommand but have no effect: the log is
always level `info` in JSON.

Write the tracing flags `--tracing-exporter`, `--otlp-endpoint` and
`--tracing-service-name` as `--flag=value` here. With a space, the value is
taken for a subcommand and the CLI starts instead.

```bash
quicbaas --log-file ./quicbaas-gui.log
```

## Exit codes

| Code | Meaning |
|---|---|
| `0` | The window was closed normally. |
| `1` | The log file could not be opened, or the application failed. |
| `2` | The application cannot start here: no graphical display was detected, or the binary was built without the `desktop` tag. The message on stderr says which. |

## Building

```bash
make build-cli
```

See [engineering](engineering.md#building) for the libraries it needs and the
console files it embeds.
