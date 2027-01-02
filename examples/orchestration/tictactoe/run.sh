#!/bin/bash
# Tic-tac-toe orchestration example.

set -euo pipefail

# ---------------------------------------------------------------------------
# Defaults
# ---------------------------------------------------------------------------
GPU_PROFILE="gpu-lite"
MODEL_FAMILY="llama"

# ---------------------------------------------------------------------------
# Usage
# ---------------------------------------------------------------------------
usage() {
  cat <<EOF
Usage: $(basename "$0") [OPTIONS]

Run the tic-tac-toe orchestration example with configurable GPU profiles.

Options:
  --gpu-profile <cpu|gpu-lite|gpu-power|gpu-max>  GPU tier (default: gpu-lite)
  --model-family <llama|qwen|deepseek>            Model family (default: llama)
  --help                                          Show this help message

GPU Profiles:
  cpu        0 GB VRAM  - tinyllama (all families)
  gpu-lite   ~8 GB VRAM - llama3 / qwen2.5-coder:7b / deepseek-coder-v2:16b
  gpu-power  ~48 GB VRAM - llama3.3:70b / qwen2.5-coder:72b / deepseek-r1:70b
  gpu-max    ~90 GB VRAM - same models as gpu-power, higher limits

Examples:
  $(basename "$0")                                              # gpu-lite + llama
  $(basename "$0") --gpu-profile cpu                            # CPU only
  $(basename "$0") --gpu-profile gpu-power --model-family qwen  # RTX 4090 / A6000
  $(basename "$0") --gpu-profile gpu-max --model-family deepseek # RTX 6000 Pro
EOF
  exit 0
}

# ---------------------------------------------------------------------------
# Parse flags
# ---------------------------------------------------------------------------
while [ $# -gt 0 ]; do
  case "$1" in
    --gpu-profile)
      GPU_PROFILE="$2"
      shift 2
      ;;
    --model-family)
      MODEL_FAMILY="$2"
      shift 2
      ;;
    --help)
      usage
      ;;
    *)
      echo "ERROR: Unknown option: $1"
      echo "Run '$(basename "$0") --help' for usage."
      exit 1
      ;;
  esac
done

# ---------------------------------------------------------------------------
# Model matrix: tier:family -> ollama model
# ---------------------------------------------------------------------------
declare -A MODEL_MATRIX
MODEL_MATRIX["cpu:llama"]="tinyllama"
MODEL_MATRIX["cpu:qwen"]="tinyllama"
MODEL_MATRIX["cpu:deepseek"]="tinyllama"
MODEL_MATRIX["gpu-lite:llama"]="llama3"
MODEL_MATRIX["gpu-lite:qwen"]="qwen2.5-coder:7b"
MODEL_MATRIX["gpu-lite:deepseek"]="deepseek-coder-v2:16b"
MODEL_MATRIX["gpu-power:llama"]="llama3.3:70b"
MODEL_MATRIX["gpu-power:qwen"]="qwen2.5-coder:72b"
MODEL_MATRIX["gpu-power:deepseek"]="deepseek-r1:70b"
MODEL_MATRIX["gpu-max:llama"]="llama3.3:70b"
MODEL_MATRIX["gpu-max:qwen"]="qwen2.5-coder:72b"
MODEL_MATRIX["gpu-max:deepseek"]="deepseek-r1:70b"

# ---------------------------------------------------------------------------
# VRAM estimates per tier
# ---------------------------------------------------------------------------
declare -A VRAM_ESTIMATE
VRAM_ESTIMATE["cpu"]="0 GB (CPU only)"
VRAM_ESTIMATE["gpu-lite"]="~8 GB"
VRAM_ESTIMATE["gpu-power"]="~48 GB"
VRAM_ESTIMATE["gpu-max"]="~90 GB"

# ---------------------------------------------------------------------------
# Settings per tier: max_iterations and total_timeout
# ---------------------------------------------------------------------------
declare -A TIER_ITERATIONS
TIER_ITERATIONS["cpu"]=5
TIER_ITERATIONS["gpu-lite"]=5
TIER_ITERATIONS["gpu-power"]=5
TIER_ITERATIONS["gpu-max"]=10

