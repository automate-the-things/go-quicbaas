#!/bin/bash
# wait_stack.sh GATE [ARGS...]: wait until one readiness gate of an integration stack passes, or exit 1 naming it.

set -u

COMPOSE=${COMPOSE:-}
DOCKER=${DOCKER:-docker}
NODES="test-node1 test-node2 test-node3"

# NOW_CMD prints the current time in whole seconds; wait_stack_test.sh replaces
# it with a stub clock.
NOW_CMD=${NOW_CMD:-date +%s}

# PROBE_CEILING is the most seconds one probe call may take.
PROBE_CEILING=5

# PROGRESS is set by each probe to what it saw, for the wait and timeout lines.
PROGRESS=

# DEADLINE is the NOW_CMD reading at which the running wait_for gives up; every
# probe call is bounded by the time left before it.
DEADLINE=

now() {
    # shellcheck disable=SC2086 # NOW_CMD is a command with its arguments.
    $NOW_CMD
}

# probe_limit prints the seconds the next probe call may take: PROBE_CEILING,
# or the time left before DEADLINE when that is less. It fails when no time is
# left, so the caller skips the call: curl and timeout read a limit of 0 as no
# limit at all.
probe_limit() {
    local left=$((DEADLINE - $(now)))

    [ "$left" -gt 0 ] || return 1
    [ "$left" -lt "$PROBE_CEILING" ] || left=$PROBE_CEILING
    echo "$left"
}

# diagnose prints the state of every container of the stack and the last 60 log
# lines of each service in WAIT_STACK_DIAGNOSE, for a target whose clean-up
# removes the containers as soon as it fails. It does nothing when that list is
# empty, and a compose call that fails or hangs is named, not fatal: the gate's
# own failure is what the caller reports.
diagnose() {
    local service

    [ -n "${WAIT_STACK_DIAGNOSE:-}" ] || return 0
    echo "  --- container state"
    # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
    timeout 30 $COMPOSE ps -a 2>&1 || echo "  (compose ps failed)"
    for service in $WAIT_STACK_DIAGNOSE; do
        echo "  --- last 60 log lines of ${service}"
        # shellcheck disable=SC2086
        timeout 30 $COMPOSE logs --no-color --tail 60 "$service" 2>&1 || echo "  (compose logs ${service} failed)"
    done
}

# wait_for NAME TIMEOUT STEP PROBE [ARGS...] runs PROBE every STEP seconds until
# it succeeds, and exits 1 naming NAME once TIMEOUT seconds of wall-clock time
# pass first, after diagnose. The time spent probing counts against TIMEOUT, a probe that
# succeeds only after the deadline is a timeout, and no sleep runs past it.
wait_for() {
    local name=$1
    local timeout=$2
    local step=$3
    local start elapsed nap
    shift 3

    start=$(now)
    DEADLINE=$((start + timeout))
    elapsed=0
    while [ "$elapsed" -lt "$timeout" ]; do
        if "$@"; then
            elapsed=$(($(now) - start))
            if [ "$elapsed" -lt "$timeout" ]; then
                echo "  ✓ ${name} ready after ${elapsed}s"
                return 0
            fi
            break
        fi
        elapsed=$(($(now) - start))
        [ "$elapsed" -lt "$timeout" ] || break
        echo "  [${elapsed}s] waiting for ${name}: ${PROGRESS}"
        nap=$((timeout - elapsed))
        [ "$nap" -lt "$step" ] || nap=$step
        sleep "$nap"
        elapsed=$(($(now) - start))
    done

    echo "  ✗ Timeout after ${timeout}s waiting for ${name}: ${PROGRESS}"
    diagnose
    exit 1
}

# ports_ready PORT succeeds when PORT listens inside every integration node.
ports_ready() {
    local port=$1
    local ready=0
    local down=
    local node limit

    for node in $NODES; do
        # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
        if limit=$(probe_limit) && timeout "$limit" $COMPOSE exec -T "$node" sh -c "nc -z localhost ${port}" >/dev/null 2>&1; then
            ready=$((ready + 1))
        else
            down="${down} ${node}"
        fi
    done
    PROGRESS="${ready}/3 ready, not ready:${down}"
    [ "$ready" -eq 3 ]
}

