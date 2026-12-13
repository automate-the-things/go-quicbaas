#!/bin/sh
# OpenCode agent configuration: writes the MCP and OpenCode settings from env
# vars. The entrypoint sources it before it registers in the fleet and execs
# the agent; the image build sources it alone to check the configuration
# opencode resolves.

CONFIG_DIR="/home/agent/.config/opencode"
MCP_CONFIG="/workspace/.mcp.json"
OPENCODE_CONFIG="${CONFIG_DIR}/config.json"

# Validate required environment variables
if [ -z "${OPENAI_API_KEY}" ]; then
    echo "ERROR: OPENAI_API_KEY is required" >&2
    exit 1
fi

if [ -z "${QUICBAAS_ADDRESS}" ]; then
    echo "ERROR: QUICBAAS_ADDRESS is required" >&2
    exit 1
fi

OPENAI_URL="${OPENAI_BASE_URL:-https://api.openai.com/v1}"
echo "Configuring OpenCode agent..."
echo "  QuicBaaS address: ${QUICBAAS_ADDRESS}"
echo "  Base URL: ${OPENAI_URL}"

# The QuicBaaS MCP server: QUICBAAS_MCP_ADDRESS if set, otherwise
# QUICBAAS_ADDRESS's scheme and host on the MCP port 11443.
MCP_URL="${QUICBAAS_MCP_ADDRESS:-$(echo "${QUICBAAS_ADDRESS}" | sed 's|/*$||; s|:[0-9]*$||'):11443/mcp}"
echo "  MCP URL: ${MCP_URL}"

# Serena runs as an MCP server over stdio for the workspace; opencode starts it
# when a session connects. OpenCode reads MCP servers from the "mcp" section of
# its own configuration: a local server's command is the executable and its
# arguments. The image build checks opencode debug config lists it and that it
# answers an MCP initialize request started with these arguments.
SERENA_MCP_ARGS="start-mcp-server --transport stdio --project /workspace"
SERENA_MCP=""
if command -v serena >/dev/null 2>&1; then
    echo "  Serena MCP server: available"
    # shellcheck disable=SC2086 # SERENA_MCP_ARGS is split into its arguments.
    SERENA_ARGS_JSON=$(printf ', "%s"' ${SERENA_MCP_ARGS})
    SERENA_MCP=$(cat <<SERENA_EOF
,
    "serena": {
      "type": "local",
      "command": ["serena"${SERENA_ARGS_JSON}],
      "enabled": true
    }
SERENA_EOF
)
else
    echo "  Serena MCP server: not available (skipped)"
fi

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

# Write the OpenCode configuration: the OpenAI provider's options and the MCP
# servers, in the schema opencode loads.
cat > "${OPENCODE_CONFIG}" <<EOF
{
  "\$schema": "https://opencode.ai/config.json",
  "provider": {
    "openai": {
      "options": {
        "apiKey": "${OPENAI_API_KEY}",
        "baseURL": "${OPENAI_URL}"
      }
    }
  },
  "mcp": {
    "quicbaas": {
      "type": "remote",
      "url": "${MCP_URL}",
      "enabled": true
    }${SERENA_MCP}
  }
}
EOF

echo "MCP config written to: ${MCP_CONFIG}"
echo "OpenCode config written to: ${OPENCODE_CONFIG}"
