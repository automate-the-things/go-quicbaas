#!/bin/sh
set -e

# Codex agent entrypoint: writes the agent configuration, checks that the
# QuicBaaS MCP listener answers, then supervises the agent. While the agent
# runs, the node stays registered in the QuicBaaS fleet: a failed registration
# is retried with backoff, and a heartbeat the registry rejects as an unknown
# node registers it again. A stop signal is forwarded to the agent, and when
# the agent exits the node is deregistered and the agent's status returned.

# agent-configure.sh writes the configuration; it is sourced so that the MCP
# server arguments it adds to "$@" reach the agent.
. /usr/local/bin/agent-configure.sh

TENANT_ID="${QUICBAAS_TENANT_ID:-default}"
FLEET_URL="${QUICBAAS_ADDRESS%/}/api/v1/fleet"
NODE_NAME="$(hostname)"
NODE_HOST="$(hostname -i 2>/dev/null || echo unknown)"

# qb_curl runs curl against QuicBaaS, trusting QUICBAAS_CA_CERT when it is set.
qb_curl() {
    if [ -n "${QUICBAAS_CA_CERT:-}" ]; then
        curl --cacert "${QUICBAAS_CA_CERT}" "$@"
    else
        curl "$@"
    fi
}

# mcp_initialize sends the MCP listener an initialize request with the agent's
# credentials, and succeeds when the listener answers with its server info.
mcp_initialize() {
    if [ -n "${QUICBAAS_MCP_TOKEN:-}" ]; then
        set -- -H "Authorization: Bearer ${QUICBAAS_MCP_TOKEN}"
    else
        set --
    fi
    qb_curl -sS --max-time 10 -X POST "${MCP_URL}" \
        -H "Content-Type: application/json" \
        -H "Accept: application/json, text/event-stream" "$@" \
        -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"agent-entrypoint","version":"0"}}}' \
        2>&1 | grep -q '"serverInfo"'
}

echo "Checking the QuicBaaS MCP listener..."
attempt=1
until mcp_initialize; do
    if [ "${attempt}" -ge "${QUICBAAS_MCP_CHECK_ATTEMPTS:-5}" ]; then
        echo "ERROR: the QuicBaaS MCP listener at ${MCP_URL} did not answer an initialize request; check QUICBAAS_MCP_TOKEN and QUICBAAS_CA_CERT" >&2
        exit 1
    fi
    sleep "${attempt}"
    attempt=$((attempt + 1))
done
echo "  MCP listener answered"

# NODE_FILE holds the node ID the registry assigned, empty while the node is
# not registered: the fleet loop writes it, and the deregistration reads it.
NODE_FILE="$(mktemp)"

# register registers the node in the fleet registry, which assigns its ID.
register() {
    reply="$(qb_curl -sf --max-time 10 -X POST "${FLEET_URL}?tenant_id=${TENANT_ID}" \
        -H "Content-Type: application/json" \
        -d "{\"tenant_id\":\"${TENANT_ID}\",\"name\":\"${NODE_NAME}\",\"host\":\"${NODE_HOST}\",\"node_type\":\"codex\",\"backend\":\"acp\",\"work_dir\":\"/workspace\"}")" || return 1
    node_id="$(printf '%s' "${reply}" | sed -n 's/.*"node":{"id":"\([^"]*\)".*/\1/p')"
    [ -n "${node_id}" ] || return 1
    printf '%s\n' "${node_id}" > "${NODE_FILE}"
    echo "  Registered as ${node_id}"
}

# fleet_loop heartbeats the registered node every 30s. Until the node is
# registered it retries the registration, backing off from 1s to 60s; a
# heartbeat the registry answers 404 (it no longer knows the node) registers
# the node again. A stop request ends the loop between steps, so a
# registration in flight is recorded and the node it made deregistered.
fleet_loop() {
    sleep_pid=""
    stop=""
    trap 'stop=1; kill "${sleep_pid}" 2>/dev/null || true' TERM
    delay=30
    [ -s "${NODE_FILE}" ] || delay=1
    while [ -z "${stop}" ]; do
        sleep "${delay}" &
        sleep_pid=$!
        wait "${sleep_pid}" || true
        [ -z "${stop}" ] || break
        node_id="$(cat "${NODE_FILE}")"
        if [ -n "${node_id}" ]; then
            code="$(qb_curl -s --max-time 10 -o /dev/null -w '%{http_code}' \
                -X POST "${FLEET_URL}/${node_id}/heartbeat?tenant_id=${TENANT_ID}")" || true
            [ "${code}" = 404 ] || continue
            echo "  The registry no longer knows ${node_id}; registering again"
            : > "${NODE_FILE}"
            delay=1
        fi
        if register; then
            delay=30
        else
            echo "  Registration failed; retrying in ${delay}s"
            delay=$((delay * 2))
            [ "${delay}" -le 60 ] || delay=60
        fi
    done
}

echo "Registering fleet node: ${NODE_NAME}"
register || echo "  Registration failed; retrying in the background"
fleet_loop &
FLEET_PID=$!

echo "Starting Codex agent..."
# The agent runs as a child so that this shell stays to forward stop signals
# and deregister the node. An asynchronous command's stdin is /dev/null unless
# it is redirected, so the agent is given this shell's stdin explicitly.
exec 3<&0
# The MCP server overrides agent-configure.sh added lead "$@".
if [ "${CODEX_E2E_MODE}" = "true" ]; then
    echo "E2E mode enabled: running with --full-auto"
    codex --full-auto "$@" 0<&3 3<&- &
else
    codex "$@" 0<&3 3<&- &
fi
AGENT_PID=$!
exec 3<&-
trap 'kill -TERM "${AGENT_PID}" 2>/dev/null || true' TERM INT HUP

status=0
while :; do
    if wait "${AGENT_PID}"; then status=0; else status=$?; fi
    # A trapped signal interrupts wait: wait again until the agent has exited.
    kill -0 "${AGENT_PID}" 2>/dev/null || break
done
trap - TERM INT HUP

kill "${FLEET_PID}" 2>/dev/null || true
wait "${FLEET_PID}" 2>/dev/null || true
node_id="$(cat "${NODE_FILE}" 2>/dev/null || true)"
if [ -n "${node_id}" ]; then
    echo "Deregistering fleet node ${node_id}"
    qb_curl -sf --max-time 10 -X DELETE "${FLEET_URL}/${node_id}?tenant_id=${TENANT_ID}" >/dev/null 2>&1 || true
fi
rm -f "${NODE_FILE}"
exit "${status}"
