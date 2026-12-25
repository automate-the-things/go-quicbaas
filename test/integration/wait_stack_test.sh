#!/bin/sh
# wait_stack_test.sh runs wait_stack.sh against stub compose, docker, curl and
# sleep binaries placed first on PATH and a stub clock: each gate passes when
# every probe answers, and when one never does it exits 1 once its timeout of
# clock time passes, probing time included, naming the gate and what was not
# ready; every probe call is bounded by the time left. It also proves every
# Makefile call of wait_stack.sh stops the target on that failure, so no test
# runs against a stack that never became ready.
#
# Run by `make check-workspace-script`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/wait_stack.sh
makefile=$here/../../Makefile
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "wait_stack_test: $*" >&2
	exit 1
}

mkdir "$tmp/bin" "$tmp/barrier" "$tmp/gate-tmp"

# STUB_DOWN names what never becomes ready: NODE:PORT for a port inside a
# node, a service name for a storage backend or ollama, a URL prefix for an
# HTTP probe. Every other probe succeeds.
#
# Time is a stub clock: the file $STUB_CLOCK holds the seconds since the gate
# started, NOW_CMD prints it, sleep moves it on, and each curl call or
# `compose exec` moves it on by STUB_PROBE_SECS (default 0), or by its limit
# (curl --max-time, the timeout stub's first argument) when that is smaller,
# and then fails as a timed-out call does; STUB_OVERRUN replaces curl's limit,
# for a call that runs past it. Every limit a probe call receives is
# appended to $STUB_LIMITS.

# The stub clock prints the stub time.
cat >"$tmp/bin/clock" <<'EOF'
#!/bin/sh
cat "$STUB_CLOCK"
EOF

# advance SECS LIMIT moves the stub clock on by SECS, or by LIMIT when that is
# smaller, and then exits 1, as a call its limit cut short does.
cat >"$tmp/bin/advance" <<'EOF'
#!/bin/sh
secs=$1
cut=0
if [ "$2" -lt "$secs" ]; then
	secs=$2
	cut=1
fi
echo $(($(cat "$STUB_CLOCK") + secs)) >"$STUB_CLOCK"
exit $cut
EOF

# The stub timeout records its limit and runs the command with STUB_LIMIT set.
cat >"$tmp/bin/timeout" <<'EOF'
#!/bin/sh
echo "$1" >>"$STUB_LIMITS"
STUB_LIMIT=$1
export STUB_LIMIT
shift
exec "$@"
EOF

# The stub compose answers `exec -T NODE sh -c "nc -z localhost PORT"`,
# `exec -T ollama ollama list`, `ps -q SERVICE`, `exec -T SERVICE cat PATH`
# with a CA that names both and exists from STUB_CA_AT on, and
# `port SERVICE 8080` with host port 3N080 for test-nodeN, or none for the
# service STUB_NO_PORT names.
cat >"$tmp/bin/compose" <<'EOF'
#!/bin/sh
while [ $# -gt 0 ] && [ "$1" != exec ] && [ "$1" != ps ] && [ "$1" != port ]; do
	shift
done
case $1 in
exec)
	"$(dirname "$0")/advance" "${STUB_PROBE_SECS:-0}" "${STUB_LIMIT:?compose exec ran without timeout}" || exit 124
	if [ "$4" = cat ]; then
		[ "$(cat "$STUB_CLOCK")" -ge "${STUB_CA_AT:-0}" ] || exit 1
		echo "CA $5 of $3"
		exit 0
	fi
	if [ "$3" = ollama ]; then
		target=ollama
	else
		target="$3:${6##* }"
	fi
	[ "$target" != "${STUB_DOWN:-}" ] || exit 1
	;;
ps) echo "id-$3" ;;
port)
	: "${STUB_LIMIT:?compose port ran without timeout}"
	[ "$2" != "${STUB_NO_PORT:-}" ] || exit 1
	echo "0.0.0.0:3${2#test-node}080"
	;;
esac
exit 0
EOF

# The stub docker answers `inspect --format ... ID` with the health status.
cat >"$tmp/bin/docker" <<'EOF'
#!/bin/sh
for id; do :; done
if [ "$id" = "id-${STUB_DOWN:-}" ]; then
	echo starting
else
	echo healthy
fi
EOF

