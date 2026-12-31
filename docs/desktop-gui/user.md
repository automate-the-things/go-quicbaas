# Desktop GUI — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Task-oriented usage. Feature folder: `docs/desktop-gui/`.

QuicBaaS has one graphical console. Use it in a browser, served by your
QuicBaaS server, or in the desktop window of the `quicbaas` program.

| | Web console | Desktop window |
|---|---|---|
| Screens that work | all | jobs, sessions, attention, cost, inference and SSH keys; tasks and fleet in part; no workflows |
| Sign-in | passkey or PIV card | none; SSH keys use your saved CLI login |
| Needs | a browser and a running server | a graphical desktop |

## Prerequisites

- **Web console:** a running server with REST enabled (default port 8443), and
  a browser that trusts its certificate.
- **Desktop window, Linux:** GTK 3 and WebKitGTK 4.1.
- A build that contains the console. A build made from this repository alone
  shows a placeholder page. The console comes from
  [quicbaas-console](https://github.com/automate-the-things/quicbaas-console).

## First run: web console

1. Start the server: `quicbaasd start`.
2. Open `https://quicbaas.example.com:8443/ui/`.
3. Sign in with a passkey or a PIV card, or register if your server allows it.
   See [IAM](../iam/user.md) for users and passkeys, and [bootstrap](../bootstrap/user.md) for the first administrator.


## First run: desktop window

```bash
make build-cli
./bin/quicbaas
```

To keep a log, start it with `--log-file ./quicbaas-gui.log`.

Connect with an `https://` address. The window reads no CA file, so the system
must trust the server's certificate. It sends no credential, so the server
refuses calls that need a signed-in user. The `grpc` and `unix` transports do not
connect from the window.

## Screens

The path follows `/ui/` in the browser. The last column names
the command for the same area, where there is one.

| Screen | Path | What you do there | Command |
|---|---|---|---|
| Dashboard | `#/dashboard` | See health and counts | `quicbaas orchestrator health` |
| Attention | `#/attention` | See work that waits for a person | |
| Orchestration, jobs, tasks, workflows, events | `#/orchestration`, `#/jobs`, `#/tasks`, `#/workflows`, `#/events` | Run and follow agent work | `quicbaas orchestrator` |
| Sessions | `#/sessions` | Read a session and its events | `quicbaas orchestrator sessions` |
| Fleet | `#/fleet` | See, enable, disable and remove nodes | `quicbaas fleet`; it has no enable or disable verb |
| Cost | `#/cost` | See spend | `quicbaas orchestrator cost` |
| Inference | `#/inference` | Send one prompt to a backend | `quicbaas orchestrator inference` |
| Projects, accounts | `#/projects`, `#/accounts` | Manage projects and provider accounts | `quicbaas project`, `quicbaas account` |
| Key-value | `#/kv` | List, write and delete keys | `quicbaas data` |
| Vectors | `#/vectors` | Manage namespaces, search | `quicbaas vector` |
| Time series | `#/timeseries` | Write, query, set retention | `quicbaas timeseries` |
| Objects | `#/objects` | Upload, download, delete | `quicbaas object` |
| RAG | `#/rag` | Query, build context, manage documents | `quicbaas rag` |
| Embeddings | `#/embeddings` | Choose a provider, embed text | `quicbaas embedding` |
| Messaging | `#/messaging` | Manage channels, publish | `quicbaas msg` |
| Scheduler | `#/scheduler` | Create, pause and trigger jobs | `quicbaas scheduler` |
| IAM | `#/iam` | Manage users, roles, policies, tenants | `quicbaas iam` |
| KMS, crypto | `#/kms`, `#/crypto` | Manage and use keys | `quicbaas kms`, `quicbaas crypto` |
| Secrets, dynamic secrets | `#/secrets`, `#/dynamic-secrets` | Store and issue secrets | `quicbaas secrets`, `quicbaas dynamic-secrets` |
| Certificates, trust | `#/certificates`, `#/trust` | Issue and revoke certificates, publish trust | `quicbaas ca`, `quicbaas trust` |
| Barrier, tenant barrier | `#/barrier`, `#/tenant-barrier` | Unseal and seal storage | `quicbaas barrier`, `quicbaas iam tenant barrier` |
| Ceremony, bootstrap | `#/ceremony`, `#/bootstrap` | Claim shares, set first trust | `quicbaas init`, `quicbaas bootstrap` |
| SSH keys | `#/ssh-keys` | Create and delete server-held keys | `quicbaas ssh` |
| Cluster, nodes | `#/cluster`, `#/nodes` | See cluster state | `quicbaas cluster`, `quicbaas node` |
| Backup | `#/backup` | Create, verify and restore backups | `quicbaas backup` |
| Connection | `#/connection` | See the transport and address in use | |

The console's own repository documents the layout of each screen. The feature
folder of each command documents what the action does.

## Troubleshooting

| What you see | Cause | What to do |
|---|---|---|
| "This build carries no web console" | The build holds only the placeholder | Install a release, or copy the console's `dist/` into the build ([engineering](engineering.md#assets-are-embedded)) |
| `cannot launch desktop GUI — no graphical display detected` | You are on a server or in an SSH session | Use the web console, or a `quicbaas` command |
| `this build was compiled without the desktop GUI` | The program was built without it | Build with `make build-cli` |
| `libwebkit2gtk-4.1-dev not found` while building | Missing libraries | `sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev` |
| `TLS configuration is required for all connections` | The desktop window was told to connect with `grpc` or `unix` | Use an `https://` address |
| `the desktop app exposes no Wails binding for this family` | That screen does not work in the desktop window | Open the web console |
| The browser warns about the certificate | It does not trust the server's CA | Install the CA certificate; see [certificate authority](../certificate-authority/user.md) |
| "not available" or "not configured" on a data screen | The feature is off or not in the build | Enable it in the server's configuration |
