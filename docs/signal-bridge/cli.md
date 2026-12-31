# Signal Bridge — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Feature folder: `docs/signal-bridge/`.

The commands exist only in a `quicbaas` binary built with the `quicbaas_signal`
tag:

```bash
go build -tags quicbaas_signal -o quicbaas ./cmd/quicbaas
```

| Command | Purpose |
|---|---|
| `quicbaas signalbridge register` | Register the bot's Signal account; requests a verification code by SMS, prompts for it and writes the account to the state directory |
| `quicbaas signalbridge serve` | Run the bot until SIGINT or SIGTERM |
| `quicbaas signalbridge status` | Print the saved account and each conversation with its attached session and last delivered sequence |

| Command | Flag | Default | Meaning |
|---|---|---|---|
| `register` | `--bot-identity` | required | Phone number (E.164) or username of the bot |
| `register` | `--go-signal-url` | required | `https://` base URL of the go-signal server |
| `register` | `--device-name` | `orchestrator-bot` | Device name shown to peers |
| `register` | `--config` | empty | Configuration file that supplies `statePath`. Without the flag, `register` reads `/etc/quicbaas/signalbridge.yaml` |
| `register` | `--state-path` | empty | State directory; wins over the configuration file, and is required when that file cannot be loaded |
| `serve`, `status` | `--config` | `/etc/quicbaas/signalbridge.yaml` | Configuration file |

Configuration keys are in [engineering.md](engineering.md).