# The stub curl prints the -w status for its last argument, the URL: 503 for a
# URL under STUB_DOWN or while the stub clock is before STUB_UP_AT, else 200.
#
# The barrier routes play the node whose state is the file $STUB_BARRIER/PORT:
# "new" (never initialised), "sealed" (initialised), "open" (unsealed), "booted"
# (the status route asks for a credential), "stuck" (refuses to unseal), "error"
# (the status route answers 503) or "exit-N" (curl fails with exit code N).
# initialize opens a new barrier, unseal a sealed one, and each appends its name,
# the port and the body it read to $STUB_BARRIER/posts. The CA file every call
# verifies with is copied to $STUB_BARRIER/ca.
cat >"$tmp/bin/curl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$STUB_CALLS"
[ -z "${STUB_CURL_ARGS:-}" ] || echo "$*" >>"$STUB_CURL_ARGS"
limit=
prev=
for url; do
	[ "$prev" != --max-time ] || limit=$url
	prev=$url
done
echo "${limit:?curl ran without --max-time}" >>"$STUB_LIMITS"
"$(dirname "$0")/advance" "${STUB_PROBE_SECS:-0}" "${STUB_OVERRUN:-$limit}" || {
	printf 000
	exit 28
}
case $url in
*/api/v1/barrier/*)
	ca=
	prev=
	for arg; do
		[ "$prev" != --cacert ] || ca=$arg
		prev=$arg
	done
	cat "${ca:?curl ran without --cacert}" >"$STUB_BARRIER/ca"
	port=${url#https://localhost:}
	port=${port%%/*}
	state=$(cat "$STUB_BARRIER/$port")
	;;
esac
case $url in
*/api/v1/barrier/status)
	case $state in
	new) printf '{"sealed":true,"initialized_at":"0001-01-01T00:00:00Z"}\n200' ;;
	sealed | stuck) printf '{"sealed":true,"initialized_at":"2026-01-02T03:04:05Z"}\n200' ;;
	open) printf '{"sealed":false,"initialized_at":"2026-01-02T03:04:05Z"}\n200' ;;
	booted) printf '{"error":"unauthorized"}\n401' ;;
	error) printf '{"error":"stub-status-body"}\n503' ;;
	exit-*)
		printf '\n000'
		exit "${state#exit-}"
		;;
	esac
	;;
*/api/v1/barrier/initialize | */api/v1/barrier/unseal)
	echo "${url##*/} $port $(cat)" >>"$STUB_BARRIER/posts"
	case ${url##*/}:$state in
	initialize:new | unseal:sealed)
		echo open >"$STUB_BARRIER/$port"
		printf 200
		;;
	*) printf 403 ;;
	esac
	;;
"${STUB_DOWN:-none}"*) printf 503 ;;
*/api/v1/iam/login/piv) printf '{"access_token":"stub-token"}\n200' ;;
*) if [ "$(cat "$STUB_CLOCK")" -lt "${STUB_UP_AT:-0}" ]; then printf 503; else printf 200; fi ;;
esac
EOF

# The stub sleep returns at once, moves the stub clock on and counts the probe
# rounds that waited.
cat >"$tmp/bin/sleep" <<'EOF'
#!/bin/sh
echo "$1" >>"$STUB_SLEEPS"
echo $(($(cat "$STUB_CLOCK") + $1)) >"$STUB_CLOCK"
EOF
chmod +x "$tmp/bin/clock" "$tmp/bin/advance" "$tmp/bin/timeout" \
	"$tmp/bin/compose" "$tmp/bin/docker" "$tmp/bin/curl" "$tmp/bin/sleep"

# run_gate GATE [ARGS...] runs wait_stack.sh with the stubs and the stub clock
# at 0, storing its output in $tmp/out, its sleeps in $tmp/sleeps and its probe
# limits in $tmp/limits, and returns the script's status.
run_gate() {
	: >"$tmp/sleeps"
	: >"$tmp/limits"
	: >"$tmp/calls"
	echo 0 >"$tmp/clock"
	PATH="$tmp/bin:$PATH" \
		COMPOSE="$tmp/bin/compose -p stub -f stub.yml" \
		DOCKER="$tmp/bin/docker" \
		NOW_CMD="$tmp/bin/clock" \
		STUB_CLOCK="$tmp/clock" \
		STUB_LIMITS="$tmp/limits" \
		STUB_SLEEPS="$tmp/sleeps" \
		STUB_CALLS="$tmp/calls" \
		STUB_BARRIER="$tmp/barrier" \
		TMPDIR="$tmp/gate-tmp" \
		bash "$script" "$@" >"$tmp/out" 2>&1
}

