#!/bin/sh
# run_packages_test.sh runs run_packages.sh against stub go, timeout and
# health_check.sh binaries placed first on PATH: every package gets a summary
# line, a failed package with a healthy cluster lets the rest run, a failed
# package with a dead cluster stops the suite, exit 124 reads as timeout,
# --filter splits go test flags from packages, and a probe that never answers
# is cut off at HEALTH_PROBE_TIMEOUT, the iam, cli, cluster and node-package
# packages get their own go test -timeout, and no package's go test is given -failfast.
# The untimed pre-build runs once, before the first package, over every
# package with -exec /bin/true; it logs the binaries it built, and when it
# fails the run exits 1 but every package still runs. With
# QUICBAAS_PREBUILD_ONLY=1 only the pre-build runs, and its exit is the run's.
# A cli top-level test that runs past CLI_TEST_LIMIT_SECONDS is named and
# stopped with SIGQUIT (a fail), a finished test is not, and other packages
# get no per-test watchdog. A cli-N QUICBAAS_TEST_SHARD runs the cli package
# with shard_packages.sh --run's pattern unless FLAGS holds a -run, and a
# failing --run fails the package without running it.
#
# Run by `make check-workspace-script`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script=$here/run_packages.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "run_packages_test: $*" >&2
	exit 1
}

mkdir "$tmp/bin"

# The stub timeout records its whole command line in $STUB_RAN.timeout, then
# drops its own options and duration and runs the command.
cat >"$tmp/bin/timeout" <<'EOF'
#!/bin/sh
echo "$*" >>"$STUB_RAN.timeout"
while [ $# -gt 0 ]; do
	case $1 in
	--*) shift ;;
	*) shift; break ;;
	esac
done
exec "$@"
EOF

# The stub go records the package it ran (its last argument) and its whole
# command line, and exits with the code STUB_GO_EXIT_<name> names for it, 0 by
# default. The untimed pre-build (a go test with -exec /bin/true) is not a
# package run: it records, in $STUB_RAN.prebuild, how many packages had run
# before it and its command line, and exits with STUB_GO_PREBUILD_EXIT, 0 by
# default. When STUB_GO_HANG_<name> is set it prints a top-level === RUN line
# (and, for =done, its --- PASS line), then sleeps STUB_GO_HANG_SECONDS (30).
cat >"$tmp/bin/go" <<'EOF'
#!/bin/sh
prev=
for arg in "$@"; do
	if [ "$prev" = -exec ] && [ "$arg" = /bin/true ]; then
		echo "$(wc -l <"$STUB_RAN" | tr -d ' ') $*" >>"$STUB_RAN.prebuild"
		exit "${STUB_GO_PREBUILD_EXIT:-0}"
	fi
	prev=$arg
done
for arg in "$@"; do
	pkg=$arg
done
echo "$pkg" >>"$STUB_RAN"
echo "$*" >>"$STUB_RAN.args"
hang=
case ${pkg##*/} in
*[!A-Za-z0-9_]*) ;;
*) eval "hang=\${STUB_GO_HANG_${pkg##*/}:-}" ;;
esac
if [ -n "$hang" ]; then
	echo "=== RUN   TestHang"
	if [ "$hang" = done ]; then
		echo "--- PASS: TestHang (0.00s)"
	fi
	# A non-interactive shell starts a background command with SIGQUIT
	# ignored, and run_packages.sh starts a watched package in the
	# background. Real GNU timeout installs its own SIGQUIT handler; the
	# stub timeout execs, so the sleep restores the default action itself.
	ulimit -c 0
	exec env --default-signal=QUIT sleep "${STUB_GO_HANG_SECONDS:-30}"
fi
echo "ok $pkg"
name=${pkg##*/}
case $name in
*[!A-Za-z0-9_]*) code=0 ;;
*) eval "code=\${STUB_GO_EXIT_$name:-0}" ;;
esac
exit "$code"
EOF

# The stub probe passes unless STUB_PROBE_FAIL=1.
printf '#!/bin/sh\n[ "${STUB_PROBE_FAIL:-}" != 1 ]\n' >"$tmp/bin/health_check.sh"
chmod +x "$tmp/bin/timeout" "$tmp/bin/go" "$tmp/bin/health_check.sh"

# run_suite runs run_packages.sh over packages a b c d, storing its output in
# $tmp/out and the packages go ran in $tmp/ran; it returns the exit status.
run_suite() {
	rm -f "$tmp/ran" "$tmp/ran.prebuild" "$tmp/log"
	: >"$tmp/ran"
	PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" \
		sh "$script" "$tmp/log" "integration" "-run TestX$" \
		example/a example/b example/c example/d >"$tmp/out" 2>&1
}