declare -A TIER_TIMEOUT
TIER_TIMEOUT["cpu"]="30m"
TIER_TIMEOUT["gpu-lite"]="30m"
TIER_TIMEOUT["gpu-power"]="45m"
TIER_TIMEOUT["gpu-max"]="60m"

# ---------------------------------------------------------------------------
# Profile descriptions per tier
# ---------------------------------------------------------------------------
declare -A PROFILE_DESC
PROFILE_DESC["cpu"]="CPU-only inference"
PROFILE_DESC["gpu-lite"]="lightweight GPU (~8 GB VRAM)"
PROFILE_DESC["gpu-power"]="high-performance GPU (~48 GB VRAM)"
PROFILE_DESC["gpu-max"]="maximum GPU (~90 GB VRAM, extended limits)"

# ---------------------------------------------------------------------------
# Validate inputs
# ---------------------------------------------------------------------------
MATRIX_KEY="${GPU_PROFILE}:${MODEL_FAMILY}"

if [ -z "${MODEL_MATRIX[$MATRIX_KEY]+x}" ]; then
  echo "ERROR: Invalid combination: --gpu-profile '$GPU_PROFILE' --model-family '$MODEL_FAMILY'"
  echo "Valid profiles: cpu, gpu-lite, gpu-power, gpu-max"
  echo "Valid families: llama, qwen, deepseek"
  exit 1
fi

OLLAMA_MODEL="${MODEL_MATRIX[$MATRIX_KEY]}"
MAX_ITERATIONS="${TIER_ITERATIONS[$GPU_PROFILE]}"
TOTAL_TIMEOUT="${TIER_TIMEOUT[$GPU_PROFILE]}"
VRAM="${VRAM_ESTIMATE[$GPU_PROFILE]}"
DESCRIPTION="${PROFILE_DESC[$GPU_PROFILE]}"

# ---------------------------------------------------------------------------
# Paths
# ---------------------------------------------------------------------------
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
QUICBAAS="$REPO_ROOT/bin/quicbaas"
QUICBAASD="$REPO_ROOT/bin/quicbaasd"
DATA_DIR="$SCRIPT_DIR/data"
SOCKET="$SCRIPT_DIR/quicbaas.sock"
SECRETS_DIR="$DATA_DIR/example-secrets"
TENANT_ID="example"
GRPC_PORT="${QUICBAAS_EXAMPLE_GRPC_PORT:-18443}"
TEMPLATE="$SCRIPT_DIR/workflow-template.yaml"
# The server keeps every workflow by its name and refuses another definition under
# the same name, so the name holds the model family as well as the profile.
WORKFLOW_NAME="tictactoe-${GPU_PROFILE}-${MODEL_FAMILY}"
GENERATED_WORKFLOW="$REPO_ROOT/workflows/${WORKFLOW_NAME}.yaml"
WORKSPACE_PATH="$SCRIPT_DIR/output"
SERVER_PID=""

# ---------------------------------------------------------------------------
# Verify binaries exist
# ---------------------------------------------------------------------------
for bin in "$QUICBAAS" "$QUICBAASD"; do
  if [ ! -x "$bin" ]; then
    echo "ERROR: $(basename "$bin") not found at $bin"
    echo "Run 'make build' from the repo root first."
    exit 1
  fi
done
if ! command -v openssl > /dev/null 2>&1; then
  echo "ERROR: openssl not found. The script makes the tenant admin's key with it."
  exit 1
fi

if [ ! -f "$TEMPLATE" ]; then
  echo "ERROR: Workflow template not found at $TEMPLATE"
  exit 1
fi

# ---------------------------------------------------------------------------
# Cleanup: kill server, remove generated files on exit
# ---------------------------------------------------------------------------
cleanup() {
  echo ""
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "Stopping server (PID $SERVER_PID)..."
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  # Kill any orphaned claude/codex processes spawned by the server
  pkill -P "$SERVER_PID" 2>/dev/null || true
  rm -f "$SOCKET" "$SCRIPT_DIR/config.yaml" "$GENERATED_WORKFLOW"
  echo "Cleanup complete."
}
trap cleanup EXIT INT TERM

