#!/bin/sh
# run_packages_test.sh runs run_packages.sh against stub go, timeout and
# health_check.sh binaries placed first on PATH: every package gets a summary
# line, a failed package with a healthy cluster lets the rest run, a failed
# package with a dead cluster stops the suite, exit 124 reads as timeout,
# --filter splits go test flags from packages, and a probe that never answers
# is cut off at HEALTH_PROBE_TIMEOUT, the iam, cli and cluster packages get
# their own go test -timeout, and no package's go test is given -failfast.
# The untimed pre-build runs once, before the first package, over every
# package with -exec save_test_binary.sh; it logs the binaries it built, and
# when it fails the run exits 1 but every package still runs. The timed loop
# runs the kept binaries, in their packages' directories and with go test's
# arguments, and is not charged for the link; a package without a kept binary
# passes only when it has no test files. With QUICBAAS_PREBUILD_ONLY=1 only
# the pre-build runs, with -exec /bin/true, and its exit is the run's.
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

# The stub test binary's body: every stub test binary, and the stub go's own
# go test, runs it with the package in STUB_PKG and the binary's arguments. It
# records the package in $STUB_RAN, its command line and package in
# $STUB_RAN.args, each argument on its own line in $STUB_RAN.argv and its
# working directory in $STUB_RAN.dirs, and exits with the code
# STUB_GO_EXIT_<name> names for the package, 0 by default. When
# STUB_GO_HANG_<name> is set it prints a top-level === RUN line (and, for
# =done, its --- PASS line), then sleeps STUB_GO_HANG_SECONDS (30).
cat >"$tmp/bin/stub-test" <<'EOF'
#!/bin/sh
pkg=$STUB_PKG
echo "$pkg" >>"$STUB_RAN"
echo "$* $pkg" >>"$STUB_RAN.args"
printf '%s\n' "$@" >>"$STUB_RAN.argv"
echo "$PWD" >>"$STUB_RAN.dirs"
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
# STUB_GO_LEAVE_a leaves a process behind that holds a's output open.
if [ "$name" = a ] && [ -n "${STUB_GO_LEAVE_a:-}" ]; then
	sleep "$STUB_GO_LEAVE_a" &
fi
# STUB_GO_WIPE_a is a directory whose run_packages.sh files a's tests delete.
if [ "$name" = a ] && [ -n "${STUB_GO_WIPE_a:-}" ]; then
	rm -rf "${STUB_GO_WIPE_a:?}"
fi
case $name in
*[!A-Za-z0-9_]*) code=0 ;;
*) eval "code=\${STUB_GO_EXIT_$name:-0}" ;;
esac
exit "$code"
EOF

# The stub go answers the three calls run_packages.sh makes. A package's
# source directory is $STUB_RAN.src/<package>, and it has test files unless
# its name is in STUB_GO_NO_TESTS. STUB_GO_MEMBERS, when set, is the list of
# packages each pattern (an argument ending in /...) stands for; a pattern
# stands for itself otherwise.
#   go list: one line per package, state, import path and directory.
#   go test -exec PROG (the untimed pre-build, not a package run): records,
#     in $STUB_RAN.prebuild, how many packages had run before it and its
#     command line. It links for STUB_GO_LINK_SECONDS and hands PROG each
#     package's test binary and -test.* arguments, in the package's
#     directory, as go does; a package named in STUB_GO_BROKEN does not
#     compile, and one in STUB_GO_LOST is not handed over. It exits with
#     STUB_GO_PREBUILD_EXIT, 0 by default, and hands nothing over when that
#     is not 0. With -exec /bin/true nothing is linked or handed over.
#   any other go test: records the package in $STUB_RAN.gotest, links for
#     STUB_GO_LINK_SECONDS, and runs the package's tests itself.
cat >"$tmp/bin/go" <<'EOF'
#!/bin/sh
set -f
has() {
	case " $1 " in *" $2 "*) return 0 ;; esac
	return 1
}
members() {
	case $1 in
	*/...) echo "${STUB_GO_MEMBERS:-$1}" ;;
	*) echo "$1" ;;
	esac
}
dir_of() {
	d=${1%/...}
	echo "$STUB_RAN.src/${d#./}"
}
for arg in "$@"; do
	last=$arg