ran() {
	tr '\n' ' ' <"$tmp/ran"
}

# (i) All packages pass: exit 0 and one summary line each.
run_suite || fail "all pass: exit $?, want 0"
for p in a b c d; do
	grep -q "^package example/$p: [0-9]*s pass$" "$tmp/out" || fail "all pass: no summary line for example/$p"
done
grep -q '^Package durations:$' "$tmp/out" || fail "all pass: no duration table"
grep -q '^package example/a' "$tmp/log" || fail "all pass: the summary is not in the log"

# (ia) The untimed pre-build runs once, before the first package, over every
# package with -exec /bin/true.
[ "$(wc -l <"$tmp/ran.prebuild" | tr -d ' ')" = 1 ] ||
	fail "pre-build: ran '$(cat "$tmp/ran.prebuild")', want one call"
grep -q -- '^0 .*-exec /bin/true example/a example/b example/c example/d$' "$tmp/ran.prebuild" ||
	fail "pre-build: ran '$(cat "$tmp/ran.prebuild")', want before example/a, over every package"

# (ib) A passing pre-build logs how many binaries it built.
grep -q '^prebuilt 4 test binaries in [0-9]*s$' "$tmp/out" || fail "pre-build: no prebuilt line"

# (ic) A failed pre-build fails the run, but every package still runs.
status=0
STUB_GO_PREBUILD_EXIT=1 run_suite || status=$?
[ "$status" = 1 ] || fail "pre-build fails: exit $status, want 1"
[ "$(ran)" = "example/a example/b example/c example/d " ] || fail "pre-build fails: ran '$(ran)'"
grep -q '^prebuild of 4 test binaries failed' "$tmp/out" || fail "pre-build fails: no failure line"

# (ii) b fails, the probe passes: c and d still run, exit 1.
status=0
STUB_GO_EXIT_b=1 run_suite || status=$?
[ "$status" = 1 ] || fail "b fails, cluster up: exit $status, want 1"
[ "$(ran)" = "example/a example/b example/c example/d " ] || fail "b fails, cluster up: ran '$(ran)'"
grep -q '^package example/b: [0-9]*s fail$' "$tmp/out" || fail "b fails, cluster up: b not reported as fail"

# (iii) b fails and the probe fails: c and d do not run, exit 1.
status=0
STUB_GO_EXIT_b=1 STUB_PROBE_FAIL=1 run_suite || status=$?
[ "$status" = 1 ] || fail "b fails, cluster down: exit $status, want 1"
[ "$(ran)" = "example/a example/b " ] || fail "b fails, cluster down: ran '$(ran)'"
grep -q '^infrastructure failure after example/b; 2 packages not run$' "$tmp/out" ||
	fail "b fails, cluster down: the stop line does not name the count"

# (iv) Exit 124 from timeout is reported as timeout.
status=0
STUB_GO_EXIT_c=124 run_suite || status=$?
[ "$status" = 1 ] || fail "c times out: exit $status, want 1"
grep -q '^package example/c: [0-9]*s timeout$' "$tmp/out" || fail "c times out: c not reported as timeout"

# run_filter runs run_packages.sh --filter with filter $1, storing the go
# command lines in $tmp/ran.args; it returns the exit status.
run_filter() {
	rm -f "$tmp/ran" "$tmp/ran.args" "$tmp/ran.timeout" "$tmp/ran.prebuild" "$tmp/log"
	: >"$tmp/ran"
	: >"$tmp/ran.args"
	: >"$tmp/ran.timeout"
	PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" \
		sh "$script" --filter "$tmp/log" "integration" "$1" >"$tmp/out" 2>&1
}

calls() {
	wc -l <"$tmp/ran.args" | tr -d ' '
}

# (v) A value flag takes the next token: one go test, -run TestX on ./a/....
run_filter "-run TestX ./a/..." || fail "filter -run TestX ./a/...: exit $?, want 0"
[ "$(calls)" = 1 ] || fail "filter -run TestX ./a/...: $(calls) go test calls, want 1"
grep -q -- ' -run TestX \./a/\.\.\.$' "$tmp/ran.args" ||
	fail "filter -run TestX ./a/...: ran '$(cat "$tmp/ran.args")'"

