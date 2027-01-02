# Signal Bridge — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-27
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
| `botIdentity` | required | Phone number or username, written to the start log line only; `serve` uses the account in the state file |
| `goSignalURL` | required | `https://` base URL of the go-signal server |
| `quicbaasAddr` | required | QuicBaaS address, or the socket path with the `unix` transport. `http://` is refused; with the `grpc` transport an `https://` address uses REST |
| `deviceName` | `orchestrator-bot` | Not used; `register` takes the name from `--device-name` |
| `tenantID` | system tenant | Tenant of the operators |
| `authMode` | `implicit` | `implicit`, `linked` or `group-only` |
| `serviceAccount` | — | Operator subject recorded with the conversation for `implicit` (required) and `group-only` |
| `linkedOperators` | empty | Map from Signal account ID to `subjectid`, `tenantid`, `displayname`, for `linked` |
| `allowedGroups` | empty | List of group conversation IDs, for `group-only` |
| `statePath` | `/var/lib/quicbaas-signalbridge` | State directory |
| `rateLimit` | 0 (no limit) | Outbound sends per second for each conversation; a value between 0 and 1 refuses every send |
| `preKeyRotationThreshold` | 10 | New pre-keys are uploaded when fewer than this many remain; 0 or less means 10 |
| `preKeyCheckInterval` | 10m | Time between checks; the first check comes after one interval |
| `verbosityDefaults` | all true | Initial `/settings` values: `streamtokens`, `tooldetails`, `fileops`, `typingindicators`, `readreceipts`. When one is true, those left out are false |
| `quicbaasCA`, `quicbaasCert`, `quicbaasKey` | empty | TLS files for the connection to **QuicBaaS**: CA, client certificate and key. Without a CA the system roots are trusted |
| `quicbaasTransport` | `grpc` | `grpc`, `rest`, `quic`, `mcp` or `unix` |

Network connections to QuicBaaS are TLS 1.3 only. Apart from the client
certificate, the configuration has no setting for the bridge's QuicBaaS credentials.

## Authorization modes

| Mode | Accepted senders |
|---|---|
| `implicit` | Every sender |
| `linked` | Senders in `linkedOperators` |
| `group-only` | Group messages from `allowedGroups` |

A refused sender gets an unauthorized reply. The encryption adapter reports
every message as a direct message, so `group-only` accepts none.

## Chat commands

With the current transport no message from a go-signal server is decrypted, so
none of these commands reaches the bot; see
[architecture.md](architecture.md#orchestrator-bot). The table is what the parser
accepts.

| Command | Action |
|---|---|
| `spawn <backend> [on <host>] [with <model>] [for <goal>]` (`start`) | Start a session and attach to it |
| `attach` (`connect`), `detach` (`disconnect`, `bye`) | Join or leave a session |
| `prompt` (`say`, `ask`) | Send a prompt to the attached session |
| `close` (`stop`, `kill`, `end`, `quit`) | Close the session |
| `status`, `sessions` (`list`, `list-sessions`), `agents` (`list-agents`, `list agents`) | Show state |
| `workflow <name>` (`wf`, `run`) | Start a workflow; `with k=v` is parsed but not sent |
| `/settings k=v` | `stream_tokens`, `tool_details`, `file_ops`, `typing_indicators`, `read_receipts` |
| `help` (`?`, `/help`) | List the commands |

In a conversation with an attached session, text whose first word is not a
command is a prompt. With `stream_tokens` off, only the text of the last chunk of
an answer is sent. The bot stores `typing_indicators` and `read_receipts` but
sends neither.

## Delivery limits

- A tool result is cut after 1024 bytes, tool arguments after 256 and a thought
  after 512. For a tool result larger than 2 MiB the message gives only the size
  and says `attached`.
- The encryption adapter sends the message text only: no attachment, no quote and
  no edit. A streamed answer arrives as a new message for each chunk, each with
  the text so far.
- A send that fails, whatever the HTTP status, is retried up to 5 times (6 sends
  in all). The waits are 500 ms, 1 s, 2 s, 4 s and 8 s. A send above `rateLimit`
  fails at once.
- There is no limit on inbound messages.
- A message that cannot be decrypted is acknowledged. Its Signal session is reset
  only when the envelope names the sender.
- The bot refuses to run in FIPS 140-only mode
  (`unavailable_in_fips_only_mode`).

## Service library configuration

The server configuration has no Signal section. An embedding program passes the
Go structs.

`SignalConfig` has one field, `Enabled`. `SignalTenantConfig`:

| Field | Default | Rule | Effect |
|---|---|---|---|
| `Enabled` | false | — | Required for the tenant |
| `MaxAccounts` | 10000 | not negative | Account limit; an account counts once: the index keys below `signal/accounts/`, `by-number/` and `by-pni/`, are not counted |
| `MaxDevices` | 6 | not negative | Devices for each account; the service has no call that adds one |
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

Unit tests are in `pkg/signal`, under the same build tag, and in
`pkg/signalbridge`, which needs no tag. `make integration-test-signalbridge` runs
the two tests in `test/integration/signalbridge` with a Docker Compose stack of
`quicbaasd` and the bridge, without a go-signal server. The bridge image needs
`Dockerfile.signalbridge`, which is not in the repository. The target runs the
tests even when the stack does not start. They run on the host and use the
stack's service names, and skip when they cannot reach them.
