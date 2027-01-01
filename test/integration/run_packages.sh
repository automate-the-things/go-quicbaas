#!/bin/sh
# run_packages.sh runs integration packages one at a time, each under its own time limit.
set -u
set -f

usage() {
	echo "usage: run_packages.sh LOG TAGS FLAGS PKG..." >&2
	echo "       run_packages.sh --filter LOG TAGS FILTER" >&2
	exit 2
}

# FILTER_DEFAULT_ROOT is the package pattern a filter without packages runs.
FILTER_DEFAULT_ROOT=${FILTER_DEFAULT_ROOT:-./test/integration/...}

# flag_takes_value reports whether go test flag $1, given without =value,
# takes the next token as its value.
flag_takes_value() {
	name=${1#-}
	name=${name#-}
	case $name in
	run | skip | count | timeout | tags | bench | benchtime | cpu | parallel | p | \
		shuffle | list | fuzz | fuzztime | fuzzminimizetime | vet | exec | o | \
		outputdir | coverprofile | covermode | coverpkg | cpuprofile | memprofile | \
		memprofilerate | blockprofile | blockprofilerate | mutexprofile | \
		mutexprofilefraction | trace | mod | modfile | ldflags | gcflags | asmflags | \
		toolexec | overlay | pkgdir | C)
		return 0
		;;
	esac
	return 1
}

# flags_have_run reports whether the go test flags $1 hold a -run.
flags_have_run() {
	# shellcheck disable=SC2086 # the flags are split into tokens on spaces.
	for token in $1; do
		case $token in
		-run | -run=* | --run | --run=* | -test.run | -test.run=*) return 0 ;;
		esac
	done
	return 1
}

# here is this script's directory: shard_packages.sh sits next to it.
here=$(dirname "$0")

if [ "${1:-}" = --filter ]; then
	[ $# -eq 4 ] || usage
	log=$2
	tags=$3
	flags=
	pkgs=
	value_next=0
	# shellcheck disable=SC2086 # FILTER is split into tokens on spaces.
	for token in $4; do
		if [ $value_next = 1 ]; then
			flags="$flags $token"
			value_next=0
			continue
		fi
		case $token in
		-*=*) flags="$flags $token" ;;
		-*)
			flags="$flags $token"
			if flag_takes_value "$token"; then
				value_next=1
			fi
			;;
		*) pkgs="$pkgs $token" ;;
		esac
	done
	# shellcheck disable=SC2086 # each package is its own argument.
	set -- ${pkgs:-$FILTER_DEFAULT_ROOT}