# (vi) -flag=value is one token; each package's go test carries the flag.
run_filter "-run=TestX ./a/... ./b/..." || fail "filter -run=TestX two packages: exit $?, want 0"
[ "$(calls)" = 2 ] || fail "filter -run=TestX two packages: $(calls) go test calls, want 2"
grep -q -- ' -run=TestX \./a/\.\.\.$' "$tmp/ran.args" || fail "filter -run=TestX: ./a/... ran without the flag"
grep -q -- ' -run=TestX \./b/\.\.\.$' "$tmp/ran.args" || fail "filter -run=TestX: ./b/... ran without the flag"

# (vii) A packages-only filter runs each package with no extra flags.
run_filter "./test/integration/iam/..." || fail "filter packages only: exit $?, want 0"
[ "$(ran)" = "./test/integration/iam/... " ] || fail "filter packages only: ran '$(ran)'"
if grep -q -- '-run' "$tmp/ran.args"; then
	fail "filter packages only: a -run flag was passed"
fi

# (viii) A flags-only filter runs on the default root.
run_filter "-run TestX -count 1 -v" || fail "filter flags only: exit $?, want 0"
grep -q -- ' -run TestX -count 1 -v \./test/integration/\.\.\.$' "$tmp/ran.args" ||
	fail "filter flags only: ran '$(cat "$tmp/ran.args")'"

# (ix) A probe that never answers is cut off at HEALTH_PROBE_TIMEOUT and read
# as an infrastructure failure. The probe blocks opening a fifo nobody writes;
# the real timeout runs here, so only go and the probe are stubbed.
mkdir "$tmp/probe-bin"
cp "$tmp/bin/go" "$tmp/probe-bin/go"
mkfifo "$tmp/fifo"
printf '#!/bin/sh\nread -r line <"%s"\n' "$tmp/fifo" >"$tmp/probe-bin/health_check.sh"
chmod +x "$tmp/probe-bin/health_check.sh"
: >"$tmp/ran"
status=0
PATH="$tmp/probe-bin:$PATH" STUB_RAN="$tmp/ran" STUB_GO_EXIT_a=1 HEALTH_PROBE_TIMEOUT=1s \
	sh "$script" "$tmp/log" "integration" "" example/a example/b >"$tmp/out" 2>&1 || status=$?
[ "$status" = 1 ] || fail "probe hangs: exit $status, want 1"
[ "$(ran)" = "example/a " ] || fail "probe hangs: ran '$(ran)'"
grep -q '^infrastructure failure after example/a; 1 packages not run$' "$tmp/out" ||
	fail "probe hangs: no infrastructure failure line"

# (x) The iam package runs with its own limit, IAM_PACKAGE_TIMEOUT (30m).
run_filter "./test/integration/iam" || fail "iam limit: exit $?, want 0"
grep -q -- ' -timeout 30m .*\./test/integration/iam$' "$tmp/ran.args" ||
	fail "iam limit: ran '$(cat "$tmp/ran.args")', want -timeout 30m"

# (xi) The cli package runs with its own limit, CLI_PACKAGE_TIMEOUT (60m).
run_filter "./test/integration/cli" || fail "cli limit: exit $?, want 0"
grep -q -- ' -timeout 60m .*\./test/integration/cli$' "$tmp/ran.args" ||
	fail "cli limit: ran '$(cat "$tmp/ran.args")', want -timeout 60m"

# (xii) The cluster package runs with its own limit, CLUSTER_PACKAGE_TIMEOUT (30m).
run_filter "./test/integration/cluster" || fail "cluster limit: exit $?, want 0"
grep -q -- ' -timeout 30m .*\./test/integration/cluster$' "$tmp/ran.args" ||
	fail "cluster limit: ran '$(cat "$tmp/ran.args")', want -timeout 30m"
grep -q -- '^--kill-after=30s 31m go test .*\./test/integration/cluster$' "$tmp/ran.timeout" ||
	fail "cluster limit: timeout ran '$(cat "$tmp/ran.timeout")', want 31m"

# (xii-b) The node-package package runs with its own limit,
# NODE_PACKAGE_TIMEOUT (30m).
run_filter "./test/integration/node-package" || fail "node-package limit: exit $?, want 0"
grep -q -- ' -timeout 30m .*\./test/integration/node-package$' "$tmp/ran.args" ||
	fail "node-package limit: ran '$(cat "$tmp/ran.args")', want -timeout 30m"
grep -q -- '^--kill-after=30s 31m go test .*\./test/integration/node-package$' "$tmp/ran.timeout" ||
	fail "node-package limit: timeout ran '$(cat "$tmp/ran.timeout")', want 31m"