# ---------------------------------------------------------------------------
# Helpers: client calls
# ---------------------------------------------------------------------------
# Client calls. HOME is the data directory, so a login of your own is never
# used against the example's server.
#
# Only the seal is handled over the local unix socket. The socket carries no
# client certificate, so every other call uses the loopback gRPC port.
qb_socket() {
  HOME="$DATA_DIR" "$QUICBAAS" --address "$SOCKET" --transport grpc --data-dir "$DATA_DIR" "$@"
}

# qb_as <tenant> <certificate> <key> <command...>
qb_as() {
  local tenant="$1" cert="$2" key="$3"
  shift 3
  HOME="$DATA_DIR" "$QUICBAAS" --address "127.0.0.1:$GRPC_PORT" --transport grpc --data-dir "$DATA_DIR" \
    --tls --tls-ca "$DATA_DIR/certs/ca-chain.crt" --tls-cert "$cert" --tls-key "$key" \
    --tenant "$tenant" "$@"
}

# The administrator of the server, who only makes the tenant.
qb_admin() {
  qb_as system "$DATA_DIR/admin/admin.crt" "$DATA_DIR/admin/admin.key" "$@"
}

# The administrator of the tenant, who runs the orchestration.
qb() {
  qb_as "$TENANT_ID" "$SECRETS_DIR/tenant-admin.crt" "$SECRETS_DIR/tenant-admin.key" "$@"
}

# ---------------------------------------------------------------------------
# Profile summary
# ---------------------------------------------------------------------------
echo "=== Tic-Tac-Toe Orchestration Example ==="
echo ""
echo "Profile:      $GPU_PROFILE"
echo "Model family: $MODEL_FAMILY"
echo "Ollama model: $OLLAMA_MODEL"
echo "VRAM:         $VRAM"
echo "Coder:        claude (persistent session)"
echo "Reviewer:     codex (one-shot)"
echo "Workspace:    $WORKSPACE_PATH"
echo "Iterations:   $MAX_ITERATIONS"
echo "Timeout:      $TOTAL_TIMEOUT"
echo ""

# ---------------------------------------------------------------------------
# GPU detection
# ---------------------------------------------------------------------------
if [ "$GPU_PROFILE" != "cpu" ]; then
  if command -v nvidia-smi > /dev/null 2>&1 && nvidia-smi > /dev/null 2>&1; then
    echo "GPU detected:"
    nvidia-smi --query-gpu=name,memory.total --format=csv,noheader 2>/dev/null || true
    echo ""
  else
    echo "WARNING: nvidia-smi not available. GPU tier '$GPU_PROFILE' selected but no GPU detected."
    echo "         Ollama will fall back to CPU inference (significantly slower)."
    echo ""
  fi
fi

# ---------------------------------------------------------------------------
# Model auto-pull: ensure the ollama model is available
# ---------------------------------------------------------------------------
echo "Checking for ollama model '$OLLAMA_MODEL'..."
if ollama list 2>/dev/null | grep -q "^${OLLAMA_MODEL}"; then
  echo "Model '$OLLAMA_MODEL' is available."
else
  echo "Model '$OLLAMA_MODEL' not found locally. Pulling..."
  PULL_RETRIES=3
  PULL_OK=0
  for attempt in $(seq 1 $PULL_RETRIES); do
    if ollama pull "$OLLAMA_MODEL"; then
      PULL_OK=1
      break
    fi
    echo "Pull attempt $attempt/$PULL_RETRIES failed. Retrying in 5s..."
    sleep 5
  done
  if [ "$PULL_OK" -ne 1 ]; then
    echo "ERROR: Failed to pull '$OLLAMA_MODEL' after $PULL_RETRIES attempts."
    exit 1
  fi
  echo "Model '$OLLAMA_MODEL' pulled successfully."
fi
echo ""

