# Software Factory — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

This page covers `quicbaas agents` and `quicbaas prompts`.

Output formats, global flags, paging and the `quicbaas orchestrator` group are
in [../orchestration/cli.md](../orchestration/cli.md); the same flags apply
here. The `quicbaas fleet` group is in
[../agent-fleet/cli.md](../agent-fleet/cli.md).

## quicbaas agents

Manages the tenant's [Agents and pools](engineering.md#agents). The same verbs
under `quicbaas agents pools` manage pools.

| Verb | Does |
|---|---|
| `list` | Lists the Agents |
| `get <id>` | Shows one |
| `create -f FILE` | Creates one from YAML or JSON |
| `update <id> -f FILE` | Replaces its definition |
| `delete <id>` | Deletes it; refused, naming every user, while something references it |
| `used-by <id>` | Lists what references it |

Other commands name an Agent or a pool:

```bash
quicbaas orchestrator spawn --pool coders --role coding
quicbaas orchestrator run "Add caching layer" --lead pool:leads
quicbaas project update <id> --default-lead-agent agent:claude-lead
```

`orchestrator spawn`, `orchestrator run` and `orchestrator task create` add
[run-time prompt material](engineering.md#run-time-prompt-material) with
`--prompt-append <text>` or `--prompt-append-file <path>` (`-` reads stdin).

## quicbaas project

Every `quicbaas project` verb and flag is in
[projects/cli.md](../projects/cli.md).

## quicbaas account

Pooled provider accounts. Every verb and flag, including the billing and spend
flags, is in [../accounts/cli.md](../accounts/cli.md#quicbaas-account).

## quicbaas sdlc

Every verb and flag of `quicbaas sdlc` is in
[../sdlc/cli.md](../sdlc/cli.md).

## quicbaas prompts

Reads and edits the prompt sets the worker, the reviewer and the lead are
given. Scopes, records and revisions are explained in
[Prompt sets](engineering.md#prompt-sets). Every verb goes through the Go SDK's `Prompts()`
client, so it works on every transport.

| Verb | Does |
|---|---|
| `list <set>` | Lists the set's prompts at the scope: overridden or inherited, version, effective origin |
| `get <set> <name>` | Shows the record overridden at the scope; `--version N` shows an earlier revision |
| `effective <set> <name>` | Shows the body a job at the scope runs with, and the chain it resolved through |
| `diff <set> <name>` | Compares the scope's body with its parent scope's |
| `history <set> <name>` | Lists the record's revisions, newest first |
| `put <set> <name> -f FILE\|-` | Overrides the prompt at the tenant or project scope |
| `rollback <set> <name> --version N` | Writes a new revision carrying revision N's body |
| `reset <set> <name>` | Makes the scope follow its parent again |

| Flag | Applies to | Meaning |
|---|---|---|
| `--tenant` | all | The global flag; the tenant the prompt belongs to |
| `--project` | all | The project, for the project scope |
| `--scope` | all | `system`, `tenant` or `project`; inferred from `--project` when empty |
| `--output` | all | `table` (default), `json` or `yaml` |
| `--raw` | `get`, `effective` | Prints only the body |
| `--version` | `get`, `rollback` | The revision to show or restore |
| `-f`, `--file` | `put` | The new body; `-` reads stdin |
| `--note` | `put`, `rollback`, `reset` | Why the change was made; kept in the history |
| `--expected-version` | `put`, `rollback`, `reset` | The version last read; the write is refused if the record has moved on. `rollback` and `reset` need it ≥ 1 |
| `--yes` | `rollback`, `reset` | Skips the confirmation prompt |

`rollback` and `reset` ask for confirmation on stderr unless `--yes` is given;
any answer but `y` or `yes` cancels without a write.