# (xiii) Every other package keeps PACKAGE_TIMEOUT (10m).
run_filter "./test/integration/login" || fail "other limit: exit $?, want 0"
grep -q -- ' -timeout 10m .*\./test/integration/login$' "$tmp/ran.args" ||
	fail "other limit: ran '$(cat "$tmp/ran.args")', want -timeout 10m"
grep -q -- '^--kill-after=30s 11m go test .*\./test/integration/login$' "$tmp/ran.timeout" ||
	fail "other limit: timeout ran '$(cat "$tmp/ran.timeout")', want 11m"

# (xiv) No package's go test is given -failfast: a package runs every test, so
# one run reports every failing test in it.
run_filter "./test/integration/iam ./test/integration/cli" || fail "no failfast: filter exit $?, want 0"
if grep -q -- '-failfast' "$tmp/ran.args"; then
	fail "no failfast: go test ran with -failfast: '$(cat "$tmp/ran.args")'"
fi
[ "$(calls)" = 2 ] || fail "no failfast: $(calls) go test calls, want 2"

# (xv) A cli top-level test that runs past its per-test limit is named and
# stopped long before its 30 s sleep ends, and the package reads as fail.
status=0
t0=$(date +%s)
STUB_GO_HANG_cli=1 CLI_TEST_LIMIT_SECONDS=2 TEST_WATCH_POLL_SECONDS=1 \
	run_filter "./test/integration/cli" || status=$?
took=$(($(date +%s) - t0))
[ "$status" = 1 ] || fail "cli hang: exit $status, want 1"
[ "$took" -lt 20 ] || fail "cli hang: took ${took}s, want under 20s"
grep -q '^run_packages: test TestHang in \./test/integration/cli has run [0-9]*s, past the per-test limit of 2s; sending SIGQUIT for a goroutine dump$' "$tmp/out" ||
	fail "cli hang: no watchdog line naming TestHang: '$(cat "$tmp/out")'"
grep -q '^package \./test/integration/cli: [0-9]*s fail$' "$tmp/out" || fail "cli hang: cli not reported as fail"

# (xvi) A finished cli test followed by silence is not stopped.
STUB_GO_HANG_cli=done STUB_GO_HANG_SECONDS=4 CLI_TEST_LIMIT_SECONDS=2 TEST_WATCH_POLL_SECONDS=1 \
	run_filter "./test/integration/cli" || fail "cli finished test: exit $?, want 0"
if grep -q '^run_packages: test ' "$tmp/out"; then
	fail "cli finished test: the watchdog fired: '$(cat "$tmp/out")'"
fi
grep -q '^package \./test/integration/cli: [0-9]*s pass$' "$tmp/out" || fail "cli finished test: cli not reported as pass"

# (xvii) Other packages get no per-test watchdog.
STUB_GO_HANG_login=done STUB_GO_HANG_SECONDS=4 CLI_TEST_LIMIT_SECONDS=2 TEST_WATCH_POLL_SECONDS=1 \
	run_filter "./test/integration/login" || fail "login no watchdog: exit $?, want 0"
if grep -q '^run_packages: test ' "$tmp/out"; then
	fail "login no watchdog: the watchdog fired: '$(cat "$tmp/out")'"
fi

# run_shard SHARD FLAGS [PKG] runs run_packages.sh (the script
# $script_under_test, default $script) over package PKG (default
# example/integration/cli) with QUICBAAS_TEST_SHARD=SHARD (unset when SHARD is
# -), storing the go command lines in $tmp/ran.args.
run_shard() {
	rm -f "$tmp/ran" "$tmp/ran.args" "$tmp/ran.timeout" "$tmp/ran.prebuild" "$tmp/log"
	: >"$tmp/ran"
	: >"$tmp/ran.args"
	if [ "$1" = - ]; then
		PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" env -u QUICBAAS_TEST_SHARD \
			sh "${script_under_test:-$script}" "$tmp/log" integration "$2" "${3:-example/integration/cli}" >"$tmp/out" 2>&1
	else
		PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" QUICBAAS_TEST_SHARD="$1" \
			sh "${script_under_test:-$script}" "$tmp/log" integration "$2" "${3:-example/integration/cli}" >"$tmp/out" 2>&1
	fi
}