# expect_ready LABEL GATE [ARGS...]: every probe answers, so the gate exits 0
# without waiting.
expect_ready() {
	label=$1
	shift
	run_gate "$@" || fail "$label ready: exit $?, want 0; output: $(tail -n 3 "$tmp/out")"
	grep -q '✓ .* ready after 0s' "$tmp/out" || fail "$label ready: no ready line"
	[ ! -s "$tmp/sleeps" ] || fail "$label ready: waited before passing"
}

# expect_timeout LABEL ROUNDS MESSAGE GATE [ARGS...]: STUB_DOWN never becomes
# ready, so the gate exits 1 after ROUNDS waits with MESSAGE.
expect_timeout() {
	label=$1
	rounds=$2
	message=$3
	shift 3
	status=0
	run_gate "$@" || status=$?
	[ "$status" = 1 ] || fail "$label timeout: exit $status, want 1"
	grep -qF "$message" "$tmp/out" ||
		fail "$label timeout: want '$message'; output: $(tail -n 2 "$tmp/out")"
	got=$(wc -l <"$tmp/sleeps" | tr -d ' ')
	[ "$got" = "$rounds" ] || fail "$label timeout: waited $got rounds, want $rounds"
	if grep -q 'ready after' "$tmp/out"; then
		fail "$label timeout: a ready line was printed"
	fi
}

urls="https://test-node1:8080 https://test-node2:8080 https://test-node3:8080"

# (i) gRPC: test-node2's port 50051 never listens.
expect_ready gRPC grpc
STUB_DOWN=test-node2:50051 WAIT_TIMEOUT=4 expect_timeout gRPC 2 \
	"✗ Timeout after 4s waiting for the gRPC ports (50051) on test-node1..3: 2/3 ready, not ready: test-node2" grpc

# (ii) MCP: test-node3's port 8888 never listens.
expect_ready MCP mcp
STUB_DOWN=test-node3:8888 WAIT_TIMEOUT=4 expect_timeout MCP 2 \
	"✗ Timeout after 4s waiting for the MCP ports (8888) on test-node1..3: 2/3 ready, not ready: test-node3" mcp

# (iii) Storage: MinIO's healthcheck never reports healthy.
expect_ready storage storage
STUB_DOWN=minio WAIT_TIMEOUT=6 expect_timeout storage 3 \
	"✗ Timeout after 6s waiting for the storage backends (Floci, MinIO, Azurite): 2/3 ready, not ready: minio" storage

# (iv) Ollama: the local container never answers.
expect_ready Ollama ollama
STUB_DOWN=ollama WAIT_TIMEOUT=10 expect_timeout Ollama 2 \
	"✗ Timeout after 10s waiting for the local Ollama container" ollama

# (iv-b) Raft leader: test-node2's /api/v1/health/ready never answers 200.
expect_ready leader leader
STUB_DOWN=test-node2:https://localhost:8080/api/v1/health/ready WAIT_TIMEOUT=6 expect_timeout leader 2 \
	"✗ Timeout after 6s waiting for a raft leader on test-node1..3 (/api/v1/health/ready): 2/3 ready, not ready: test-node2" leader

# (v) Cluster readiness: node 2 answers 503.
# shellcheck disable=SC2086 # urls is a list of URLs.
expect_ready "cluster nodes" ready "cluster nodes 1-3" 6 $urls
# shellcheck disable=SC2086
STUB_DOWN=https://test-node2 expect_timeout "cluster nodes" 2 \
	"✗ Timeout after 6s waiting for cluster nodes 1-3 to report /api/v1/health/ready: HTTP status https://test-node1:8080=200 https://test-node2:8080=503 https://test-node3:8080=200" \
	ready "cluster nodes 1-3" 6 $urls
