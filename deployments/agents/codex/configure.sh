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
if [ -n "${QUICBAAS_MCP_TOKEN:-}" ]; then
    set -- -c 'mcp_servers.quicbaas.bearer_token_env_var="QUICBAAS_MCP_TOKEN"' "$@"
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
        "Content-Type": "application/json"${MCP_AUTH_HEADER}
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
