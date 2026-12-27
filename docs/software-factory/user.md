# Software Factory — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23

This guide shows how to find projects set up for coding agents, how to change
the instructions agents receive, and how to give them provider accounts.

Starting the server, spawning and prompting sessions, tasks, inference and the
container and Claude Code setup guides are in
[../orchestration/user.md](../orchestration/user.md); adding and running fleet
nodes is in [../agent-fleet/user.md](../agent-fleet/user.md). The tasks below
assume a running server.

## Discover and register agentic projects

Discovery finds directories that are set up for coding agents. It is a tool
for an agent connected over MCP, and a REST call. It does not create a Project
record; `quicbaas project create` does ([projects](../projects/user.md)).

Call `quicbaas_orchestrator_discover` with `root_path`, the directory to scan.
The server looks at that directory and its immediate children, no deeper, and
returns each one that has at least one of these:

| File | Purpose |
|---|---|
| `CLAUDE.md` | project instructions and conventions |
| `.claude/agents/<name>.md` | one agent definition |

For example, scanning `/workspace` finds `shop` and `billing` here, and skips
`notes`:

```
/workspace/
  shop/
    CLAUDE.md
    .claude/agents/backend.md
  billing/
    CLAUDE.md
  notes/
    main.go
```

Each result looks like this:

```json
{
  "name": "shop",
  "path": "/workspace/shop",
  "has_claude_md": true,
  "has_agents": true,
  "agent_files": ["/workspace/shop/.claude/agents/backend.md"]
}
```

For a deeper tree, call it once for each parent directory.

`quicbaas_orchestrator_register` then records a project by `name` and `path`,
and can add `dependencies` (IDs of other registered projects),
`default_backend`, `default_model` and `labels`. The registration is kept in
memory and is lost when the server restarts.

## Bind a project and follow one issue

Binding a project to a forge, following one issue to a merged pull
request and working the attention inbox are in
[../sdlc/user.md](../sdlc/user.md).

## Tune the prompts

Every instruction the Software Factory sends an agent, except the triage
charter, belongs to a prompt set.
The defaults ship with the server; a tenant or
a project overrides one with `quicbaas prompts`:

```bash
quicbaas prompts effective sdlc worker_charter --project my-app --raw > worker.md
$EDITOR worker.md
quicbaas prompts put sdlc worker_charter --project my-app -f worker.md \
    --note "name the release branch" --expected-version 0
quicbaas prompts diff sdlc worker_charter --project my-app
quicbaas prompts reset sdlc worker_charter --project my-app --expected-version 1
```

Every write is a new revision with its note; `history` lists them and
`rollback` restores one. Scopes are explained in
[Prompt sets](engineering.md#prompt-sets);
the verbs and flags are in [cli.md](cli.md#quicbaas-prompts).

## Manage pooled provider accounts

A tenant can hold a pool of provider logins (Claude seats, Codex keys,
OpenCode provider configurations) and spawn a session against one
instead of the host's shared identity. Import one, then let a
spawn choose from the pool:

```bash
claude setup-token > ./token.txt
jq -n --arg t "$(cat ./token.txt)" '{access_token: $t}' \
  | quicbaas account create --provider claude \
      --display-name team-seat-1 --refresh-policy none --credential-file -

quicbaas orchestrator spawn --backend claude --account-auto
```

The verbs are in [../accounts/cli.md](../accounts/cli.md#quicbaas-account);
how the credential reaches the worker host, how a limit hold rotates a seat and
how cost is attributed are in [../accounts/user.md](../accounts/user.md).

## Next steps

- [../orchestration/user.md](../orchestration/user.md): multi-machine setup,
  environment variables, finding things, inference and container setup.
- [../agent-fleet/user.md](../agent-fleet/user.md): adding, checking and
  removing fleet nodes.
- [../sdlc/user.md](../sdlc/user.md) and [../projects/user.md](../projects/user.md)
  for the modules above.
