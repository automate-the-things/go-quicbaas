#!/usr/bin/env bash
# scripts/repro-check_test.sh: proves scripts/repro-leg.sh and
# scripts/repro-check.sh, and that the comparison fails when a time stamp is
# put back (SPEC row reproducible-builds, docs/plans/3809.md slice 5). Run by
# `make check-repro-putback`, part of TEST_CHECKS.
#
# - repro-leg.sh refuses every input it cannot stand on (exit 2).
# - Its identity holds the checkout's code directories, $GOROOT/src/ and
#   $GOMODCACHE/, and $HOME/ only when $HOME has two path components.
# - repro-check.sh builds HEAD twice from two exports and finds them
#   identical; it refuses what is not a commit.
# - Put back: two legs of HEAD whose BuildTime is the clock's (each leg's
#   SOURCE_DATE_EPOCH read from `date` as it starts) differ, and
#   repro-compare.sh fails naming quicbaasd-<version>-linux-<arch> and its
#   .sha256.
#
# One linux leg of the host's architecture and one command (quicbaasd) keep it
# to a few links on a warm build cache.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
leg=$root/scripts/repro-leg.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failures=0
bad() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

arch=$(go env GOHOSTARCH)
case $arch in amd64 | arm64) ;; *) echo "skip: no release leg for host arch $arch"; exit 0 ;; esac
version=$(tr -d ' \n' < "$root/VERSION")
bin=quicbaasd-$version-linux-$arch
export REPRO_TARGETS=linux/$arch/standard RELEASE_BUILD_CMDS=quicbaasd
# The legs below change HOME; the Go caches and settings stay where they are,
# so no leg runs cold or reads another go env file.
GOCACHE=$(go env GOCACHE) GOMODCACHE=$(go env GOMODCACHE) GOPATH=$(go env GOPATH) GOENV=$(go env GOENV)
export GOCACHE GOMODCACHE GOPATH GOENV

# refuses <case> <want-message> <args...>: repro-leg.sh exits 2 saying why.
refuses() {
  local name=$1 want=$2 rc=0
  shift 2
  sh "$leg" "$@" > "$work/refuse.out" 2>&1 || rc=$?
  if [ "$rc" != 2 ]; then
    bad "$name: repro-leg.sh exited $rc, want 2: $(cat "$work/refuse.out")"
  elif ! grep -qF -- "$want" "$work/refuse.out"; then
    bad "$name: repro-leg.sh did not say '$want': $(cat "$work/refuse.out")"
  fi
}

refuses "no arguments" usage
refuses "one argument" usage "$work/r1"
refuses "empty output" usage "" "$work/r.id"
refuses "empty identity" usage "$work/r2" ""
refuses "identity inside the output" "inside the output directory" "$work/r3" "$work/r3/leg.id"
mkdir -p "$work/r4" && : > "$work/r4/stale"
refuses "stale output" "not empty" "$work/r4" "$work/r4.id"
refuses "identity directory missing" "does not exist" "$work/r5" "$work/nowhere/leg.id"
REPRO_TARGETS='' refuses "no target" "REPRO_TARGETS is empty" "$work/r6" "$work/r6.id"
REPRO_TARGETS=' ' refuses "blank targets" "REPRO_TARGETS is empty" "$work/r9" "$work/r9.id"
RELEASE_BUILD_CMDS=' ' refuses "blank commands" "no asset was built" "$work/r10" "$work/r10.id"
for t in linux/amd64 linux//standard /amd64/standard linux/amd64/ linux/amd64/standard/x linux; do
  REPRO_TARGETS=$t refuses "target $t" "goos/goarch/variant" "$work/r7-${t//\//_}" "$work/r7.id"
done
REPRO_TARGETS=windows/amd64/standard refuses "unknown goos" "release-build.sh windows amd64 standard failed (exit 2)" "$work/r8" "$work/r8.id"
for r in r1 r2 r3 r5 r6 r8 r9 r10; do
  [ ! -e "$work/$r.id" ] && [ ! -e "$work/$r.id.tmp" ] || bad "a refused leg left an identity file $work/$r.id"
done

# repro-check.sh refuses what is not a commit, and more than one argument.
rc=0
sh "$root/scripts/repro-check.sh" no-such-ref-3809 > "$work/rc.out" 2>&1 || rc=$?
if [ "$rc" != 2 ] || ! grep -qF "is not a commit" "$work/rc.out"; then
  bad "repro-check.sh no-such-ref exited $rc, want 2 naming it: $(cat "$work/rc.out")"
fi
rc=0
sh "$root/scripts/repro-check.sh" HEAD HEAD > "$work/rc.out" 2>&1 || rc=$?
[ "$rc" = 2 ] || bad "repro-check.sh HEAD HEAD exited $rc, want 2"