# ---------------------------------------------------------------------------
# Generate workflow from template
# ---------------------------------------------------------------------------
echo "Generating workflow from template..."
mkdir -p "$REPO_ROOT/workflows" "$WORKSPACE_PATH"
sed \
  -e "s|{{OLLAMA_MODEL}}|${OLLAMA_MODEL}|g" \
  -e "s|{{WORKFLOW_NAME}}|${WORKFLOW_NAME}|g" \
  -e "s|{{PROFILE_DESC}}|${DESCRIPTION}|g" \
  -e "s|{{MAX_ITERATIONS}}|${MAX_ITERATIONS}|g" \
  -e "s|{{TOTAL_TIMEOUT}}|${TOTAL_TIMEOUT}|g" \
  -e "s|{{WORKSPACE_PATH}}|${WORKSPACE_PATH}|g" \
  "$TEMPLATE" > "$GENERATED_WORKFLOW"

echo "Generated workflow: $GENERATED_WORKFLOW"
echo ""
echo "--- Workflow contents ---"
cat "$GENERATED_WORKFLOW"
echo "--- End workflow ---"
echo ""

# ---------------------------------------------------------------------------
# Start the server
# ---------------------------------------------------------------------------
mkdir -p "$DATA_DIR"
rm -f "$SOCKET"

# The unix socket and gRPC on the loopback address are the only listeners.
cat > "$SCRIPT_DIR/config.yaml" << EOF
server:
  host: localhost
  grpc:
    bind_address: 127.0.0.1
  quic:
    enabled: false
  mcp:
    enabled: false
  mqtt:
    enabled: false
  amqp:
    enabled: false
  stomp:
    enabled: false
iam:
  spiffe_trust_domain: tictactoe.example.test
# The lead agent of this example runs on the local Ollama.
ollama:
  enabled: true
  base_url: http://localhost:11434
orchestration:
  ollama_chat_model: ${OLLAMA_MODEL}
EOF

# The first run initialises the server. Its storage is sealed with a
# passphrase, which is needed again at every start. The passphrase and the two
# PINs are kept in the data directory, in files only their owner can read.
new_secret() {
  if [ ! -s "$1" ]; then
    (umask 077 && openssl rand -hex 16 > "$1")
  fi
}

if [ ! -e "$DATA_DIR/.quicbaasd_init_done" ]; then
  echo "Initialising quicbaasd..."
  (umask 077 && mkdir -p "$SECRETS_DIR")
  chmod 700 "$SECRETS_DIR"
  new_secret "$SECRETS_DIR/passphrase"
  new_secret "$SECRETS_DIR/so-pin"
  new_secret "$SECRETS_DIR/user-pin"
  if ! (umask 077 &&
    QUICBAAS_SO_PIN="$(< "$SECRETS_DIR/so-pin")" \
    QUICBAAS_USER_PIN="$(< "$SECRETS_DIR/user-pin")" \
    "$QUICBAASD" init \
      --data-dir "$DATA_DIR" \
      --config "$SCRIPT_DIR/config.yaml" \
      --hostname localhost \
      --barrier-strategy passphrase \
      --passphrase "$(< "$SECRETS_DIR/passphrase")" \
      --credential-strategy barrier \
      > "$SECRETS_DIR/init.log" 2>&1); then
    echo "ERROR: quicbaasd init failed. Check $SECRETS_DIR/init.log"
    exit 1
  fi
elif [ ! -s "$SECRETS_DIR/passphrase" ]; then
  echo "ERROR: $DATA_DIR is initialised, but its passphrase is not in $SECRETS_DIR."
  echo "Remove $DATA_DIR to start over."
  exit 1
fi

# Start server from repo root so it finds the workflows/ directory.
echo "Starting quicbaasd..."
cd "$REPO_ROOT"
"$QUICBAASD" start \
  --data-dir "$DATA_DIR" \
  --unix-socket "$SOCKET" \
  --grpc-port "$GRPC_PORT" \
  --http-port 0 \
  --config "$SCRIPT_DIR/config.yaml" \
  > "$SCRIPT_DIR/server.log" 2>&1 &
SERVER_PID=$!

echo "Server PID: $SERVER_PID"
echo "Server log: $SCRIPT_DIR/server.log"