done
if [ "$1" = list ]; then
	for pkg in $(members "$last"); do
		state=tests
		if has "${STUB_GO_NO_TESTS:-}" "${pkg##*/}"; then state=none; fi
		printf '%s\t%s\t%s\n' "$state" "$pkg" "$(dir_of "$pkg")"
	done
	exit 0
fi
# Split the go test command line: -exec's program, the packages behind the
# flags, and the -test.* arguments the flags become.
line=$*
prog=
pkgs=
targs="-test.paniconexit0 -test.timeout=10m0s"
shift
while [ $# -gt 0 ]; do
	case $1 in
	-exec) prog=$2; shift ;;
	-p | -tags) shift ;;
	-run | -count | -timeout) targs="$targs -test.${1#-}=$2"; shift ;;
	-v) targs="$targs -test.v=true" ;;
	-*=*) targs="$targs -test.${1#-}" ;;
	*) pkgs="$pkgs $1" ;;
	esac
	shift
done
if [ -z "$prog" ]; then
	echo "$last" >>"$STUB_RAN.gotest"
	sleep "${STUB_GO_LINK_SECONDS:-0}"
	# shellcheck disable=SC2086
	STUB_PKG=$last exec stub-test $targs
fi
echo "$(wc -l <"$STUB_RAN" | tr -d ' ') $line" >>"$STUB_RAN.prebuild"
code=${STUB_GO_PREBUILD_EXIT:-0}
if [ "$prog" = /bin/true ] || [ "$code" != 0 ]; then
	exit "$code"