# --- two builds of HEAD from two exports are identical -----------------------
# HOME=/home/agent: quicbaasd holds /home/agent/.config/opencode as a sandbox
# mount target, so that home is in the source and no leak of the builder.
# REPRO_SHARED_GOCACHE=1 keeps this check to a few links on a warm cache in
# every `make test`; `make repro-check` compiles leg B in full, from an empty
# cache, and the stub-go case below proves that it does.
rc=0
HOME=/home/agent REPRO_SHARED_GOCACHE=1 sh "$root/scripts/repro-check.sh" > "$work/check.out" 2>&1 || rc=$?
if [ "$rc" != 0 ]; then
  bad "repro-check.sh of HEAD exited $rc: $(tail -n 20 "$work/check.out")"
else
  grep -qE '^repro-compare: ok: 2 file\(s\) identical in .+ and .+, no builder string in any$' "$work/check.out" ||
    bad "repro-check.sh did not compare $bin and its .sha256: $(tail -n 5 "$work/check.out")"
  grep -qF "repro-check: two builds of $(git -C "$root" rev-parse HEAD) are identical" "$work/check.out" ||
    bad "repro-check.sh did not report HEAD identical: $(tail -n 5 "$work/check.out")"
fi

# --- leg B compiles for itself ----------------------------------------------
# A stub go first on PATH logs the GOCACHE of each `go build` and writes a
# fixed asset; anything else goes to the real go. By default leg B's cache is
# another than the caller's; with REPRO_SHARED_GOCACHE=1 both are the caller's.
# release-build.sh checks each asset with check-fips-module.sh, so the stub
# also answers `go version -m` for a file that is exactly its asset, as the
# real go answers for a standard binary: build settings, none of them
# GOFIPS140. It refuses to build with GOFIPS140 other than off, so that answer
# never stands for another variant.
realgo=$(command -v go)
mkdir -p "$work/stubbin"
printf 'stub asset\n' > "$work/stub-asset"
# shellcheck disable=SC2016 # the stub expands these when it runs
printf '%s\n' '#!/bin/sh' \
  'if [ "$1" = build ]; then' \
  '  if [ "${GOFIPS140:-}" != off ]; then' \
  '    echo "stub go: builds a standard binary only, GOFIPS140 is not off: ${GOFIPS140:-}" >&2' \
  '    exit 1' \
  '  fi' \
  "  printf '%s\\n' \"\$GOCACHE\" >> \"\$STUB_GO_LOG\"" \
  '  o=' \
  '  while [ "$#" -gt 0 ]; do if [ "$1" = -o ]; then o=$2; fi; shift; done' \
  "  cat '$work/stub-asset' > \"\$o\"" \
  '  exit 0' \
  'fi' \
  "if [ \"\$#\" = 3 ] && [ \"\$1 \$2\" = 'version -m' ] && cmp -s '$work/stub-asset' \"\$3\"; then" \
  "  printf '%s: %s\\n' \"\$3\" '$(go env GOVERSION)'" \
  "  printf '\\tpath\\t%s\\n' github.com/jeremyhahn/go-quicbaas/cmd/quicbaasd" \
  "  printf '\\tbuild\\t%s\\n' -trimpath=true CGO_ENABLED=0" \
  '  exit 0' \
  'fi' \
  "exec '$realgo' \"\$@\"" > "$work/stubbin/go"
chmod +x "$work/stubbin/go"
# stub_check <log> [VAR=value...]: repro-check.sh of HEAD with the stub go. The
# FIPS module check passes the asset as a standard binary once in each leg.
stub_check() {
  local log=$1 rc=0 out n
  shift
  : > "$log"
  env "$@" STUB_GO_LOG="$log" PATH="$work/stubbin:$PATH" sh "$root/scripts/repro-check.sh" > "$log.out" 2>&1 || rc=$?
  [ "$rc" = 0 ] || bad "repro-check.sh with a stub go ($*) exited $rc: $(tail -n 10 "$log.out")"
  for out in a/out leg-b/out; do
    n=$(grep -cE "^check-fips-module: .+/$out/$bin: standard, no GOFIPS140 recorded\$" "$log.out" || true)
    [ "$n" = 1 ] || bad "check-fips-module.sh passed $out/$bin $n time(s) with a stub go ($*), want 1: $(tail -n 10 "$log.out")"
  done
}
stub_check "$work/stub-own.log" REPRO_SHARED_GOCACHE=
mapfile -t own < "$work/stub-own.log"
if [ "${#own[@]}" != 2 ] || [ "${own[0]}" != "$GOCACHE" ] || [ -z "${own[1]}" ] || [ "${own[1]}" = "$GOCACHE" ]; then
  bad "leg B did not build from a cache of its own: $(tr '\n' ' ' < "$work/stub-own.log")"