# The nodes serve TLS only: with WAIT_STACK_CA set every probe verifies them
# with that CA, and none turns verification off.
# shellcheck disable=SC2086
WAIT_STACK_CA=/stub/ca.crt expect_ready "cluster nodes TLS" ready "cluster nodes 1-3" 6 $urls
got=$(grep -c -- '--cacert /stub/ca.crt' "$tmp/calls")
[ "$got" = 3 ] || fail "cluster nodes TLS: $got probes passed --cacert /stub/ca.crt, want 3"
if grep -q -e ' -k ' -e '--insecure' "$tmp/calls"; then
	fail "cluster nodes TLS: a probe turned certificate verification off"
fi

# (vi) AddNode: the fixture admin logs in with PIV, then AddNode carries the
# bearer and node4's spki: identity; no node accepts it when all are down.
NODE4_IDENTITY=spki:0123abcd
WAIT_STACK_ADMIN_CERT=/stub/admin.crt
WAIT_STACK_ADMIN_KEY=/stub/admin.key
export NODE4_IDENTITY WAIT_STACK_ADMIN_CERT WAIT_STACK_ADMIN_KEY
# shellcheck disable=SC2086
WAIT_STACK_CA=/stub/ca.crt expect_ready AddNode add-node 6 $urls
grep -q 'AddNode accepted by https://test-node1:8080' "$tmp/out" || fail "AddNode ready: the accepting node is not named"
grep -q -- '--cacert /stub/ca.crt --cert /stub/admin.crt --key /stub/admin.key -X POST .*https://test-node1:8080/api/v1/iam/login/piv$' "$tmp/calls" ||
	fail "AddNode ready: no PIV login with the fixture admin certificate"
grep -q -- '--cacert /stub/ca.crt -X POST .*-H Authorization: Bearer stub-token .*"identity":"spki:0123abcd".*https://test-node1:8080/api/v1/cluster/nodes$' "$tmp/calls" ||
	fail "AddNode ready: AddNode did not carry the bearer token and node4's identity"
if grep -q 'stub-token' "$tmp/out"; then
	fail "AddNode ready: the access token was printed"
fi
# shellcheck disable=SC2086
STUB_DOWN=https://test-node expect_timeout AddNode 2 \
	"✗ Timeout after 6s waiting for a node to accept AddNode for node4: HTTP status https://test-node1:8080=login:503 https://test-node2:8080=login:503" \
	add-node 6 $urls
# Without node4's identity or the admin credential the gate refuses to start.
for var in NODE4_IDENTITY WAIT_STACK_ADMIN_CERT WAIT_STACK_ADMIN_KEY; do
	status=0
	(
		eval "$var="
		# shellcheck disable=SC2086
		run_gate add-node 6 $urls
	) || status=$?
	[ "$status" = 1 ] || fail "AddNode without $var: exit $status, want 1"
	grep -qF "add-node: $var is not set" "$tmp/out" || fail "AddNode without $var: no message naming it"
	[ ! -s "$tmp/calls" ] || fail "AddNode without $var: a request was sent"
done

# (vii) node4 readiness.
STUB_DOWN=https://test-node4 expect_timeout node4 3 \
	"✗ Timeout after 9s waiting for node4 to report /api/v1/health/ready: HTTP status https://test-node4:8080=503" \
	ready node4 9 https://test-node4:8080
WAIT_STACK_CA=/stub/ca.crt expect_ready "node4 TLS" ready node4 9 https://test-node4:8080
grep -q -- '--cacert /stub/ca.crt .*https://test-node4:8080/api/v1/health/ready$' "$tmp/calls" ||
	fail "node4 TLS: the readiness probe did not pass --cacert /stub/ca.crt"

# expect_clock LABEL CLOCK LIMITS: the gate just run ended at stub time CLOCK,
# and its probe calls received LIMITS, in order, each no more than the time
# left before the deadline.
expect_clock() {
	got=$(cat "$tmp/clock")
	[ "$got" = "$2" ] || fail "$1: ended at ${got}s, want ${2}s"
	got=$(tr '\n' ' ' <"$tmp/limits")
	[ "$got" = "$3 " ] || fail "$1: probe limits '$got', want '$3 '"
}