fi
sleep "${STUB_GO_LINK_SECONDS:-0}"
for arg in $pkgs; do
	for pkg in $(members "$arg"); do
		name=${pkg%/...}
		name=${name##*/}
		if has "${STUB_GO_NO_TESTS:-}" "$name" || has "${STUB_GO_LOST:-}" "$name"; then
			continue
		fi
		if has "${STUB_GO_BROKEN:-}" "$name"; then
			code=1
			continue
		fi
		dir=$(dir_of "$pkg")
		mkdir -p "$dir" "$STUB_RAN.link"
		printf '#!/bin/sh\nSTUB_PKG=%s exec stub-test "$@"\n' "'$pkg'" >"$STUB_RAN.link/$name.test"
		chmod +x "$STUB_RAN.link/$name.test"
		(cd "$dir" && eval "$prog" '"$STUB_RAN.link/$name.test"' '$targs') || code=1
		rm -f "$STUB_RAN.link/$name.test"
	done
done
exit "$code"
EOF

# The stub probe passes unless STUB_PROBE_FAIL=1.
printf '#!/bin/sh\n[ "${STUB_PROBE_FAIL:-}" != 1 ]\n' >"$tmp/bin/health_check.sh"
chmod +x "$tmp/bin/timeout" "$tmp/bin/go" "$tmp/bin/stub-test" "$tmp/bin/health_check.sh"

# reset_records empties what the stubs recorded in the run before.
reset_records() {
	rm -rf "${tmp:?}/ran.src" "${tmp:?}/ran.link"
	rm -f "$tmp/ran.prebuild" "$tmp/log"
	for f in ran ran.args ran.argv ran.dirs ran.timeout ran.gotest; do
		: >"$tmp/${f:?}"
	done
}

# run_suite runs run_packages.sh over the packages given, a b c d when there
# are none, storing its output in $tmp/out and the packages whose tests ran in
# $tmp/ran; it returns the exit status.
run_suite() {
	reset_records
	[ $# -gt 0 ] || set -- example/a example/b example/c example/d
	PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" \
		sh "$script" "$tmp/log" "integration" "${suite_flags:--run TestX$}" "$@" >"$tmp/out" 2>&1
}

ran() {
	tr '\n' ' ' <"$tmp/ran"
}

# (0) A package is charged for its tests, not for its link: the stub go links
# for 4 s in every call that builds a test binary, and the pre-build pays it.
STUB_GO_LINK_SECONDS=4 run_suite example/a || fail "slow link: exit $?, want 0"
[ "$(ran)" = "example/a " ] || fail "slow link: ran '$(ran)'"
grep -q '^package example/a: [0-3]s pass$' "$tmp/out" ||
	fail "slow link: the package was charged for the link: '$(grep '^package example/a' "$tmp/out")', want under 4s"
[ ! -s "$tmp/ran.gotest" ] || fail "slow link: the timed call built the package with go test"

# (i) All packages pass: exit 0 and one summary line each.
run_suite || fail "all pass: exit $?, want 0"
for p in a b c d; do
	grep -q "^package example/$p: [0-9]*s pass$" "$tmp/out" || fail "all pass: no summary line for example/$p"
done
grep -q '^Package durations:$' "$tmp/out" || fail "all pass: no duration table"
grep -q '^package example/a' "$tmp/log" || fail "all pass: the summary is not in the log"

# (ia) The untimed pre-build runs once, before the first package, over every
# package with -exec save_test_binary.sh.
[ "$(wc -l <"$tmp/ran.prebuild" | tr -d ' ')" = 1 ] ||
	fail "pre-build: ran '$(cat "$tmp/ran.prebuild")', want one call"
grep -q -- "^0 .*-exec sh '$here/save_test_binary.sh' example/a example/b example/c example/d\$" "$tmp/ran.prebuild" ||
	fail "pre-build: ran '$(cat "$tmp/ran.prebuild")', want before example/a, over every package"

# (ib) A passing pre-build logs how many binaries it built.
grep -q '^prebuilt 4 test binaries in [0-9]*s$' "$tmp/out" || fail "pre-build: no prebuilt line"

# (ic) A failed pre-build fails the run, but every package still runs.
status=0
STUB_GO_PREBUILD_EXIT=1 run_suite || status=$?
[ "$status" = 1 ] || fail "pre-build fails: exit $status, want 1"
[ "$(ran)" = "example/a example/b example/c example/d " ] || fail "pre-build fails: ran '$(ran)'"
[ "$(tr '\n' ' ' <"$tmp/ran.gotest")" = "example/a example/b example/c example/d " ] ||
	fail "pre-build fails: go test ran '$(cat "$tmp/ran.gotest")', want every package"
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

# run_filter runs run_packages.sh --filter with filter $1, storing the test
# binaries' command lines in $tmp/ran.args; it returns the exit status.
run_filter() {
	reset_records
	PATH="$tmp/bin:$PATH" STUB_RAN="$tmp/ran" \
		sh "$script" --filter "$tmp/log" "integration" "$1" >"$tmp/out" 2>&1
}

calls() {
	wc -l <"$tmp/ran.args" | tr -d ' '
}

# (v) A value flag takes the next token: one test run, -run TestX on ./a/....
run_filter "-run TestX ./a/..." || fail "filter -run TestX ./a/...: exit $?, want 0"
[ "$(calls)" = 1 ] || fail "filter -run TestX ./a/...: $(calls) go test calls, want 1"
grep -q -- ' -test\.run=TestX .*\./a/\.\.\.$' "$tmp/ran.args" ||
	fail "filter -run TestX ./a/...: ran '$(cat "$tmp/ran.args")'"

# (vi) -flag=value is one token; each package's go test carries the flag.
run_filter "-run=TestX ./a/... ./b/..." || fail "filter -run=TestX two packages: exit $?, want 0"
[ "$(calls)" = 2 ] || fail "filter -run=TestX two packages: $(calls) go test calls, want 2"
grep -q -- ' -test\.run=TestX .*\./a/\.\.\.$' "$tmp/ran.args" || fail "filter -run=TestX: ./a/... ran without the flag"
grep -q -- ' -test\.run=TestX .*\./b/\.\.\.$' "$tmp/ran.args" || fail "filter -run=TestX: ./b/... ran without the flag"

# (vii) A packages-only filter runs each package with no extra flags.
run_filter "./test/integration/iam/..." || fail "filter packages only: exit $?, want 0"
[ "$(ran)" = "./test/integration/iam/... " ] || fail "filter packages only: ran '$(ran)'"
if grep -q -- '-test\.run' "$tmp/ran.args"; then
	fail "filter packages only: a -run flag was passed"
fi

# (viii) A flags-only filter runs on the default root.
run_filter "-run TestX -count 1 -v" || fail "filter flags only: exit $?, want 0"
grep -q -- ' -test\.run=TestX -test\.count=1 -test\.v=true .*\./test/integration/\.\.\.$' "$tmp/ran.args" ||
	fail "filter flags only: ran '$(cat "$tmp/ran.args")'"

# (ix) A probe that never answers is cut off at HEALTH_PROBE_TIMEOUT and read
# as an infrastructure failure. The probe blocks opening a fifo nobody writes;
# the real timeout runs here, so only go and the probe are stubbed.
mkdir "$tmp/probe-bin"
cp "$tmp/bin/go" "$tmp/bin/stub-test" "$tmp/probe-bin/"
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
grep -q -- ' -test\.timeout=30m \./test/integration/iam$' "$tmp/ran.args" ||
	fail "iam limit: ran '$(cat "$tmp/ran.args")', want -test.timeout=30m last"

# (xi) The cli package runs with its own limit, CLI_PACKAGE_TIMEOUT (60m).
run_filter "./test/integration/cli" || fail "cli limit: exit $?, want 0"
grep -q -- ' -test\.timeout=60m \./test/integration/cli$' "$tmp/ran.args" ||
	fail "cli limit: ran '$(cat "$tmp/ran.args")', want -test.timeout=60m last"

# (xii) The cluster package runs with its own limit, CLUSTER_PACKAGE_TIMEOUT (30m).
run_filter "./test/integration/cluster" || fail "cluster limit: exit $?, want 0"
grep -q -- ' -test\.timeout=30m \./test/integration/cluster$' "$tmp/ran.args" ||
	fail "cluster limit: ran '$(cat "$tmp/ran.args")', want -test.timeout=30m last"
grep -q -- '^--kill-after=30s 31m /.*/cluster\.test ' "$tmp/ran.timeout" ||
	fail "cluster limit: timeout ran '$(cat "$tmp/ran.timeout")', want 31m"

# (xiii) Every other package keeps PACKAGE_TIMEOUT (10m).
run_filter "./test/integration/login" || fail "other limit: exit $?, want 0"
grep -q -- ' -test\.timeout=10m \./test/integration/login$' "$tmp/ran.args" ||
	fail "other limit: ran '$(cat "$tmp/ran.args")', want -test.timeout=10m last"
grep -q -- '^--kill-after=30s 11m /.*/login\.test ' "$tmp/ran.timeout" ||
	fail "other limit: timeout ran '$(cat "$tmp/ran.timeout")', want 11m"

# (xiv) No package's go test is given -failfast: a package runs every test, so
# one run reports every failing test in it.
run_filter "./test/integration/iam ./test/integration/cli" || fail "no failfast: filter exit $?, want 0"
if grep -q -- '-test\.failfast\|-failfast' "$tmp/ran.args"; then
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
# -), storing the test binaries' command lines in $tmp/ran.args.
run_shard() {
	reset_records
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
grep -qF -- ' -test.run=^(Test' "$tmp/ran.args" || fail "cli-2 shard: ran '$(cat "$tmp/ran.args")', want -test.run=^(Test"
want_run=$(sh "$here/shard_packages.sh" --run cli-2)
grep -qF -- " -test.run=$want_run example/integration/cli" "$tmp/ran.args" ||
	fail "cli-2 shard: the test binary did not carry shard_packages.sh --run cli-2"

# (xviii-b) An iam-N or secrets-N shard runs its package with that shard's
# -run, like cli-N; a shard of another package's split adds no -run.
for s in iam-1 iam-2 secrets-1 secrets-2; do
	pkg=example/integration/${s%-*}
	run_shard "$s" "" "$pkg" || fail "$s shard: exit $?, want 0"
	want_run=$(sh "$here/shard_packages.sh" --run "$s")
	grep -qF -- " -test.run=$want_run $pkg" "$tmp/ran.args" ||
		fail "$s shard: ran '$(cat "$tmp/ran.args")', want shard_packages.sh --run $s"
done
run_shard cli-2 "" example/integration/iam || fail "cli-2 over iam: exit $?, want 0"
if grep -qF -- '-test.run' "$tmp/ran.args"; then
	fail "cli-2 over iam: a -run flag was passed: '$(cat "$tmp/ran.args")'"
fi
run_shard iam-1 "" || fail "iam-1 over cli: exit $?, want 0"
if grep -qF -- '-test.run' "$tmp/ran.args"; then
	fail "iam-1 over cli: a -run flag was passed: '$(cat "$tmp/ran.args")'"
fi

# (xix) Shard rest1-2, and no shard, run the cli package with no -run.
for s in rest1-2 -; do
	run_shard "$s" "" || fail "shard '$s': exit $?, want 0"
	if grep -qF -- '-test.run' "$tmp/ran.args"; then
		fail "shard '$s': a -run flag was passed: '$(cat "$tmp/ran.args")'"
	fi
done

# (xx) FLAGS that hold a -run keep it, and only it.
run_shard cli-2 "-run TestX" || fail "cli-2 with -run TestX: exit $?, want 0"
[ "$(grep -oF -- '-test.run=' "$tmp/ran.args" | wc -l | tr -d ' ')" = 1 ] ||
	fail "cli-2 with -run TestX: ran '$(cat "$tmp/ran.args")', want one -run"
grep -qF -- ' -test.run=TestX -test.v=true -test.timeout=60m example/integration/cli' "$tmp/ran.args" ||
	fail "cli-2 with -run TestX: ran '$(cat "$tmp/ran.args")', want -run TestX"

# (xxi) When shard_packages.sh --run fails (here a cli/ dir missing the
# shard's files), the package fails and the whole cli package is never run.
mkdir "$tmp/fx" "$tmp/fx/cli"
cp "$script" "$here/save_test_binary.sh" "$here/shard_packages.sh" "$tmp/fx/"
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
	grep -q -- '^0 .*-exec /bin/true example/a example/b$' "$tmp/ran.prebuild" ||
		fail "prebuild only (exit $want): ran '$(cat "$tmp/ran.prebuild")', want -exec /bin/true"
	[ ! -s "$tmp/ran" ] || fail "prebuild only (exit $want): ran '$(ran)'"
done

# (xxiii) Two packages whose test binaries have the same name each run their
# own, in their own directory, and print go test's closing line.
run_suite example/x/rest example/y/rest || fail "same name: exit $?, want 0"
[ "$(ran)" = "example/x/rest example/y/rest " ] || fail "same name: ran '$(ran)'"
[ "$(tr '\n' ' ' <"$tmp/ran.dirs")" = "$tmp/ran.src/example/x/rest $tmp/ran.src/example/y/rest " ] ||
	fail "same name: ran in '$(cat "$tmp/ran.dirs")', want each package's directory"
[ ! -s "$tmp/ran.gotest" ] || fail "same name: go test ran '$(cat "$tmp/ran.gotest")'"
for p in x y; do
	grep -q "^ok  	example/$p/rest	[0-9]*\.000s\$" "$tmp/out" || fail "same name: no ok line for example/$p/rest"
done

# (xxiv) A -run pattern with $ and | reaches the test binary as one argument.
suite_flags='-run ^(TestA|TestB/c_\$d)$' run_suite example/a || fail "pattern: exit $?, want 0"
grep -qxF -- '-test.run=^(TestA|TestB/c_\$d)$' "$tmp/ran.argv" ||
	fail "pattern: the arguments were '$(cat "$tmp/ran.argv")'"

# (xxv) A package go list shows without test files passes and says so.
STUB_GO_NO_TESTS=b run_suite || fail "no test files: exit $?, want 0"
[ "$(ran)" = "example/a example/c example/d " ] || fail "no test files: ran '$(ran)'"
grep -q '^?   	example/b	\[no test files\]$' "$tmp/out" || fail "no test files: no line for example/b"
grep -q '^package example/b: [0-9]*s pass$' "$tmp/out" || fail "no test files: b not reported as pass"

# (xxvi) A package with test files and no kept binary fails; it never passes.
status=0
STUB_GO_LOST=b run_suite || status=$?
[ "$status" = 1 ] || fail "lost binary: exit $status, want 1"
[ "$(ran)" = "example/a example/c example/d " ] || fail "lost binary: ran '$(ran)'"
grep -q '^run_packages: the pre-build kept no test binary of example/b, ' "$tmp/out" || fail "lost binary: no line for example/b"
grep -q '^package example/b: [0-9]*s fail$' "$tmp/out" || fail "lost binary: b not reported as fail"

# (xxvii) When one package does not compile, go test runs that package, to
# print its error, and the others run their kept binaries.
status=0
STUB_GO_BROKEN=b STUB_GO_EXIT_b=1 run_suite || status=$?
[ "$status" = 1 ] || fail "b does not compile: exit $status, want 1"
[ "$(ran)" = "example/a example/b example/c example/d " ] || fail "b does not compile: ran '$(ran)'"
[ "$(cat "$tmp/ran.gotest")" = example/b ] || fail "b does not compile: go test ran '$(cat "$tmp/ran.gotest")', want example/b"
grep -q '^package example/b: [0-9]*s fail$' "$tmp/out" || fail "b does not compile: b not reported as fail"

# (xxviii) A failed package prints go test's FAIL line.
status=0
STUB_GO_EXIT_b=1 run_suite || status=$?
grep -q '^FAIL	example/b	[0-9]*\.000s$' "$tmp/out" || fail "FAIL line: none for example/b"

# (xxix) A pattern runs each of its packages under its one kill limit, and a
# package two arguments name runs for both.
STUB_GO_MEMBERS="example/a example/b" run_suite example/... example/b || fail "pattern of packages: exit $?, want 0"
[ "$(ran)" = "example/a example/b example/b " ] || fail "pattern of packages: ran '$(ran)'"
[ ! -s "$tmp/ran.gotest" ] || fail "pattern of packages: go test ran '$(cat "$tmp/ran.gotest")'"
status=0
STUB_GO_MEMBERS="example/a example/b" STUB_GO_HANG_a="done" STUB_GO_HANG_SECONDS=2 PACKAGE_KILL_TIMEOUT=1s \
	run_suite example/... || status=$?
[ "$status" = 1 ] || fail "pattern past its limit: exit $status, want 1"
[ "$(ran)" = "example/a " ] || fail "pattern past its limit: ran '$(ran)'"
grep -q '^run_packages: example/b not run: example/\.\.\. used up its limit of 1s$' "$tmp/out" ||
	fail "pattern past its limit: example/b is not named"
grep -q '^package example/\.\.\.: [0-9]*s timeout$' "$tmp/out" || fail "pattern past its limit: not reported as timeout"

# (xxx) A -timeout in the flags stays in force: the package's own is not added.
run_filter "-timeout 2m ./a" || fail "own -timeout: exit $?, want 0"
grep -q -- '-test\.timeout=2m -test\.v=true \./a$' "$tmp/ran.args" ||
	fail "own -timeout: ran '$(cat "$tmp/ran.args")', want -test.timeout=2m last"

# (xxxi) The kept binaries are gone when the run is over.
mkdir "$tmp/tmpdir"
TMPDIR=$tmp/tmpdir run_suite || fail "clean up: exit $?, want 0"
[ -z "$(ls -A "$tmp/tmpdir")" ] || fail "clean up: left '$(ls -A "$tmp/tmpdir")'"

# (xxxii) A process the tests leave behind with their output open does not hold
# the run: the wait for the output ends and the package fails, as in go test.
status=0
t0=$(date +%s)
STUB_GO_LEAVE_a=8 OUTPUT_WAIT_SECONDS=1 run_suite example/a || status=$?
took=$(($(date +%s) - t0))
[ "$status" = 1 ] || fail "output left open: exit $status, want 1"
[ "$took" -lt 7 ] || fail "output left open: took ${took}s, want under 7s"
grep -q '^\*\*\* Test I/O incomplete 1s after exiting\.$' "$tmp/out" || fail "output left open: not said"

# (xxxiii) A package whose records are gone when its turn comes fails: a
# package that ran nothing never passes.
mkdir "$tmp/wiped"
status=0
TMPDIR=$tmp/wiped STUB_GO_WIPE_a=$tmp/wiped run_suite example/a example/b || status=$?
[ "$status" = 1 ] || fail "records gone: exit $status, want 1"
[ "$(ran)" = "example/a " ] || fail "records gone: ran '$(ran)'"
grep -q '^package example/b: [0-9]*s fail$' "$tmp/out" || fail "records gone: b not reported as fail: '$(cat "$tmp/out")'"

# Too few arguments are refused, in both modes.
if sh "$script" --filter "$tmp/log" integration 2>/dev/null; then
	fail "a --filter call without a filter was accepted"
fi
if sh "$script" "$tmp/log" integration "" 2>/dev/null; then
	fail "a call without packages was accepted"
fi

echo "run_packages_test: ok"