# leader_ready succeeds when every integration node's /api/v1/health/ready
# answers 200, which it does only once every raft shard has a leader.
leader_ready() {
    local ready=0
    local down=
    local node limit

    for node in $NODES; do
        # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
        if limit=$(probe_limit) && timeout "$limit" $COMPOSE exec -T "$node" sh -c "curl -ksf -o /dev/null https://localhost:8080/api/v1/health/ready" >/dev/null 2>&1; then
            ready=$((ready + 1))
        else
            down="${down} ${node}"
        fi
    done
    PROGRESS="${ready}/3 ready, not ready:${down}"
    [ "$ready" -eq 3 ]
}

# storage_ready succeeds when every object-storage backend's Compose
# healthcheck reports healthy. The Floci and MinIO images have no curl, so the
# health is read from the engine, not probed inside the container.
storage_ready() {
    local ready=0
    local down=
    local svc id limit

    for svc in floci minio azurite; do
        id=
        if limit=$(probe_limit); then
            # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
            id=$(timeout "$limit" $COMPOSE ps -q "$svc" 2>/dev/null) || id=
        fi
        if [ -n "$id" ] && limit=$(probe_limit) &&
            [ "$(timeout "$limit" "$DOCKER" inspect --format '{{.State.Health.Status}}' "$id" 2>/dev/null)" = healthy ]; then
            ready=$((ready + 1))
        else
            down="${down} ${svc}"
        fi
    done
    PROGRESS="${ready}/3 ready, not ready:${down}"
    [ "$ready" -eq 3 ]
}

# ollama_ready succeeds when the local Ollama container answers.
ollama_ready() {
    local limit

    PROGRESS="not answering"
    limit=$(probe_limit) || return 1
    # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
    timeout "$limit" $COMPOSE exec -T ollama ollama list >/dev/null 2>&1
}

# http_status METHOD URL [CURL ARGS...] prints URL's HTTP status, 000 when no
# answer arrives in the time probe_limit allows.
http_status() {
    local method=$1
    local url=$2
    local code limit
    shift 2

    if ! limit=$(probe_limit); then
        echo 000
        return 0
    fi
    # The nodes serve TLS only: WAIT_STACK_CA names the CA that verifies them.
    # Verification is never turned off.
    local ca=()
    # A stack that publishes its CA in QUICBAAS_INTEGRATION_CA_FILE is verified
    # against it when WAIT_STACK_CA is not set.
    local cafile="${WAIT_STACK_CA:-${QUICBAAS_INTEGRATION_CA_FILE:-}}"
    [ -z "$cafile" ] || ca=(--cacert "$cafile")
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time "$limit" ${ca[@]+"${ca[@]}"} -X "$method" "$@" "$url" 2>/dev/null) || code=000
    echo "${code:-000}"
}