else
	[ $# -ge 4 ] || usage
	log=$1
	tags=$2
	flags=$3
	shift 3
fi

PACKAGE_TIMEOUT=${PACKAGE_TIMEOUT:-10m}
PACKAGE_KILL_TIMEOUT=${PACKAGE_KILL_TIMEOUT:-11m}
# IAM_PACKAGE_TIMEOUT is the iam package's own limit; packages without their own limit
# below keep PACKAGE_TIMEOUT. The iam package spends its time creating and deleting
# tenants: run 45348624843 measured about 19.5 s per tenant lifecycle (create
# plus delete) and timed the package out at 10m. After the shared-tenant
# fixture (test/integration/iam/shared_tenant_test.go) about 95 lifecycles
# remain (87 fresh tenants plus 8 shared ones), so
#   ceil(1.5 x ((95 x 19.5 s) + 60 s)) = ceil(1.5 x 1912.5 s) = 2869 s (~48m),
# which is capped at 30m. The kill limit stays one minute above it.
IAM_PACKAGE_TIMEOUT=${IAM_PACKAGE_TIMEOUT:-30m}
IAM_PACKAGE_KILL_TIMEOUT=${IAM_PACKAGE_KILL_TIMEOUT:-31m}
# CLI_PACKAGE_TIMEOUT is the cli package's own limit. Its length is legitimate,
# not a hang: run 45364801188 ran 64 of its 615 top-level tests in 523 s
# (TestAgentAccount* 296 s, the barrier per-test daemons 171 s) before the 10m
# limit. The 551 tests still to run all use the shared docker cluster (only
# barrier_test.go spawns per-test daemons), at about 2 s each:
#   523 s + 15 s (TestBarrierAuthPosture_DefaultDeny) + 551 x 2 s = 1640 s,
#   ceil(1.5 x 1640 s) = 2460 s (41m). A loaded runner used all of a 30m cap
#   (TestAgentAccount* 87-164 s each), so the package took the measured 41m.
#   The 41m limit then fired on a CI runner with the package still passing
#   (about 2000 tests passed, one still running), so the limit is raised to
#   60m to give the package headroom on a CI runner.
# The kill limit stays one minute above it.
CLI_PACKAGE_TIMEOUT=${CLI_PACKAGE_TIMEOUT:-60m}
CLI_PACKAGE_KILL_TIMEOUT=${CLI_PACKAGE_KILL_TIMEOUT:-61m}
# CLI_TEST_LIMIT_SECONDS bounds each top-level test of the cli package, apart
# from the package limit above: without it a test that blocks costs the whole
# hour and is named only in Go's timeout panic. The slowest cli top-level test
# in recent runs took 186 s (TestAgentErrors, on a runner where each tenant
# setup took 12 s), so 480 s (8m) is about 2.5 times that. The watchdog polls
# the log every TEST_WATCH_POLL_SECONDS, so a hung test is stopped within
# 480 s + 15 s. Other packages have no per-test limit (0 means off).
CLI_TEST_LIMIT_SECONDS=${CLI_TEST_LIMIT_SECONDS:-480}
TEST_WATCH_POLL_SECONDS=${TEST_WATCH_POLL_SECONDS:-15}
# CLUSTER_PACKAGE_TIMEOUT is the cluster package's own limit. Its length is
# legitimate, not a hang: on main e2a3ed26 the 34 top-level tests before
# TestDataPersistence passed in 588 s (TestClusterConsistency 202 s,
# TestClusterManagement_Rebalancing 155-182 s, TestClusterShardOperations
# 82-102 s) before the 10m limit. The unrun leader-election, multiprotocol
# and four rebalancing tests add about 930 s:
#   ceil(1.5 x (590 s + 930 s)) = 2280 s (38m), capped at 30m like iam.
# The kill limit stays one minute above it.
CLUSTER_PACKAGE_TIMEOUT=${CLUSTER_PACKAGE_TIMEOUT:-30m}
CLUSTER_PACKAGE_KILL_TIMEOUT=${CLUSTER_PACKAGE_KILL_TIMEOUT:-31m}
# NODE_PACKAGE_TIMEOUT is the node-package package's own limit. Its length is
# legitimate, not a hang: in run 53131305023 every test before the 10m limit
# passed (ImageFirstStart 140 s, ImageRestartKeepsState 85 s,
# ImageAnswersTheProbeWhileSealed 70 s, ModuleDocker 158 s), and
# ModuleCreatesNothingInPlatform was 102 s in, still building its image.
# 30m is the limit of the package's own make target,
# integration-test-node-package. The kill limit stays one minute above it.
NODE_PACKAGE_TIMEOUT=${NODE_PACKAGE_TIMEOUT:-30m}
NODE_PACKAGE_KILL_TIMEOUT=${NODE_PACKAGE_KILL_TIMEOUT:-31m}
# HEALTH_PROBE_TIMEOUT bounds the cluster probe after a failed package: a node
# that accepts connections but never answers would otherwise hang the runner.
HEALTH_PROBE_TIMEOUT=${HEALTH_PROBE_TIMEOUT:-120s}

summary=$(mktemp)
status_file=$(mktemp)
trap 'rm -f "$summary" "$status_file"' EXIT

overall=0

# Build every package's test binary once, before the timed loop and without a
# timer: each shard job starts with a cold build cache, and the loop's kill
# timer would otherwise charge the whole compile and link of the first
# package (run 46280816173 killed api/grpc at 660 s before its first test).
# -exec /bin/true runs /bin/true in place of each test binary, so no TestMain
# runs and nothing touches the cluster. A failed pre-build fails the run; the
# loop still runs and reports each package's own compile error.
BUILD_PARALLEL=${BUILD_PARALLEL:-2}
build_start=$(date +%s)
# shellcheck disable=SC2086 # FLAGS is split into separate go test flags.
{
	go test -p "$BUILD_PARALLEL" -tags "$tags" $flags -exec /bin/true "$@"
	echo $? >"$status_file"
} 2>&1 | tee -a "$log"
read -r build_rc <"$status_file"
build_seconds=$(($(date +%s) - build_start))
if [ "$build_rc" = 0 ]; then
	echo "prebuilt $# test binaries in ${build_seconds}s" | tee -a "$log"
else
	echo "prebuild of $# test binaries failed (exit $build_rc) after ${build_seconds}s" | tee -a "$log"
	overall=1
fi
# QUICBAAS_PREBUILD_ONLY=1: the Makefile's background pre-build fills the
# shared build cache while the cluster starts and runs no package (#3002).
if [ "${QUICBAAS_PREBUILD_ONLY:-}" = 1 ]; then exit "$build_rc"; fi

# watch_tests PID PKG OFFSET LIMIT stops package PKG's run, PID, when one of
# its top-level tests has run LIMIT seconds or more. It reads the package's
# go test -v output from byte OFFSET of the log: the current test is the last
# column-0 "=== RUN   TestName" line (a subtest name has a "/"), and nothing
# runs once that test has its column-0 "--- PASS|FAIL|SKIP: TestName (" line.
# The time counts from the poll that first saw the test. On the limit it
# names the test and sends SIGQUIT to PID, the timeout process: GNU timeout
# forwards it to the command and its process group, so the test binary prints
# every goroutine's stack (the hung test's among them) and exits, and go test
# reports the package FAIL. If PID is still alive 30 s later it gets SIGTERM.
# Every sleep writes to /dev/null, so a killed watcher's sleep never holds
# the tee pipe open.
watch_tests() {
	w_pid=$1
	w_pkg=$2
	w_offset=$3
	w_limit=$4
	w_name=
	w_since=0
	while kill -0 "$w_pid" 2>/dev/null; do
		sleep "$TEST_WATCH_POLL_SECONDS" >/dev/null 2>&1
		w_cur=$(tail -c +$((w_offset + 1)) "$log" 2>/dev/null |
			sed -n 's/^=== RUN   \(Test[A-Za-z0-9_]*\)$/\1/p' | tail -n 1)
		if [ -n "$w_cur" ] && tail -c +$((w_offset + 1)) "$log" 2>/dev/null |
			grep -Eq "^--- (PASS|FAIL|SKIP): $w_cur \("; then
			w_cur=
		fi
		if [ "$w_cur" != "$w_name" ]; then
			w_name=$w_cur
			w_since=$(date +%s)
			continue
		fi
		[ -n "$w_name" ] || continue
		w_ran=$(($(date +%s) - w_since))
		if [ "$w_ran" -ge "$w_limit" ]; then
			echo "run_packages: test $w_name in $w_pkg has run ${w_ran}s, past the per-test limit of ${w_limit}s; sending SIGQUIT for a goroutine dump"
			kill -QUIT "$w_pid" 2>/dev/null
			sleep 30 >/dev/null 2>&1
			if kill -0 "$w_pid" 2>/dev/null; then
				kill -TERM "$w_pid" 2>/dev/null
			fi
			return 0
		fi
	done
	return 0
}

remaining=$#
for pkg in "$@"; do
	remaining=$((remaining - 1))
	start=$(date +%s)
	pkg_timeout=$PACKAGE_TIMEOUT
	pkg_kill_timeout=$PACKAGE_KILL_TIMEOUT
	pkg_test_limit=0
	pkg_flags=$flags
	pkg_error=
	case "$pkg" in
	*/integration/iam | */integration/iam/ | */integration/iam/...)
		pkg_timeout=$IAM_PACKAGE_TIMEOUT
		pkg_kill_timeout=$IAM_PACKAGE_KILL_TIMEOUT
		;;
	*/integration/cli | */integration/cli/ | */integration/cli/...)
		pkg_timeout=$CLI_PACKAGE_TIMEOUT
		pkg_kill_timeout=$CLI_PACKAGE_KILL_TIMEOUT
		pkg_test_limit=$CLI_TEST_LIMIT_SECONDS
		;;
	*/integration/cluster | */integration/cluster/ | */integration/cluster/...)
		pkg_timeout=$CLUSTER_PACKAGE_TIMEOUT
		pkg_kill_timeout=$CLUSTER_PACKAGE_KILL_TIMEOUT
		;;
	*/integration/node-package | */integration/node-package/ | */integration/node-package/...)
		pkg_timeout=$NODE_PACKAGE_TIMEOUT
		pkg_kill_timeout=$NODE_PACKAGE_KILL_TIMEOUT
		;;
	esac
	# A file-split shard (cli-N, iam-N, secrets-N) runs only the Test funcs
	# of its own files in the package it splits, unless FLAGS already holds
	# a -run (filter mode, Phase 2b).
	split=
	case "${QUICBAAS_TEST_SHARD:-}" in
	cli-*) split=cli ;;
	iam-*) split=iam ;;
	secrets-*) split=secrets ;;
	esac
	if [ -n "$split" ] && ! flags_have_run "$flags"; then
		case "$pkg" in
		*/integration/"$split" | */integration/"$split"/ | */integration/"$split"/...)
			if shard_run=$(sh "$here/shard_packages.sh" --run "$QUICBAAS_TEST_SHARD") &&
				[ -n "$shard_run" ]; then
				pkg_flags="$flags -run $shard_run"
			else
				pkg_error="shard_packages.sh --run $QUICBAAS_TEST_SHARD printed no -run pattern"
			fi
			;;
		esac
	fi
	offset=0
	if [ "$pkg_test_limit" -gt 0 ] && [ -f "$log" ]; then
		offset=$(wc -c <"$log" | tr -d ' ')
	fi
	if [ -n "$pkg_error" ]; then
		# Never run the whole cli package in place of a shard's tests.
		echo "run_packages: $pkg_error; $pkg not run" | tee -a "$log"
		echo 1 >"$status_file"
	else
		# shellcheck disable=SC2086 # FLAGS is split into separate go test flags.
		{
			if [ "$pkg_test_limit" -gt 0 ]; then
				# The watched package runs in the background so watch_tests can
				# signal its timeout process. (The shell test's stub timeout
				# execs, so there the pid is the stubbed command itself.)
				timeout --kill-after=30s "$pkg_kill_timeout" \
					go test -v -p 1 -tags "$tags" -timeout "$pkg_timeout" $pkg_flags "$pkg" &
				pid=$!
				watch_tests "$pid" "$pkg" "$offset" "$pkg_test_limit" &
				watcher=$!
				wait "$pid"
				echo $? >"$status_file"
				kill "$watcher" 2>/dev/null || true
				wait "$watcher" 2>/dev/null || true
			else
				timeout --kill-after=30s "$pkg_kill_timeout" \
					go test -v -p 1 -tags "$tags" -timeout "$pkg_timeout" $pkg_flags "$pkg"
				echo $? >"$status_file"
			fi
		} 2>&1 | tee -a "$log"
	fi
	read -r rc <"$status_file"
	seconds=$(($(date +%s) - start))

	case $rc in
	0) result=pass ;;
	124 | 137) result=timeout ;;
	*) result=fail ;;
	esac
	echo "package $pkg: ${seconds}s $result" | tee -a "$log"
	printf '%-70s %6s %s\n' "$pkg" "$seconds" "$result" >>"$summary"

	if [ "$result" != pass ]; then
		overall=1
		if [ $remaining -gt 0 ] && ! QUICBAAS_STABILIZE_SECONDS=0 \
			timeout --kill-after=10s "$HEALTH_PROBE_TIMEOUT" health_check.sh >>"$log" 2>&1; then
			echo "infrastructure failure after $pkg; $remaining packages not run" | tee -a "$log"
			break
		fi
	fi
done

{
	echo ""
	echo "Package durations:"
	printf '%-70s %6s %s\n' "package" "seconds" "result"
	cat "$summary"
} | tee -a "$log"

exit $overall
