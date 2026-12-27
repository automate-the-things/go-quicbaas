# Signal Bridge — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Build, configuration, limits and tests. Feature folder: `docs/signal-bridge/`.

## Build

```bash
go build -tags quicbaas_signal -o quicbaas ./cmd/quicbaas
```

Without the tag, `pkg/signal` contains only `stub.go` and `quicbaas` has no
`signalbridge` command. `make test` builds with the tag
(`TEST_EXTRA_TAGS`).

## Run the bot

1. Have a go-signal server. The bridge needs a reachable `https://` base URL.
   The server must speak TLS 1.3 and present a certificate the host's system
   roots trust; `quicbaasCA` does not apply to it.
2. Register the account:

   ```bash
   quicbaas signalbridge register \
     --go-signal-url https://signal.example.com \
     --bot-identity +15551234567 \
     --state-path /var/lib/quicbaas-signalbridge
   ```

3. Write the configuration file, then run
   `quicbaas signalbridge serve --config /etc/quicbaas/signalbridge.yaml`.

```yaml
botIdentity: "+15551234567"
goSignalURL: https://signal.example.com
quicbaasAddr: https://quicbaas.example.com
authMode: linked
linkedOperators:
  "<Signal account ID>":
    subjectid: operator@example.com
```

## Bot configuration

| Key | Default | Meaning |
|---|---|---|
| `botIdentity` | required | Registered phone number or username |
| `goSignalURL` | required | `https://` base URL of the go-signal server |
| `quicbaasAddr` | required | QuicBaaS address. `http://` is refused; with the `grpc` transport an `https://` address uses REST |
| `deviceName` | `orchestrator-bot` | Device name |
| `tenantID` | system tenant | Tenant of the operators |
| `authMode` | `implicit` | `implicit`, `linked` or `group-only` |
| `serviceAccount` | — | Operator identity for `implicit` (required) and `group-only` |
| `linkedOperators` | empty | Map from Signal account ID to `subjectid`, `tenantid`, `displayname`, for `linked` |
| `allowedGroups` | empty | List of group conversation IDs, for `group-only` |
| `statePath` | `/var/lib/quicbaas-signalbridge` | State directory |
| `rateLimit` | 0 (no limit) | Outbound sends per second for each conversation |
| `preKeyRotationThreshold` | 10 | Remaining pre-keys that trigger an upload |
| `preKeyCheckInterval` | 10m | Time between checks |
| `verbosityDefaults` | — | Initial `/settings` values |
| `quicbaasCA`, `quicbaasCert`, `quicbaasKey` | empty | TLS files for the connection to **QuicBaaS**: CA, client certificate and key. Without a CA the system roots are trusted |
| `quicbaasTransport` | `grpc` | `grpc`, `rest`, `quic`, `mcp` or `unix` |

Network connections to QuicBaaS are TLS 1.3 only. Apart from the client
certificate, the configuration has no setting for the bridge's QuicBaaS credentials.

## Authorization modes

| Mode | Accepted senders |
|---|---|
| `implicit` | Every sender, as `serviceAccount` |
| `linked` | Senders in `linkedOperators` |
| `group-only` | Group messages from `allowedGroups`, as `serviceAccount` |

A refused sender gets an unauthorized reply. The encryption adapter supports
direct messages only.

## Chat commands

| Command | Action |
|---|---|
| `spawn <backend> [on <host>] [with <model>] [for <goal>]` (`start`) | Start a session and attach to it |
| `attach` (`connect`), `detach` (`disconnect`, `bye`) | Join or leave a session |
| `prompt` (`say`, `ask`) | Send a prompt to the attached session |
| `close` (`stop`, `kill`, `end`, `quit`) | Close the session |
| `status`, `sessions` (`list`, `list-sessions`), `agents` (`list-agents`) | Show state |
| `workflow <name>` (`wf`, `run`) | Start a workflow; `with k=v` is parsed but not sent |
| `/settings k=v` | `stream_tokens`, `tool_details`, `file_ops`, `typing_indicators`, `read_receipts` |
| `help` (`?`) | List the commands |

In a conversation with an attached session, other text is a prompt. The bot
stores `typing_indicators` and `read_receipts` but sends neither.

## Delivery limits

- A tool result is shown up to 1024 bytes; one larger than 2 MiB is sent as the
  attachment `tool_result.txt`.
- A send that gets 429 or a transport error is retried up to 5 times (6 sends in
  all), waiting from 500 ms, doubling, up to 30 s. A send above `rateLimit` fails
  at once.
- There is no limit on inbound messages.
- A message that cannot be decrypted resets that Signal session and is
  acknowledged.
- The bot refuses to run in FIPS 140-only mode
  (`unavailable_in_fips_only_mode`).

## Service library configuration

The server configuration has no Signal section. An embedding program passes the
Go structs.

`SignalConfig` has one field, `Enabled`. `SignalTenantConfig`:

| Field | Default | Rule | Effect |
|---|---|---|---|
| `Enabled` | false | — | Required for the tenant |
| `MaxAccounts` | 10000 | not negative | Account limit |
| `MaxDevices` | 6 | not negative | Devices for each account |
| `MessageRetention` | `30d` | number plus `d` or `h` | Stored only |
| `FIDO2Enabled` | false | — | Stored only |
| `AllowFIDO2Only` | false | needs `FIDO2Enabled` | Stored only |

`ProvisionTenant` applies the defaults and validates.

```go
svc := signal.NewSignalService(kvClient, txnClient, log, &signal.SignalConfig{Enabled: true})
if err := svc.Start(ctx); err != nil {
    return err
}
err := svc.ProvisionTenant(ctx, "tenant-abc", &signal.SignalTenantConfig{Enabled: true})
```

## Tests

Unit tests are in `pkg/signal` and `pkg/signalbridge`, under the same build tag.
`make integration-test-signalbridge` starts the bridge with go-signal and
`quicbaasd` in Docker Compose.
