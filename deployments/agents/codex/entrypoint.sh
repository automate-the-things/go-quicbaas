#!/bin/sh
set -e

# Codex agent entrypoint: writes the MCP and Codex settings from env vars, then execs the agent.

CONFIG_DIR="/home/agent/.codex"
MCP_CONFIG="/workspace/.mcp.json"
CODEX_CONFIG="${CONFIG_DIR}/config.json"

# Validate required environment variables
if [ -z "${OPENAI_API_KEY}" ]; then
    echo "INFO: OPENAI_API_KEY not set, using mounted credentials from ~/.codex"
fi

if [ -z "${QUICBAAS_ADDRESS}" ]; then
    echo "ERROR: QUICBAAS_ADDRESS is required" >&2
    exit 1
fi

echo "Configuring Codex agent..."
echo "  QuicBaaS address: ${QUICBAAS_ADDRESS}"
echo "  Base URL: ${OPENAI_BASE_URL:-https://api.openai.com}"

# Serena runs as an MCP server over stdio for the workspace; codex starts it
# when a session connects. Codex reads MCP servers from its own configuration,
# so the server is passed as -c mcp_servers overrides on the codex command line.
# The image build checks codex lists it and that it answers an MCP initialize
# request started with these arguments.
SERENA_MCP_ARGS="start-mcp-server --transport stdio --project /workspace"
if command -v serena >/dev/null 2>&1; then
    echo "  Serena MCP server: available"
    # shellcheck disable=SC2086 # SERENA_MCP_ARGS is split into its arguments.
    SERENA_ARGS_JSON=$(printf '"%s", ' ${SERENA_MCP_ARGS})
    set -- -c 'mcp_servers.serena.command="serena"' -c "mcp_servers.serena.args=[${SERENA_ARGS_JSON%, }]" "$@"
else
    echo "  Serena MCP server: not available (skipped)"
fi

# Write MCP server configuration pointing to QuicBaaS
cat > "${MCP_CONFIG}" <<EOF
{
  "mcpServers": {
    "quicbaas": {
      "type": "http",
      "url": "${QUICBAAS_ADDRESS}/mcp",
      "headers": {
        "Content-Type": "application/json"
      }
    }
  }
}
EOF

# Write Codex agent configuration
cat > "${CODEX_CONFIG}" <<EOF
{
  "baseUrl": "${OPENAI_BASE_URL:-https://api.openai.com}",
  "hooks": {
    "preCommand": "echo '[hook] pre-command'",
    "postCommand": "echo '[hook] post-command exit='\$?"
  }
}
EOF

echo "MCP config written to: ${MCP_CONFIG}"
echo "Codex config written to: ${CODEX_CONFIG}"
echo "Starting Codex agent..."

# Self-register with QuicBaaS fleet registry
AGENT_ID="$(hostname)-$(date +%s)"
TENANT_ID="${QUICBAAS_TENANT_ID:-default}"

if [ -n "${QUICBAAS_ADDRESS}" ] && [ "${QUICBAAS_FLEET_REGISTRATION:-true}" != "false" ]; then
    echo "Registering fleet node: ${AGENT_ID}"
    curl -sf -X POST "${QUICBAAS_ADDRESS}/api/v1/fleet?tenant_id=${TENANT_ID}" \
        -H "Content-Type: application/json" \
        -d "{\"tenant_id\":\"${TENANT_ID}\",\"name\":\"$(hostname)\",\"host\":\"$(hostname -i 2>/dev/null || echo unknown)\",\"node_type\":\"codex\",\"backend\":\"acp\",\"work_dir\":\"/workspace\",\"id\":\"${AGENT_ID}\"}" \
        >/dev/null 2>&1 && echo "  Registered as ${AGENT_ID}" || echo "  Registration failed (non-fatal)"

    # Background heartbeat (every 30s)
    (while true; do
        sleep 30
        curl -sf -X POST "${QUICBAAS_ADDRESS}/api/v1/fleet/${AGENT_ID}/heartbeat?tenant_id=${TENANT_ID}" \
            >/dev/null 2>&1
    done) &
    HEARTBEAT_PID=$!

    # Deregister on exit
    trap "curl -sf -X DELETE '${QUICBAAS_ADDRESS}/api/v1/fleet/${AGENT_ID}?tenant_id=${TENANT_ID}' >/dev/null 2>&1; kill ${HEARTBEAT_PID} 2>/dev/null" EXIT
fi

# Execute codex with any arguments passed to the container
if [ "${CODEX_E2E_MODE}" = "true" ]; then
    echo "E2E mode enabled: running with --full-auto"
    exec codex --full-auto "$@"
else
    exec codex "$@"
fi