# nodes_ready URL... succeeds when every URL's readiness endpoint answers 200.
nodes_ready() {
    local url code
    local ready=0

    PROGRESS="HTTP status"
    for url in "$@"; do
        code=$(http_status GET "${url}/api/v1/health/ready")
        PROGRESS="${PROGRESS} ${url}=${code}"
        if [ "$code" = 200 ]; then
            ready=$((ready + 1))
        fi
    done
    [ "$ready" -eq $# ]
}

# node4_added URL... succeeds when one URL accepts AddNode for node4; only the
# Raft leader does, so every node is tried.
node4_added() {
    local url code token

    PROGRESS="HTTP status"
    for url in "$@"; do
        # AddNode needs admin:add_member: log in as the fixture admin first.
        # The token is never printed; a failed login records its status.
        if ! token=$(piv_token "$url"); then
            PROGRESS="${PROGRESS} ${url}=login:${token}"
            continue
        fi
        code=$(http_status POST "${url}/api/v1/cluster/nodes" \
            -H 'Content-Type: application/json' \
            -H "Authorization: Bearer ${token}" \
            -d "{\"shard_id\":1,\"node_id\":4,\"address\":\"quicbaas-node4:63004\",\"identity\":\"${NODE4_IDENTITY}\"}")
        PROGRESS="${PROGRESS} ${url}=${code}"
        if [ "$code" = 200 ]; then
            echo "  AddNode accepted by ${url}"
            return 0
        fi
    done
    return 1
}

# piv_token URL logs in at URL's /api/v1/iam/login/piv with the fixture admin
# certificate (WAIT_STACK_ADMIN_CERT, WAIT_STACK_ADMIN_KEY) and prints the
# access token; on failure it prints the HTTP status (000 for no answer) and
# returns 1. The call is bounded by the time left.
piv_token() {
    local url=$1
    local limit response status body token
    local ca=()

    if ! limit=$(probe_limit); then
        echo 000
        return 1
    fi
    local cafile="${WAIT_STACK_CA:-${QUICBAAS_INTEGRATION_CA_FILE:-}}"
    [ -z "$cafile" ] || ca=(--cacert "$cafile")
    response=$(curl -s --max-time "$limit" ${ca[@]+"${ca[@]}"} \
        --cert "$WAIT_STACK_ADMIN_CERT" --key "$WAIT_STACK_ADMIN_KEY" \
        -X POST -w '\n%{http_code}' "${url}/api/v1/iam/login/piv" 2>/dev/null) || {
        echo 000
        return 1
    }
    status=${response##*$'\n'}
    body=${response%$'\n'*}
    if [ "$status" != 200 ]; then
        echo "${status:-000}"
        return 1
    fi
    token=$(printf '%s' "$body" | grep -o '"access_token" *: *"[^"]*"' | cut -d'"' -f4)
    if [ -z "$token" ]; then
        echo "200-no-token"
        return 1
    fi
    echo "$token"
}

# BARRIER_CA_PATH is the CA file inside the Compose services when the barrier
# gate runs its calls there (unseal-services), and empty when it calls the nodes
# from the host (unseal).
BARRIER_CA_PATH=

# barrier_curl LIMIT NODE PATH [CURL ARGS...] calls the API route PATH of NODE
# with curl, verified against the CA and bounded by LIMIT seconds. NODE is a
# base URL, or a Compose service when BARRIER_CA_PATH is set: curl then runs in
# its container against https://localhost:8080, as the health checks do, so the
# call needs no published port. It returns curl's exit code; in a container also
# 124 when the time is up, or the exit code of a compose exec that failed.
barrier_curl() {
    local limit=$1
    local node=$2
    local path=$3
    local ca=()
    shift 3

    if [ -n "$BARRIER_CA_PATH" ]; then
        # shellcheck disable=SC2086 # COMPOSE is a command with its flags.
        timeout "$limit" $COMPOSE exec -T "$node" curl -s --max-time "$limit" \
            --cacert "$BARRIER_CA_PATH" "$@" "https://localhost:8080${path}" 2>/dev/null
        return
    fi
    local cafile="${WAIT_STACK_CA:-${QUICBAAS_INTEGRATION_CA_FILE:-}}"
    [ -z "$cafile" ] || ca=(--cacert "$cafile")
    curl -s --max-time "$limit" ${ca[@]+"${ca[@]}"} "$@" "${node}${path}" 2>/dev/null
}

# barrier_status_body NODE prints the JSON body of NODE's
# /api/v1/barrier/status. The sealed window serves that route to anyone; once
# the barrier is unsealed the node boots in full and the route asks for a
# credential. A 401 or 403 alone does not say so: it returns 2, "the node may
# have booted", and prints "status CODE", only when the node also answers
# /api/v1/version, which is public and which a sealed node answers 503;
# node_live proves the rest. Any other answer returns 1 and prints why instead:
# "status CODE" for its HTTP status, with "version CODE" after a refusal, or
# "no-status(curl EXIT)" when barrier_curl failed. The body is not printed then.
barrier_status_body() {
    local limit response status version rc

    if ! limit=$(probe_limit); then
        echo "no-status(no time left)"
        return 1
    fi
    response=$(barrier_curl "$limit" "$1" /api/v1/barrier/status -w '\n%{http_code}' </dev/null) || {
        rc=$?
        echo "no-status(curl ${rc})"
        return 1
    }
    status=${response##*$'\n'}
    case $status in
    200) printf '%s' "${response%$'\n'*}" ;;
    401 | 403)
        version=000
        if limit=$(probe_limit); then
            version=$(barrier_curl "$limit" "$1" /api/v1/version -o /dev/null -w '%{http_code}' </dev/null) || version=000
        fi
        if [ "$version" = 200 ]; then
            echo "status ${status}"
            return 2
        fi
        echo "status ${status}, version ${version}"
        return 1
        ;;
    *)
        echo "status ${status}"
        return 1
        ;;
    esac
}