# (viii) Probes slower than STEP still time out at TIMEOUT, not TIMEOUT times the
# probes: node 1 answers after 5s, node 2's call gets the 1s left and is cut,
# and node 3 is not called once no time is left.
# shellcheck disable=SC2086
STUB_DOWN=https://test-node2 STUB_PROBE_SECS=5 expect_timeout "slow nodes" 0 \
	"✗ Timeout after 6s waiting for cluster nodes 1-3 to report /api/v1/health/ready: HTTP status https://test-node1:8080=200 https://test-node2:8080=000 https://test-node3:8080=000" \
	ready "cluster nodes 1-3" 6 $urls
expect_clock "slow nodes" 6 "5 1"
STUB_PROBE_SECS=3 WAIT_TIMEOUT=4 expect_timeout "slow gRPC" 0 \
	"✗ Timeout after 4s waiting for the gRPC ports (50051) on test-node1..3: 1/3 ready, not ready: test-node2 test-node3" grpc
expect_clock "slow gRPC" 4 "4 1"

# (ix) A probe that would succeed only after the deadline is a timeout: node4
# answers 200 from 7s, the second probe gets the 1s left and is cut at 6s.
STUB_UP_AT=7 STUB_PROBE_SECS=2 expect_timeout "late node4" 1 \
	"✗ Timeout after 6s waiting for node4 to report /api/v1/health/ready: HTTP status https://test-node4:8080=000" \
	ready node4 6 https://test-node4:8080
grep -qF '[2s] waiting for node4' "$tmp/out" || fail "late node4: the wait line does not print the elapsed 2s"
expect_clock "late node4" 6 "5 1"
# A call that overruns its limit and answers 200 at 8s is still a timeout.
STUB_OVERRUN=99 STUB_PROBE_SECS=8 expect_timeout "overrun node4" 0 \
	"✗ Timeout after 6s waiting for node4 to report /api/v1/health/ready: HTTP status https://test-node4:8080=200" \
	ready node4 6 https://test-node4:8080

# (x) Probes that succeed in time print ready with the real elapsed time.
status=0
# shellcheck disable=SC2086
STUB_PROBE_SECS=1 run_gate ready "cluster nodes 1-3" 6 $urls || status=$?
[ "$status" = 0 ] || fail "slow ready: exit $status, want 0; output: $(tail -n 2 "$tmp/out")"
grep -qF '✓ cluster nodes 1-3 to report /api/v1/health/ready ready after 3s' "$tmp/out" ||
	fail "slow ready: no 'ready after 3s' line; output: $(tail -n 2 "$tmp/out")"
expect_clock "slow ready" 3 "5 5 4"

# (xi) An unknown gate or a missing argument is a usage error.
status=0
run_gate bogus || status=$?
[ "$status" = 2 ] || fail "unknown gate: exit $status, want 2"
status=0
run_gate ready node4 || status=$?
[ "$status" = 2 ] || fail "ready without URLs: exit $status, want 2"

# (xi-b) A TLS stack publishes its CA in QUICBAAS_INTEGRATION_CA_FILE: every
# HTTP probe verifies the nodes against it with --cacert.
: >"$tmp/curl-args"
status=0
QUICBAAS_INTEGRATION_CA_FILE="$tmp/ca.crt" STUB_CURL_ARGS="$tmp/curl-args" \
	run_gate ready "cluster nodes 1-3" 6 $urls || status=$?
[ "$status" = 0 ] || fail "TLS ready: exit $status, want 0; output: $(tail -n 2 "$tmp/out")"
[ -s "$tmp/curl-args" ] || fail "TLS ready: curl never ran"
while IFS= read -r args; do
	case $args in
	*"--cacert $tmp/ca.crt"*) ;;
	*) fail "TLS ready: curl ran without --cacert: $args" ;;
	esac
done <"$tmp/curl-args"

# (xi-c) unseal-services finds each service's host port, verifies the nodes with
# the CA it copies out of the first service and unseals them over the API.
ca_path=/etc/quicbaas/certs/ca.crt
passphrase=stub-seal-passphrase
passphrase_b64=$(printf '%s' "$passphrase" | base64)

# barrier_states STATE1 STATE2 STATE3 sets the barriers of test-node1..3.
barrier_states() {
	: >"$tmp/barrier/posts"
	: >"$tmp/barrier/ca"
	echo "$1" >"$tmp/barrier/31080"
	echo "$2" >"$tmp/barrier/32080"
	echo "$3" >"$tmp/barrier/33080"
}

