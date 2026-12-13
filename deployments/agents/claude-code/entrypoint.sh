#!/bin/sh
set -e

# Claude Code agent entrypoint: writes the agent configuration, registers in the
# QuicBaaS fleet, then execs the agent.

# agent-configure.sh writes the configuration; it is sourced so that the MCP
# server arguments it adds to "$@" reach the agent.
. /usr/local/bin/agent-configure.sh

echo "Starting Claude Code agent..."

# Register in the QuicBaaS fleet registry, which assigns the node its ID;
# the heartbeats and the deregistration address that ID.
TENANT_ID="${QUICBAAS_TENANT_ID:-default}"
NODE_NAME="$(hostname)"
echo "Registering fleet node: ${NODE_NAME}"
NODE_ID=""
if REGISTRATION="$(curl -sf -X POST "${QUICBAAS_ADDRESS}/api/v1/fleet?tenant_id=${TENANT_ID}" \
    -H "Content-Type: application/json" \
    -d "{\"tenant_id\":\"${TENANT_ID}\",\"name\":\"${NODE_NAME}\",\"host\":\"$(hostname -i 2>/dev/null || echo unknown)\",\"node_type\":\"claude-code\",\"backend\":\"acp\",\"work_dir\":\"/workspace\"}" 2>/dev/null)"; then
    NODE_ID="$(printf '%s' "${REGISTRATION}" | sed -n 's/.*"node":{"id":"\([^"]*\)".*/\1/p')"
fi

if [ -n "${NODE_ID}" ]; then
    echo "  Registered as ${NODE_ID}"
    # Background heartbeat (every 30s)
    (while true; do
        sleep 30
        curl -sf -X POST "${QUICBAAS_ADDRESS}/api/v1/fleet/${NODE_ID}/heartbeat?tenant_id=${TENANT_ID}" \
            >/dev/null 2>&1 || true
    done) &
    HEARTBEAT_PID=$!

    # Deregister on exit
    # shellcheck disable=SC2064 # The node ID and PID are fixed when the trap is set.
    trap "curl -sf -X DELETE '${QUICBAAS_ADDRESS}/api/v1/fleet/${NODE_ID}?tenant_id=${TENANT_ID}' >/dev/null 2>&1; kill ${HEARTBEAT_PID} 2>/dev/null" EXIT
else
    echo "  Registration failed (non-fatal)"
fi

# Execute claude with any arguments passed to the container
if [ "${CLAUDE_E2E_MODE}" = "true" ]; then
    echo "E2E mode enabled: running with --dangerously-skip-permissions"
    exec claude --dangerously-skip-permissions "$@"
else
    exec claude "$@"
fi