# wait_for <what> <command...>: repeat the command until it succeeds.
MAX_WAIT=60
wait_for() {
  local what="$1" waited=0
  shift
  echo "Waiting for $what..."
  until "$@" > /dev/null 2>&1; do
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      echo "ERROR: Server exited unexpectedly. Check $SCRIPT_DIR/server.log"
      tail -20 "$SCRIPT_DIR/server.log"
      exit 1
    fi
    if [ "$waited" -ge "$MAX_WAIT" ]; then
      echo "ERROR: No $what within ${MAX_WAIT}s. Last 20 lines of $SCRIPT_DIR/server.log:"
      tail -20 "$SCRIPT_DIR/server.log"
      exit 1
    fi
    sleep 1
    waited=$((waited + 1))
  done
}

# The server starts sealed and serves nothing else until it is unsealed.
wait_for "the sealed server" qb_socket barrier status
qb_socket barrier unseal --passphrase-stdin < "$SECRETS_DIR/passphrase"
wait_for "the unsealed server" qb_admin orchestrator health

# Orchestration belongs to a tenant, so the first run also makes one.
if [ ! -s "$SECRETS_DIR/tenant-admin.crt" ]; then
  echo "Making the tenant '$TENANT_ID'..."
  (umask 077 && openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -subj "/CN=admin" \
    -keyout "$SECRETS_DIR/tenant-admin.key" \
    -out "$SECRETS_DIR/tenant-admin.csr" 2> /dev/null)
  qb_admin iam tenant provision "$TENANT_ID" \
    --isolation-type prefix \
    --admin-csr "$SECRETS_DIR/tenant-admin.csr" \
    --admin-cert-out "$SECRETS_DIR/tenant-admin.crt"
fi

echo "Server health:"
qb orchestrator health
echo ""

# Show available backends
echo "Available backends:"
qb orchestrator backends
echo ""

# Load workflow
echo "Loading workflow..."
cd "$REPO_ROOT"
qb orchestrator workflow show "$WORKFLOW_NAME"
echo ""

# ---------------------------------------------------------------------------
# Start the orchestration job
# ---------------------------------------------------------------------------
echo "Starting orchestration job..."
echo "Press Ctrl+C to cancel and stop server"
echo ""

# The CLI handles event streaming and display via --verbosity.
# The workflow names the backend and the model of each agent, so the command
# gets neither. --timeout is the limit of one request; the workflow names the
# same limit for the whole job.
JOB_STATUS=0
qb --timeout "$TOTAL_TIMEOUT" orchestrator run \
  "Create a tic-tac-toe game in JavaScript with HTML/CSS frontend, game logic, win detection, and a simple AI opponent" \
  --workflow "$WORKFLOW_NAME" \
  --workflow-file "$GENERATED_WORKFLOW" \
  --poll-interval 5s \
  --verbosity debug || JOB_STATUS=$?

echo ""
if [ "$JOB_STATUS" -eq 0 ]; then
  echo "=== Job finished ==="
else
  echo "=== Job failed (exit code $JOB_STATUS) ==="
fi
echo ""

# Show full audit trail. A search that finds nothing does not end the script.
echo "=== Orchestration Audit Trail ==="
{ grep "orchestration: \[" "$SCRIPT_DIR/server.log" 2>/dev/null || true; } | sed 's/.*orchestration: \[/  [/' | sed 's/","component.*//'
echo ""

# Show errors/warnings
ERRORS=$({ grep "WARN" "$SCRIPT_DIR/server.log" 2>/dev/null || true; } | { grep -v "TLS.*SNI" || true; } | sed 's/.*"msg":"/  /' | sed 's/","component.*//')
if [ -n "$ERRORS" ]; then
  echo "=== Warnings ==="
  echo "$ERRORS"
  echo ""
fi

# Show the first generated files. sed reads the whole list, so find is never cut off.
if [ -d "$WORKSPACE_PATH" ] && [ "$(ls -A "$WORKSPACE_PATH" 2>/dev/null)" ]; then
  echo "=== Generated files in $WORKSPACE_PATH ==="
  find "$WORKSPACE_PATH" -type f -printf "  %p (%s bytes)\n" | sed -n '1,20p'
else
  echo "No output files generated in $WORKSPACE_PATH"
fi

# The script ends with the exit code of the job.
exit "$JOB_STATUS"
