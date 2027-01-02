# Orchestration — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> How to run agents from the command line, in the order you do it: check the
> server, spawn a session, prompt it, read its conversation, then work with
> tasks, jobs and stateless inference. Every flag is in [cli.md](cli.md).
> Feature folder: `docs/orchestration/`.

## Prerequisites

- A running QuicBaaS server. Orchestration is on by default
  (`orchestration.enabled`).
- The `quicbaas` command on the same host, or `--address` and the TLS flags
  for a server on another host ([global flags](cli.md#global-flags)).
- At least one online fleet node that serves the backend you want. The
  [agent fleet quick start](../agent-fleet/user.md#quick-start) adds one.

## First run

1. Check the service and the backends:

   ```bash
   quicbaas orchestrator health
   quicbaas orchestrator backends
   quicbaas fleet list
   ```

2. Spawn a session. Keep the session ID it prints:

   ```bash
   quicbaas orchestrator spawn --backend claude
   ```

3. Send a prompt. The command prints the turn as it happens. Ctrl+C stops the
   printing, not the turn:

   ```bash
   quicbaas orchestrator prompt sess_abc123 "What files are in the current directory?"
   ```

4. Look at the session, then close it:

   ```bash
   quicbaas orchestrator status sess_abc123
   quicbaas orchestrator close sess_abc123
   ```

## Read a session's conversation

The server keeps each session's conversation: who said what, which tools ran
and what each answer cost. Read it a page at a time:

```bash
curl -s -H "Authorization: Bearer $TOKEN" \
  "https://kms.example.com:8443/api/v1/orchestrator/sessions/sess_abc123/history?limit=20"
```

```json
{
  "session_id": "sess_abc123",
  "turns": [
    {"sequence": 2, "role": "user", "text": "What files are in the current directory?"},
    {"sequence": 3, "role": "assistant", "text": "There are 4 files...",
     "stop_reason": "end_turn",
     "tools": [{"name": "Bash", "result_bytes": 118}],
     "usage": {"input_tokens": 1840, "output_tokens": 312}}
  ],
  "next_cursor": 4,
  "oldest_sequence": 1
}
```

Send `?cursor=<next_cursor>` until the answer has no `next_cursor`.

- **A session keeps its last 200 turns by default.** An `oldest_sequence` above
  `1` means older turns were dropped. The bound is
  `orchestration.session_history`
  ([engineering.md](engineering.md#resumable-sessions)).
- **Text is cut at 64 KiB per field.** A cut turn ends in
  `[truncated N bytes]` and reports the count in `truncated_bytes`.

For every event as it was recorded, with a live tail:

```bash
quicbaas orchestrator attach sess_abc123
```

## Work with tasks

A task is a piece of work an agent claims, or that the server starts a job for:

```bash
quicbaas orchestrator task create --subject "Build the login page" --team backend
quicbaas orchestrator task list --status pending
quicbaas orchestrator task claim task_abc123 --agent worker-1
quicbaas orchestrator task complete task_abc123 --result "Merged"
```

`task create --auto-spawn` starts a job for the task at once.

### Task lifecycle

- An **agent** moves a task `pending -> claimed -> in_progress`.
- The **server** moves a task it starts a job for `pending -> in_progress`.
- Both end in `completed`, `failed` or `cancelled`.

A task that needs a person is **blocked**: `needs_info` waits for an answer,
`blocked` waits for an outside condition, `escalated` means the server gave up:

```bash
quicbaas orchestrator task block task_abc123 --kind needs_info --reason "which branch?"
quicbaas orchestrator task list --project <project-id> --statuses blocked
quicbaas orchestrator task readmit task_abc123
```

A blocked task is not started. Readmission clears the block, the assignment
and any retry hold.

### Where a task came from

`source.kind` is `forge_issue`, `scheduler`, `operator` or `job`, and
`source.ref` names the origin. While a task can still run, the same origin is
not taken a second time in its tenant and project: the second create is refused
and names the task that holds it. After the task is `completed`, `failed` or
`cancelled`, the next sweep makes a new task, which names the old one in
`metadata.predecessor_task`.

Delete a task only when it should never have been created. That also frees its
origin. A task with a running job is refused:

```bash
quicbaas orchestrator task delete task_abc123
```

### Why a task stopped

| Field | Meaning |
|-------|---------|
| `charged_attempts` | The attempts that count: `attempts` less the refunded ones |
| `effective_budget` | `attempt_budget`, or the server's default when the task has none |
| `conclusion_reason` | Why the task stopped (`budget_exhausted`, `fault_bounded`, `abandoned`, `parked_needs_info`, …); empty while it is open |
| `fault_class` | The kind of fault behind the last attempt, or behind the block |
| `fault_origin` | Whose failure it was: `environment`, `work` or `undiagnosed`; empty when there was none |
| `block_kind`, `blocked_reason`, `block_fault_class` | Why the task is blocked |

`result.output` has the detail. The attempts themselves are the task's jobs:
`quicbaas orchestrator job list --task task_abc123`.

## Split a large task

```bash
quicbaas orchestrator decompose "Build a REST API with authentication and caching"
```

The answer is a list of work items with their priorities and dependencies.
Nothing is started.

## Run a job

A job has a lead agent split the work, run the parts and check the result:

```bash
quicbaas orchestrator workflow list
quicbaas orchestrator run "Add a caching layer" --workflow software-dev
quicbaas orchestrator job list
quicbaas orchestrator job cancel job_abc123
```

`workflow list` reads the `./workflows/` directory you run it in. Ctrl+C in
`run` cancels the job.

The lead agent is an [Agent or pool](../software-factory/engineering.md#agents) of the
system tenant, set on the server:

```bash
QUICBAAS_ORCHESTRATION_LEAD_AGENT_AGENT_ID=claude-lead
# or a pool:
QUICBAAS_ORCHESTRATION_LEAD_AGENT_POOL_ID=leads
```

## Fleet-Routed Stateless Inference & Embeddings

One prompt, one answer, no session:

```bash
quicbaas orchestrator inference --backend ollama --model llama3 \
  --prompt "Explain QUIC in three sentences" --stream
```

The server picks an online node that serves the backend. `claude` and
`opencode` need a session and are refused here; `codex` needs none. See
[cli.md](cli.md#quicbaas-orchestrator-inference).

### Embedding Providers

Embeddings do not go through the fleet. Their providers and settings are in
[../embeddings/user.md](../embeddings/user.md).

## Use Claude Code with the server

- **Tools:** connect Claude Code to the server's MCP endpoint as the
  [MCP server guide](../mcp-server/user.md) says.
- **Hooks:** the hook endpoints need a token with the `orchestrator:hook`
  permission. See [Hooks](architecture.md#hooks).
- **`quicbaas channel`** answers the MCP handshake only; it does not deliver
  events. See [the channel command](architecture.md#the-channel-command).

## Troubleshooting

| What you see | What to do |
|---|---|
| `spawn` finds no matching agent | `quicbaas fleet list`: a node that serves the backend must be online. A node goes offline when it sends no heartbeat for `orchestration.heartbeat_timeout` (90s by default, `QUICBAAS_ORCHESTRATION_HEARTBEAT_TIMEOUT`) |
| A pending task does not start | Read `dispatch_reason` in `quicbaas orchestrator task get <id> --output json`; the values are in [engineering.md](engineering.md#why-a-task-is-still-pending) |
| A task was blocked | Read `blocked_reason`, repair the cause, then `quicbaas orchestrator task readmit <id>` |
| `inference` refuses the backend | It needs a session: use `spawn` and `prompt` |
| The CLI cannot connect | It uses the server's Unix socket by default. For another host give `--transport grpc` or `rest`, `--address` and `--tls-ca` |
| Something else on a node | [Agent fleet troubleshooting](../agent-fleet/user.md#troubleshooting) |

## Next steps

- [Adding and running fleet nodes](../agent-fleet/user.md)
- [Projects, issues, prompts and provider accounts](../software-factory/user.md)
- [The API](api.md) and [the architecture](architecture.md)