# top_level BODY prints the members of the JSON object BODY without its nested
# objects. The status of a node names the cluster seal's state in an object of
# its own, whose "sealed" is not the node's.
top_level() {
    local body=${1#*\{}

    body=${body%\}*}
    while [[ $body =~ \{[^{}]*\} ]]; do
        body=${body/"${BASH_REMATCH[0]}"/}
    done
    printf '%s' "$body"
}

# node_live NODE succeeds when NODE's /api/v1/health/live answers 200, which a
# sealed node never does: it answers 503 with the code SEALED. It prints the
# HTTP status, and SEALED when the answer has that code, or
# "no-answer(curl EXIT)" when barrier_curl failed.
node_live() {
    local limit response status rc

    if ! limit=$(probe_limit); then
        echo "no-answer(no time left)"
        return 1
    fi
    response=$(barrier_curl "$limit" "$1" /api/v1/health/live -w '\n%{http_code}' </dev/null) || {
        rc=$?
        echo "no-answer(curl ${rc})"
        return 1
    }
    status=${response##*$'\n'}
    if printf '%s' "${response%$'\n'*}" | grep -q '"code" *: *"SEALED"'; then
        echo "${status} SEALED"
        return 1
    fi
    echo "$status"
    [ "$status" = 200 ]
}

# barrier_post NODE PATH posts the JSON on stdin to NODE's route PATH and prints
# the HTTP status, 000 when no answer arrives in the time probe_limit allows.
barrier_post() {
    local code limit

    if ! limit=$(probe_limit); then
        echo 000
        return 0
    fi
    code=$(barrier_curl "$limit" "$1" "$2" -o /dev/null -w '%{http_code}' -X POST \
        -H 'Content-Type: application/json' --data-binary @-) || code=000
    echo "${code:-000}"
}

# barriers_unsealed NODE... succeeds when every NODE gives a positive answer that
# it is unsealed and booted, and then prints what each one answered; barrier_curl
# says what a NODE is. The status route alone does not prove it, so a node counts
# only when barrier_status_body does not say sealed and node_live succeeds. A
# node reads no seal credential
# (docs/SPEC.md, node-package): with no TPM it starts sealed, so this gate,
# acting as the operator, unseals it over the API with WAIT_STACK_SEAL_PASSPHRASE.
# Every sealed node gets its unseal in the same round, because one unsealed node
# of a cluster has no quorum and does not serve. A barrier that was never
# initialised cannot be initialised over the API, so the gate exits 1 at once
# and names the node. The passphrase reaches curl on stdin, never on its command
# line.
barriers_unsealed() {
    local node body code secret rc live
    local ready=0

    secret=$(printf '%s' "$WAIT_STACK_SEAL_PASSPHRASE" | base64 | tr -d '\n')
    PROGRESS="barrier"
    for node in "$@"; do
        rc=0
        body=$(barrier_status_body "$node") || rc=$?
        if [ "$rc" -eq 1 ]; then
            PROGRESS="${PROGRESS} ${node}=${body}"
            continue
        fi
        if [ "$rc" -eq 0 ]; then
            body=$(top_level "$body")
            if printf '%s' "$body" | grep -q '"sealed" *: *false'; then
                rc=2
                body="status sealed=false"
            fi
        fi
        if [ "$rc" -eq 2 ]; then
            if live=$(node_live "$node"); then
                ready=$((ready + 1))
                PROGRESS="${PROGRESS} ${node}=unsealed(${body}, live ${live})"
            else
                PROGRESS="${PROGRESS} ${node}=not-ready(${body}, live ${live})"
            fi
            continue
        fi
        # A sealed node says that it is initialised with a flag and gives no
        # time; a node of an older version gives only the time.
        if printf '%s' "$body" | grep -q -e '"initialized" *: *true' -e '"initialized_at" *: *"[1-9]'; then
            code=$(printf '{"secret":"%s"}' "$secret" | barrier_post "$node" /api/v1/barrier/unseal)
            PROGRESS="${PROGRESS} ${node}=unseal:${code}"
        else
            echo "  ✗ ${node}: its data directory was never initialised; quicbaasd init must run on it before the node starts (test/integration/node-entrypoint.sh does that with QUICBAAS_TEST_SEAL_PASSPHRASE)"
            exit 1
        fi
    done
    [ "$ready" -eq $# ] || return 1
    echo "  answers: ${PROGRESS}"
}

usage() {
    echo "usage: wait_stack.sh grpc|mcp|storage|ollama|leader|ready NAME TIMEOUT URL...|unseal NAME TIMEOUT URL...|unseal-services CA_PATH TIMEOUT SERVICE...|add-node TIMEOUT URL..." >&2
    exit 2
}

gate=${1:-}
[ $# -gt 0 ] && shift

case $gate in
grpc) wait_for "the gRPC ports (50051) on test-node1..3" "${WAIT_TIMEOUT:-30}" 2 ports_ready 50051 ;;
mcp) wait_for "the MCP ports (8888) on test-node1..3" "${WAIT_TIMEOUT:-15}" 2 ports_ready 8888 ;;
storage) wait_for "the storage backends (Floci, MinIO, Azurite)" "${WAIT_TIMEOUT:-30}" 2 storage_ready ;;
ollama) wait_for "the local Ollama container" "${WAIT_TIMEOUT:-120}" 5 ollama_ready ;;
leader) wait_for "a raft leader on test-node1..3 (/api/v1/health/ready)" "${WAIT_TIMEOUT:-120}" 3 leader_ready ;;
ready)
    [ $# -ge 3 ] || usage
    name=$1
    timeout=$2
    shift 2
    wait_for "${name} to report /api/v1/health/ready" "$timeout" 3 nodes_ready "$@"
    ;;
unseal)
    [ $# -ge 3 ] || usage
    name=$1
    timeout=$2
    shift 2
    if [ -z "${WAIT_STACK_SEAL_PASSPHRASE:-}" ]; then
        echo "✗ unseal: WAIT_STACK_SEAL_PASSPHRASE is not set (the nodes read no seal credential; the harness unseals them over the API with it)" >&2
        exit 1
    fi
    wait_for "${name} to report its system barrier unsealed" "$timeout" 3 barriers_unsealed "$@"
    ;;
unseal-services)
    [ $# -ge 3 ] || usage
    for var in COMPOSE WAIT_STACK_SEAL_PASSPHRASE; do
        if [ -z "${!var:-}" ]; then
            echo "✗ unseal-services: ${var} is not set" >&2
            usage
        fi
    done
    BARRIER_CA_PATH=$1
    timeout=$2
    shift 2
    if [ -z "$BARRIER_CA_PATH" ]; then
        echo "✗ unseal-services: CA_PATH is empty" >&2
        usage
    fi
    wait_for "$* to report the system barrier unsealed" "$timeout" 3 barriers_unsealed "$@"
    ;;
add-node)
    [ $# -ge 2 ] || usage
    timeout=$1
    shift
    for var in NODE4_IDENTITY WAIT_STACK_ADMIN_CERT WAIT_STACK_ADMIN_KEY; do
        if [ -z "${!var:-}" ]; then
            echo "✗ add-node: ${var} is not set (AddNode needs node4's spki: identity and the fixture admin's certificate and key)" >&2
            exit 1
        fi
    done
    wait_for "a node to accept AddNode for node4" "$timeout" 3 node4_added "$@"
    ;;
*) usage ;;
esac
