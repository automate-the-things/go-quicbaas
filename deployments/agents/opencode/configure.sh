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
        "Content-Type": "application/json"${MCP_AUTH_HEADER}
      }
    }
  }
}
EOF

# OpenCode substitutes {env:NAME} in its configuration when it loads it.
OPENCODE_MCP_HEADERS=""
if [ -n "${QUICBAAS_MCP_TOKEN:-}" ]; then
    OPENCODE_MCP_HEADERS='
      "headers": {"Authorization": "Bearer {env:QUICBAAS_MCP_TOKEN}"},'
fi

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
      "url": "${MCP_URL}",${OPENCODE_MCP_HEADERS}
      "enabled": true
    }${SERENA_MCP}
  }
}
EOF

echo "MCP config written to: ${MCP_CONFIG}"
echo "OpenCode config written to: ${OPENCODE_CONFIG}"