# expect_verified LABEL: every curl call of the gate just run verified the node
# with the copied CA, none carried the passphrase or printed it, and the copy is
# gone.
expect_verified() {
	[ -s "$tmp/calls" ] || fail "$1: curl never ran"
	if grep -v -e '--cacert ' "$tmp/calls" | grep -q .; then
		fail "$1: a curl call ran without --cacert"
	fi
	if grep -q -e ' -k ' -e '--insecure' "$tmp/calls"; then
		fail "$1: a curl call turned certificate verification off"
	fi
	[ "$(cat "$tmp/barrier/ca")" = "CA $ca_path of test-node1" ] ||
		fail "$1: the nodes were verified with '$(cat "$tmp/barrier/ca")', want test-node1's CA"
	if grep -qF -e "$passphrase" -e "$passphrase_b64" "$tmp/calls" "$tmp/out"; then
		fail "$1: the passphrase is on a curl command line or in the output"
	fi
	[ -z "$(ls "$tmp/gate-tmp")" ] || fail "$1: the copied CA was left behind"
}

WAIT_STACK_SEAL_PASSPHRASE=$passphrase
export WAIT_STACK_SEAL_PASSPHRASE
nodes="test-node1 test-node2 test-node3"

# test-node1 was never initialised, test-node2 is initialised and sealed, and
# test-node3 asks for a credential: it booted, so it is left alone.
barrier_states new sealed booted
status=0
# shellcheck disable=SC2086 # nodes is a list of services.
run_gate unseal-services "$ca_path" 9 $nodes || status=$?
[ "$status" = 0 ] || fail "unseal-services: exit $status, want 0; output: $(tail -n 3 "$tmp/out")"
grep -qF 'ready after 3s' "$tmp/out" || fail "unseal-services: not ready in the round after the unseal"
grep -qF 'waiting for test-node1 test-node2 test-node3 to report the system barrier unsealed: barrier test-node1=initialize:200 test-node2=unseal:200 test-node3=unsealed(booted)' "$tmp/out" ||
	fail "unseal-services: the wait line does not name what each service did; output: $(tail -n 3 "$tmp/out")"
want=$(printf 'initialize 31080 {"secret":"%s","barrier_strategy":"passphrase"}\nunseal 32080 {"secret":"%s"}' "$passphrase_b64" "$passphrase_b64")
[ "$(cat "$tmp/barrier/posts")" = "$want" ] ||
	fail "unseal-services: wrong barrier calls: $(cut -d' ' -f1,2 "$tmp/barrier/posts" | tr '\n' ' ')"
expect_verified "unseal-services"

# A node that stays sealed is named when the time is up.
barrier_states open stuck open
# shellcheck disable=SC2086
expect_timeout "sealed node" 2 \
	"✗ Timeout after 6s waiting for test-node1 test-node2 test-node3 to report the system barrier unsealed: barrier test-node1=unsealed test-node2=unseal:403 test-node3=unsealed" \
	unseal-services "$ca_path" 6 $nodes
expect_verified "sealed node"

# expect_reasons LABEL WANT GATE [ARGS...]: the gate times out, and its wait and
# timeout lines name why each status call failed, as WANT, and print no body.
expect_reasons() {
	label=$1
	want=$2
	shift 2
	expect_timeout "$label" 1 "report $barrier_words unsealed: barrier $want" "$@"
	grep -qF "[0s] waiting for" "$tmp/out" || fail "$label: no wait line"
	[ "$(grep -cF "barrier $want" "$tmp/out")" = 2 ] ||
		fail "$label: the wait line does not name the reasons; output: $(tail -n 3 "$tmp/out")"
	if grep -qF 'stub-status-body' "$tmp/out"; then
		fail "$label: a response body was printed"
	fi
	[ ! -s "$tmp/barrier/posts" ] || fail "$label: a node without a status was initialised or unsealed"
	expect_verified "$label"
}

# A status call that fails names its reason: curl's exit code (7 refused, 60
# certificate rejected), or an HTTP status that is not 200, 401 or 403.
barrier_states exit-7 exit-60 error
barrier_words="the system barrier"
# shellcheck disable=SC2086
expect_reasons "unseal-services reasons" \
	"test-node1=no-status(curl 7) test-node2=no-status(curl 60) test-node3=status 503" \
	unseal-services "$ca_path" 3 $nodes
