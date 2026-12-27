# Tic-tac-toe orchestration example

Three agents from different vendors build a tic-tac-toe game: one plans, one
writes the code and one reviews it.

## Agents

| Role | Backend | Model |
|------|---------|-------|
| lead | `ollama` | Chosen by the options below |
| coder | `claude` | The backend's default |
| reviewer | `codex` | `o4-mini` |

The coder keeps its session between iterations. The coder and the reviewer run
with permission prompts turned off (`skip_permissions: true`; the coder also
sets `permission_mode: bypassPermissions`), so run this only where the agents
may change files and run commands unasked.

## What you need

- The binaries, from `make build` at the root of the repository.
- Ollama, running (`ollama serve`). The script pulls the model.
- Claude Code and Codex, installed and signed in. The script does not check for
  them.

The coder and the reviewer call hosted models, which their vendors charge for.

## Options

| Option | Values | Default |
|--------|--------|---------|
| `--gpu-profile` | `cpu`, `gpu-lite`, `gpu-power`, `gpu-max` | `gpu-lite` |
| `--model-family` | `llama`, `qwen`, `deepseek` | `llama` |
| `--help` | | |

```bash
./run.sh
./run.sh --gpu-profile cpu
./run.sh --gpu-profile gpu-power --model-family qwen
```

The two options choose the lead's model, and the profile sets the limits:

| Profile | GPU memory | `llama` | `qwen` | `deepseek` | Iterations | Timeout |
|---------|------------|---------|--------|------------|------------|---------|
| `cpu` | 0 GB | `tinyllama` | `tinyllama` | `tinyllama` | 5 | 30m |
| `gpu-lite` | ~8 GB | `llama3` | `qwen2.5-coder:7b` | `deepseek-coder-v2:16b` | 5 | 30m |
| `gpu-power` | ~48 GB | `llama3.3:70b` | `qwen2.5-coder:72b` | `deepseek-r1:70b` | 5 | 45m |
| `gpu-max` | ~90 GB | `llama3.3:70b` | `qwen2.5-coder:72b` | `deepseek-r1:70b` | 10 | 60m |

The memory figures are the ones the script prints. For every profile except
`cpu` it also runs `nvidia-smi`, and prints a warning and goes on if that finds
no GPU.

## What the script does

1. Pulls the lead's model if `ollama list` does not show it.
2. Writes `config.yaml` and, at the root of the repository,
   `workflows/tictactoe-<profile>.yaml`.
3. Starts `quicbaasd` on the Unix socket `quicbaas.sock` in this directory.
4. Waits up to 30 seconds for `quicbaas orchestrator health` to succeed, then
   shows the backends and the workflow and starts the run.
5. On exit, stops the server and removes the socket, `config.yaml` and the
   generated workflow. `data/` and `server.log` stay.

With the server in this tree the script does not get past step 4:

- `config.yaml` sets no `iam.spiffe_trust_domain`, and a first start without
  one exits. Set `QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN` in the environment to get
  the server started.
- The health call then answers `authentication required`, because the script
  does not log in, and the script ends with
  `Server failed to start within 30s`.

## The committed output

`output/` holds the project an earlier run produced: a Go module with a web
front end. The script's current job text asks for a JavaScript game instead.
To play the committed one:

```bash
cd output
go run ./cmd/tictactoe
```

Then open `http://localhost:8080`. Set `PORT` to use another port.

## Files

| File | Purpose |
|------|---------|
| `workflow-template.yaml` | The workflow, with placeholders for the profile's values |
| `run.sh` | The script |
| `output/` | The project an earlier run produced; a new run writes here too |
| `data/` | Server state, created by a run |
| `server.log` | Server output, created by a run |
