# Calculator orchestration example

Three OpenCode agents build a small calculator with a model served by Ollama on
the same machine. No hosted model is called.

## Agents

| Role | Backend | Model |
|------|---------|-------|
| lead | `opencode` | `ollama/<model>` |
| coder | `opencode` | `ollama/<model>` |
| reviewer | `opencode` | `ollama/<model>` |

All three reach Ollama through its OpenAI-compatible API at
`http://localhost:11434/v1`. The template marks each agent `sandboxed`, with the
container image `quicbaas-opencode-agent`. This repository has no build recipe
for that image, so you have to supply it.

## What you need

- The binaries, from `make build` at the root of the repository.
- Ollama, running (`ollama serve`). The script pulls the model.
- OpenCode, on `PATH` or in `$HOME/.opencode/bin`. The script stops if it is
  missing and prints the install command.
- npm, if `output/node_modules/@ai-sdk` is absent.

## Options

| Option | Values | Default |
|--------|--------|---------|
| `--gpu-profile` | `cpu`, `gpu-lite`, `gpu-power`, `gpu-max` | `gpu-lite` |
| `--model-family` | `llama`, `qwen`, `deepseek` | `llama` |
| `--help`, `-h` | | |

```bash
./run.sh
./run.sh --gpu-profile cpu
./run.sh --gpu-profile gpu-power --model-family qwen
```

The two options choose the model, and the profile sets the limits:

| Profile | GPU memory | `llama` | `qwen` | `deepseek` | Iterations | Timeout |
|---------|------------|---------|--------|------------|------------|---------|
| `cpu` | ~2 GB | `qwen3:1.7b` | `qwen3:1.7b` | `qwen3:1.7b` | 5 | 30m |
| `gpu-lite` | ~2 GB | `qwen3:1.7b` | `qwen3:1.7b` | `qwen3:1.7b` | 5 | 30m |
| `gpu-power` | ~48 GB | `llama3.3:70b` | `qwen2.5:32b` | `llama3.3:70b` | 5 | 45m |
| `gpu-max` | ~90 GB | `llama3.3:70b` | `qwen2.5:72b` | `llama3.3:70b` | 10 | 60m |

The memory figures are the ones the script prints.

## What the script does

1. Pulls the model if Ollama does not have it, and creates a copy of it named
   `<model>-32k` with a context of 32768 tokens. The agents use the copy.
2. Writes `output/opencode.json`, `config.yaml` and, at the root of the
   repository, `workflows/calculator-<profile>.yaml`.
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

## Files

| File | Purpose |
|------|---------|
| `workflow-template.yaml` | The workflow, with placeholders for the profile's values |
| `run.sh` | The script |
| `output/` | The project an earlier run produced; a new run writes here too |
| `data/` | Server state, created by a run |
| `server.log` | Server output, created by a run |