barrier_states exit-7 exit-60 error
barrier_words="its system barrier"
echo "CA $ca_path of test-node1" >"$tmp/stub-ca.crt"
WAIT_STACK_CA=$tmp/stub-ca.crt expect_reasons "unseal reasons" \
	"https://localhost:31080=no-status(curl 7) https://localhost:32080=no-status(curl 60) https://localhost:33080=status 503" \
	unseal "cluster nodes" 3 https://localhost:31080 https://localhost:32080 https://localhost:33080

# The CA appears only at the second try.
barrier_states open open open
status=0
# shellcheck disable=SC2086
STUB_CA_AT=3 run_gate unseal-services "$ca_path" 9 $nodes || status=$?
[ "$status" = 0 ] || fail "late CA: exit $status, want 0; output: $(tail -n 3 "$tmp/out")"
grep -qF "no CA at $ca_path in test-node1" "$tmp/out" || fail "late CA: the wait line does not name the missing CA"
grep -qF 'ready after 3s' "$tmp/out" || fail "late CA: not ready at the second try"
expect_verified "late CA"

# A CA that never appears is a timeout, and no node is called without one.
# shellcheck disable=SC2086
STUB_CA_AT=99 expect_timeout "no CA" 2 "no CA at $ca_path in test-node1" unseal-services "$ca_path" 6 $nodes
[ ! -s "$tmp/calls" ] || fail "no CA: a node was called without a CA"
[ -z "$(ls "$tmp/gate-tmp")" ] || fail "no CA: the temporary file was left behind"

# A service that publishes no port is a timeout that names it.
# shellcheck disable=SC2086
STUB_NO_PORT=test-node2 expect_timeout "no port" 2 "no host port for 8080: test-node2" unseal-services "$ca_path" 6 $nodes

# Compose calls are bounded by the time left: the CA copy takes 5s and leaves 1s
# for the port lookups and the status calls.
barrier_states open open open
# shellcheck disable=SC2086
STUB_PROBE_SECS=5 expect_timeout "slow unseal" 0 "✗ Timeout after 6s waiting for $nodes" unseal-services "$ca_path" 6 $nodes
expect_clock "slow unseal" 6 "5 1 1 1 1"

# Without the passphrase, COMPOSE or a service it is a usage error.
status=0
# shellcheck disable=SC2086
WAIT_STACK_SEAL_PASSPHRASE='' run_gate unseal-services "$ca_path" 6 $nodes || status=$?
[ "$status" = 2 ] || fail "unseal-services without a passphrase: exit $status, want 2"
grep -qF 'WAIT_STACK_SEAL_PASSPHRASE is not set' "$tmp/out" || fail "unseal-services without a passphrase: no message naming it"
status=0
COMPOSE='' bash "$script" unseal-services "$ca_path" 6 test-node1 >"$tmp/out" 2>&1 || status=$?
[ "$status" = 2 ] || fail "unseal-services without COMPOSE: exit $status, want 2"
grep -qF 'COMPOSE is not set' "$tmp/out" || fail "unseal-services without COMPOSE: no message naming it"
status=0
run_gate unseal-services "$ca_path" 6 || status=$?
[ "$status" = 2 ] || fail "unseal-services without a service: exit $status, want 2"

# (xii) Every Makefile call stops its target when the gate times out: each is
# followed by `|| exit 1` or is the condition of an `if !` that exits 1.
calls=$(grep -c 'wait_stack\.sh [a-z]' "$makefile")
[ "$calls" -ge 7 ] || fail "Makefile: $calls wait_stack.sh calls, want at least 7"
unguarded=$(grep 'wait_stack\.sh [a-z]' "$makefile" |
	grep -v -e '|| exit 1; \\$' -e 'if ! bash test/integration/wait_stack\.sh .*; then \\$' || true)
[ -z "$unguarded" ] || fail "Makefile: a wait_stack.sh call does not stop the target: $unguarded"
grep -A 2 'if ! bash test/integration/wait_stack\.sh' "$makefile" | grep -q 'exit 1' ||
	fail "Makefile: the node4 wait does not exit 1 on timeout"

echo "wait_stack_test: ok"
