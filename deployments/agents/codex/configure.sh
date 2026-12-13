#!/bin/sh
# Codex agent configuration: writes the MCP and Codex settings from env vars
# and puts the MCP servers on the codex command line. The entrypoint sources it
# before it registers in the fleet and execs codex "$@"; the image build sources
# it alone to check the servers codex lists.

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

# The QuicBaaS MCP server: QUICBAAS_MCP_ADDRESS if set, otherwise
# QUICBAAS_ADDRESS's scheme and host on the MCP port 11443.
MCP_URL="${QUICBAAS_MCP_ADDRESS:-$(echo "${QUICBAAS_ADDRESS}" | sed 's|/*$||; s|:[0-9]*$||'):11443/mcp}"
echo "  MCP URL: ${MCP_URL}"

# Codex reads MCP servers from its own configuration, so each server is passed
# as -c mcp_servers overrides on the codex command line: QuicBaaS as a
# streamable HTTP server, and Serena as a stdio server for the workspace that
# codex starts when a session connects. The image build checks codex lists both
# and that Serena answers an MCP initialize request started with these arguments.
SERENA_MCP_ARGS="start-mcp-server --transport stdio --project /workspace"
if command -v serena >/dev/null 2>&1; then
    echo "  Serena MCP server: available"
    # shellcheck disable=SC2086 # SERENA_MCP_ARGS is split into its arguments.
    SERENA_ARGS_JSON=$(printf '"%s", ' ${SERENA_MCP_ARGS})
    set -- -c 'mcp_servers.serena.command="serena"' -c "mcp_servers.serena.args=[${SERENA_ARGS_JSON%, }]" "$@"
else
    echo "  Serena MCP server: not available (skipped)"
fi
set -- -c "mcp_servers.quicbaas.url=\"${MCP_URL}\"" "$@"

# Write MCP server configuration pointing to QuicBaaS
cat > "${MCP_CONFIG}" <<EOF
{
  "mcpServers": {
    "quicbaas": {
      "type": "http",
      "url": "${MCP_URL}",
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