fi
grep -qF "(leg B compiled from an empty build cache)" "$work/stub-own.log.out" ||
  bad "repro-check.sh did not say leg B compiled from an empty cache: $(tail -n 3 "$work/stub-own.log.out")"
stub_check "$work/stub-shared.log" REPRO_SHARED_GOCACHE=1
mapfile -t shared < "$work/stub-shared.log"
if [ "${#shared[@]}" != 2 ] || [ "${shared[0]}" != "$GOCACHE" ] || [ "${shared[1]}" != "$GOCACHE" ]; then
  bad "REPRO_SHARED_GOCACHE=1 did not keep the caller's cache in both legs: $(tr '\n' ' ' < "$work/stub-shared.log")"
fi
grep -qF "(shared build cache: leg B only linked again)" "$work/stub-shared.log.out" ||
  bad "repro-check.sh did not say the cache was shared: $(tail -n 3 "$work/stub-shared.log.out")"
rc=0
REPRO_SHARED_GOCACHE=yes sh "$root/scripts/repro-check.sh" > "$work/rc.out" 2>&1 || rc=$?
if [ "$rc" != 2 ] || ! grep -qF "REPRO_SHARED_GOCACHE" "$work/rc.out"; then
  bad "REPRO_SHARED_GOCACHE=yes exited $rc, want 2 naming it: $(cat "$work/rc.out")"
fi

# --- put back: BuildTime from the clock in each leg --------------------------
# Each leg reads the clock as it starts; the second waits for the next second,
# so the two clock stamps differ as two builds' clocks do.
t1=$(date +%s)
(cd "$root" && HOME=/tmp SOURCE_DATE_EPOCH=$t1 sh scripts/repro-leg.sh "$work/p1" "$work/p1.id") > "$work/p1.log" 2>&1 ||
  { tail -n 20 "$work/p1.log" >&2; bad "put-back leg 1 failed"; }
while [ "$(date +%s)" -le "$t1" ]; do sleep 0.2; done
t2=$(date +%s)
(cd "$root" && HOME=/home/repro-builder-b SOURCE_DATE_EPOCH=$t2 sh scripts/repro-leg.sh "$work/p2" "$work/p2.id") > "$work/p2.log" 2>&1 ||
  { tail -n 20 "$work/p2.log" >&2; bad "put-back leg 2 failed"; }

# The stamps really are each leg's clock.
clock_stamped() { # <leg> <epoch>
  local want
  want=$(date -u -d "@$2" +%Y-%m-%dT%H:%M:%SZ)
  "$work/$1/$bin" version 2>&1 | grep -qE "Build Time: +$want\$" || bad "$1: $bin version does not report the clock time $want"
}
clock_stamped p1 "$t1"
clock_stamped p2 "$t2"

# The identity: code directories, GOROOT and GOMODCACHE; $HOME only when it
# has two path components (leg 1's /tmp is held by chance by every binary).
for want in "$root/cmd/" "$root/pkg/" "$(go env GOROOT)/src/" "$GOMODCACHE/"; do
  grep -qxF -- "$want" "$work/p1.id" || bad "the identity lacks $want: $(cat "$work/p1.id")"
done
grep -qxF "/tmp/" "$work/p1.id" && bad "the identity holds the one-component HOME /tmp/"
grep -qxF "/home/repro-builder-b/" "$work/p2.id" || bad "the identity lacks HOME /home/repro-builder-b/: $(cat "$work/p2.id")"
while IFS= read -r line; do
  [ "${#line}" -ge 4 ] || bad "the identity holds '$line', which repro-compare.sh refuses"
done < "$work/p1.id"

rc=0
sh "$root/scripts/repro-compare.sh" --forbid-file "$work/p1.id" --forbid-file "$work/p2.id" "$work/p1" "$work/p2" > "$work/put.out" 2>&1 || rc=$?
[ "$rc" = 1 ] || bad "the comparison of clock-stamped legs exited $rc, want 1: $(cat "$work/put.out")"
grep -qxF "differs: $bin" "$work/put.out" || bad "the comparison does not name $bin: $(cat "$work/put.out")"
grep -qxF "differs: $bin.sha256" "$work/put.out" || bad "the comparison does not name $bin.sha256: $(cat "$work/put.out")"
grep -qF "leaks " "$work/put.out" && bad "a clock-stamped leg leaked a builder string: $(cat "$work/put.out")"

if [ "$failures" -gt 0 ]; then
  echo "repro-check_test: $failures failure(s)" >&2
  exit 1
fi
echo "repro-check_test: ok"