# (xviii) A cli-N shard runs the cli package with that shard's -run, built by
# shard_packages.sh next to run_packages.sh.
run_shard cli-2 "" || fail "cli-2 shard: exit $?, want 0"
grep -qF -- ' -run ^(Test' "$tmp/ran.args" || fail "cli-2 shard: ran '$(cat "$tmp/ran.args")', want -run ^(Test"
want_run=$(sh "$here/shard_packages.sh" --run cli-2)
grep -qF -- " -run $want_run example/integration/cli" "$tmp/ran.args" ||
	fail "cli-2 shard: go test did not carry shard_packages.sh --run cli-2"

# (xviii-b) An iam-N or secrets-N shard runs its package with that shard's
# -run, like cli-N; a shard of another package's split adds no -run.
for s in iam-1 iam-2 secrets-1 secrets-2; do
	pkg=example/integration/${s%-*}
	run_shard "$s" "" "$pkg" || fail "$s shard: exit $?, want 0"
	want_run=$(sh "$here/shard_packages.sh" --run "$s")
	grep -qF -- " -run $want_run $pkg" "$tmp/ran.args" ||
		fail "$s shard: ran '$(cat "$tmp/ran.args")', want shard_packages.sh --run $s"
done
run_shard cli-2 "" example/integration/iam || fail "cli-2 over iam: exit $?, want 0"
if grep -qF -- '-run' "$tmp/ran.args"; then
	fail "cli-2 over iam: a -run flag was passed: '$(cat "$tmp/ran.args")'"
fi
run_shard iam-1 "" || fail "iam-1 over cli: exit $?, want 0"
if grep -qF -- '-run' "$tmp/ran.args"; then
	fail "iam-1 over cli: a -run flag was passed: '$(cat "$tmp/ran.args")'"
fi

# (xix) Shard rest1-2, and no shard, run the cli package with no -run.
for s in rest1-2 -; do
	run_shard "$s" "" || fail "shard '$s': exit $?, want 0"
	if grep -qF -- '-run' "$tmp/ran.args"; then
		fail "shard '$s': a -run flag was passed: '$(cat "$tmp/ran.args")'"
	fi
done

# (xx) FLAGS that hold a -run keep it, and only it.
run_shard cli-2 "-run TestX" || fail "cli-2 with -run TestX: exit $?, want 0"
[ "$(grep -oF -- '-run' "$tmp/ran.args" | wc -l | tr -d ' ')" = 1 ] ||
	fail "cli-2 with -run TestX: ran '$(cat "$tmp/ran.args")', want one -run"
grep -qF -- ' -run TestX example/integration/cli' "$tmp/ran.args" ||
	fail "cli-2 with -run TestX: ran '$(cat "$tmp/ran.args")', want -run TestX"

# (xxi) When shard_packages.sh --run fails (here a cli/ dir missing the
# shard's files), the package fails and the whole cli package is never run.
mkdir "$tmp/fx" "$tmp/fx/cli"
cp "$script" "$here/shard_packages.sh" "$tmp/fx/"
status=0
script_under_test=$tmp/fx/run_packages.sh run_shard cli-2 "" || status=$?
[ "$status" = 1 ] || fail "cli-2 without its files: exit $status, want 1"
[ "$(ran)" = "" ] || fail "cli-2 without its files: go test ran '$(ran)'"
grep -q '^package example/integration/cli: [0-9]*s fail$' "$tmp/out" ||
	fail "cli-2 without its files: cli not reported as fail: '$(cat "$tmp/out")'"

# (xxii) QUICBAAS_PREBUILD_ONLY=1 runs the pre-build only: no package runs and
# the exit status is the pre-build's.
for want in 0 3; do
	rm -f "$tmp/ran.prebuild"
	: >"$tmp/ran"
	status=0
	PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" STUB_GO_PREBUILD_EXIT=$want QUICBAAS_PREBUILD_ONLY=1 \
		sh "$script" "$tmp/log" "integration" "" example/a example/b >"$tmp/out" 2>&1 || status=$?
	[ "$status" = "$want" ] || fail "prebuild only: exit $status, want $want"
	[ -s "$tmp/ran.prebuild" ] || fail "prebuild only (exit $want): no pre-build ran"
	[ ! -s "$tmp/ran" ] || fail "prebuild only (exit $want): ran '$(ran)'"
done
# Too few arguments are refused, in both modes.
if sh "$script" --filter "$tmp/log" integration 2>/dev/null; then
	fail "a --filter call without a filter was accepted"
fi
if sh "$script" "$tmp/log" integration "" 2>/dev/null; then
	fail "a call without packages was accepted"
fi

echo "run_packages_test: ok"
