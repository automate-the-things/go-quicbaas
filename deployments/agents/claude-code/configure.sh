#!/bin/sh
# Claude Code agent configuration: writes the MCP and Claude settings from env
# vars. The entrypoint sources it before it registers in the fleet and execs
# the agent; the image build sources it alone to check the configuration.

CONFIG_DIR="${HOME}/.claude"
MCP_CONFIG="/workspace/.mcp.json"
CLAUDE_SETTINGS="${CONFIG_DIR}/settings.json"

# Validate required environment variables
if [ -z "${ANTHROPIC_API_KEY}" ]; then
    echo "INFO: ANTHROPIC_API_KEY not set, using mounted OIDC credentials from ~/.claude"
fi

if [ -z "${QUICBAAS_ADDRESS}" ]; then
    echo "ERROR: QUICBAAS_ADDRESS is required" >&2
    exit 1
fi

echo "Configuring Claude Code agent..."
echo "  QuicBaaS address: ${QUICBAAS_ADDRESS}"
echo "  Base URL: ${ANTHROPIC_BASE_URL:-https://api.anthropic.com}"

# Ensure .claude.json exists (Claude Code requires it).
# Try HOME first, fall back to workspace if not writable.
CLAUDE_JSON="${HOME}/.claude.json"
if [ ! -f "${CLAUDE_JSON}" ]; then
    echo '{}' > "${CLAUDE_JSON}" 2>/dev/null || \
    echo '{}' > "/workspace/.claude.json" 2>/dev/null || true
fi

# The QuicBaaS MCP server listens with TLS only, on port 11443 of the QuicBaaS
# host: QUICBAAS_MCP_ADDRESS if set, otherwise https:// on QUICBAAS_ADDRESS's
# host. Its authorization takes a bearer token, QUICBAAS_MCP_TOKEN, which the
# clients read from the environment, so it is never written to a file.
# QUICBAAS_CA_CERT, when set, is the CA bundle the listener's certificate
# chains to. The entrypoint sends the listener an initialize request with them.
MCP_HOST="$(echo "${QUICBAAS_ADDRESS}" | sed 's|^[A-Za-z][A-Za-z0-9+.-]*://||; s|/.*$||; s|:[0-9]*$||')"
MCP_URL="${QUICBAAS_MCP_ADDRESS:-https://${MCP_HOST}:11443/mcp}"
case "${MCP_URL}" in
    https://*) ;;
    *)
        echo "ERROR: the QuicBaaS MCP listener serves TLS only; ${MCP_URL} is not an https:// URL" >&2
        exit 1
        ;;
esac
echo "  MCP URL: ${MCP_URL}"
if [ -n "${QUICBAAS_MCP_TOKEN:-}" ]; then
    echo "  MCP credentials: the bearer token in QUICBAAS_MCP_TOKEN"
else
    echo "  MCP credentials: none (QUICBAAS_MCP_TOKEN is not set)"
fi
if [ -n "${QUICBAAS_CA_CERT:-}" ]; then
    if [ ! -r "${QUICBAAS_CA_CERT}" ]; then
        echo "ERROR: QUICBAAS_CA_CERT ${QUICBAAS_CA_CERT} is not readable" >&2
        exit 1
    fi
    # The agent CLIs trust the system roots and the QuicBaaS CA.
    CA_BUNDLE="${HOME}/.quicbaas-ca-bundle.crt"
    cat /etc/ssl/certs/ca-certificates.crt "${QUICBAAS_CA_CERT}" > "${CA_BUNDLE}" 2>/dev/null ||
        cat "${QUICBAAS_CA_CERT}" > "${CA_BUNDLE}"
    export SSL_CERT_FILE="${CA_BUNDLE}" NODE_EXTRA_CA_CERTS="${QUICBAAS_CA_CERT}"
fi
# The token reaches the MCP clients that read .mcp.json as a reference to the
# environment variable, which they expand when they connect.
MCP_AUTH_HEADER=""
if [ -n "${QUICBAAS_MCP_TOKEN:-}" ]; then
    # shellcheck disable=SC2016 # The reference is written, not expanded.
    MCP_AUTH_HEADER=',
        "Authorization": "Bearer ${QUICBAAS_MCP_TOKEN}"'
fi

# Serena runs as an MCP server over stdio for the workspace; the client starts
# it when it connects. The image build checks it answers an MCP initialize
# request started with these arguments.
SERENA_MCP_ARGS="start-mcp-server --transport stdio --project /workspace"
SERENA_BLOCK=""
if command -v serena >/dev/null 2>&1; then
    echo "  Serena MCP server: available"
    # shellcheck disable=SC2086 # SERENA_MCP_ARGS is split into its arguments.
    SERENA_ARGS_JSON=$(printf '"%s", ' ${SERENA_MCP_ARGS})
    SERENA_BLOCK=$(cat <<SERENA_EOF
,
    "serena": {
      "type": "stdio",
      "command": "serena",
      "args": [${SERENA_ARGS_JSON%, }]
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
        "Content-Type": "application/json"${MCP_AUTH_HEADER}
      }
    }${SERENA_BLOCK}
  }
}
EOF

# Write Claude settings with hook configuration for task lifecycle (non-fatal if read-only mount)
cat > "${CLAUDE_SETTINGS}" <<EOF
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "echo '[hook] pre-tool: '\$CLAUDE_TOOL_NAME"
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "echo '[hook] post-tool: '\$CLAUDE_TOOL_NAME' exit='\$CLAUDE_TOOL_EXIT_CODE"
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo '[hook] agent stopped'"
          }
        ]
      }
    ]
  }
}
EOF

echo "MCP config written to: ${MCP_CONFIG}"
echo "Claude settings written to: ${CLAUDE_SETTINGS}"
