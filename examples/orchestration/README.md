# Orchestration examples

Two agent workflows. Each has a script that writes a configuration, starts its
own `quicbaasd`, submits the workflow and stops the server on exit.

| Example | Agents | Result of an earlier run |
|---------|--------|--------------------------|
| [calculator](calculator/README.md) | Lead, coder and reviewer all run OpenCode with a local Ollama model | A JavaScript calculator in `calculator/output/` |
| [tictactoe](tictactoe/README.md) | Ollama leads, Claude Code writes the code, Codex reviews | A Go game with a web front end in `tictactoe/output/` |

Both use the constrained workflow mode.

## Running

Each directory holds a `run.sh` and the `workflow-template.yaml` it fills in.
Build the binaries first; you do not start a server yourself.

```bash
make build
./examples/orchestration/calculator/run.sh --help
./examples/orchestration/tictactoe/run.sh --help
```

Each example's page lists the programs it needs, its options, and how far the
script gets with the server in this tree. The
[orchestration pages](../../docs/orchestration/user.md) describe workflows in
general.
