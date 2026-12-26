#!/usr/bin/env bash
# scripts/release-build_test.sh: proves scripts/release-build.sh (SPEC row
# reproducible-builds, docs/plans/3809.md slice 1).
#
# - Bad arguments and bad stamps are refused (exit 2) before anything builds.
# - The script holds no literal FIPS module version; it reads the pin.
# - One linux leg of the host's architecture is built twice from this
#   checkout: the second run differs in output path, working directory, time
#   zone, umask, locale and an inherited GOFLAGS, and every file of the two
#   runs is byte-identical.
# - `go version -m` shows -trimpath=true and CGO_ENABLED=0 and no vcs stamp
#   (-buildvcs=false), and neither binary holds the checkout's absolute path.
# - `quicbaasd version` and `quicbaas version` report the commit's full hash
#   and the commit's time in UTC, not the clock's.
#
# Run by `make check-release-build` (in TEST_CHECKS).
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
script=$root/scripts/release-build.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fail=0
bad() {
  echo "FAIL: $*" >&2
  fail=1
}

# refuses <want-message> <args...>: the script exits 2 naming the problem.
refuses() {
  local want=$1 rc=0
  shift
  "$script" "$@" > "$work/refuse.out" 2>&1 || rc=$?
  if [ "$rc" != 2 ]; then
    bad "release-build.sh $* exited $rc, want 2"
  elif ! grep -qF -- "$want" "$work/refuse.out"; then
    bad "release-build.sh $* did not say '$want': $(cat "$work/refuse.out")"
  fi
}

refuses usage "$work/x" linux
refuses "goos must be" "$work/x" windows amd64
refuses "goarch must be" "$work/x" linux 386
refuses "variant must be" "$work/x" linux amd64 debug
refuses "linux only" "$work/x" darwin arm64 fips
GIT_COMMIT=abc1234 refuses "full commit hash" "$work/x" linux amd64
GIT_COMMIT=$(printf 'G%.0s' $(seq 40)) refuses "full commit hash" "$work/x" linux amd64
SOURCE_DATE_EPOCH=2026-12-22 refuses "Unix seconds" "$work/x" linux amd64
VERSION='1.0 beta' refuses "VERSION must be" "$work/x" linux amd64
RELEASE_BUILD_CMDS=quicbaas-agent refuses "unknown command" "$work/x" linux amd64

# The fips module comes from pkg/version/toolchain.mk, through
# scripts/check-fips-module.sh: the script names no module version itself.
if grep -nE 'v[0-9]+\.[0-9]+\.[0-9]+|GOFIPS140="?(latest|certified|inprocess)' "$script" >&2; then
  bad "release-build.sh holds a literal module version"
fi
grep -qF 'check-fips-module.sh --pin' "$script" || bad "release-build.sh does not read the FIPS module pin"

# holds_checkout_path <file>: prints the first checkout source path <file>
# holds and succeeds, or fails when it holds none. A build without -trimpath
# records each compiled file as $root/<dir>/..., so the scan looks for $root
# followed by each top-level directory of Go code. The bare $root is not the
# probe: in CI the checkout is /src, which every release binary holds by
# chance in the module path software.sslmate.com/src/go-pkcs12.
holds_checkout_path() {
  local d
  for d in cmd pkg internal sdk; do
    if grep -qaF -- "$root/$d/" "$1"; then
      echo "$root/$d/"
      return 0
    fi
  done
  return 1
}

# The probe catches what a build without -trimpath records, and not the
# chance /src of a module path.
printf '\177ELF\000%s/cmd/quicbaasd/main.go\000' "$root" > "$work/untrimmed"
holds_checkout_path "$work/untrimmed" > /dev/null || bad "holds_checkout_path misses $root/cmd/quicbaasd/main.go"
printf '\177ELF\000software.sslmate.com/src/go-pkcs12/internal/rc2\000' > "$work/chance"
root=/src holds_checkout_path "$work/chance" > /dev/null && bad "holds_checkout_path takes the module path software.sslmate.com/src/... for the checkout /src"

commit=$(git -C "$root" rev-parse HEAD)
epoch=$(git -C "$root" log -1 --format=%ct HEAD)
want_time=$(date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ)
version=$(tr -d ' \n' < "$root/VERSION")
arch=$(go env GOHOSTARCH)
case $arch in amd64 | arm64) ;; *) echo "skip: no release leg for host arch $arch"; exit 0 ;; esac

# Leg A from the repository root with the caller's environment.
(cd "$root" && scripts/release-build.sh "$work/a" linux "$arch" standard) > "$work/a.log" 2>&1 ||
  { tail -n 20 "$work/a.log" >&2; bad "leg A failed"; exit 1; }
# Leg B from elsewhere, with another time zone, umask, locale and GOFLAGS.
mkdir -p "$work/elsewhere"
(cd "$work/elsewhere" && umask 077 && TZ=Pacific/Kiritimati LC_ALL=C GOFLAGS=-tags=netgo \
  "$script" ../b/out linux "$arch") > "$work/b.log" 2>&1 ||
  { tail -n 20 "$work/b.log" >&2; bad "leg B failed"; exit 1; }

names=(quicbaasd quicbaas)
for n in "${names[@]}"; do
  f=$n-$version-linux-$arch
  for g in "$f" "$f.sha256"; do
    if [ ! -f "$work/a/$g" ] || [ ! -f "$work/b/out/$g" ]; then
      bad "$g is missing from a leg"
    elif ! cmp -s "$work/a/$g" "$work/b/out/$g"; then
      bad "$g differs between two builds of one commit"
    fi
  done
  [ -f "$work/a/$f" ] || continue
  (cd "$work/a" && sha256sum -c --quiet "$f.sha256") || bad "$f.sha256 does not verify $f"

  go version -m "$work/a/$f" > "$work/$n.m"
  for setting in -trimpath=true CGO_ENABLED=0 GOOS=linux "GOARCH=$arch" "-tags=gms_pure_go"; do
    grep -qE "^[[:space:]]+build[[:space:]]+${setting}\$" "$work/$n.m" || bad "$f: go version -m lacks build $setting"
  done
  # Go records neither -buildvcs=false nor GOFIPS140=off: they show as the
  # absence of every vcs.* setting and of GOFIPS140.
  if grep -qE "^[[:space:]]+build[[:space:]]+vcs" "$work/$n.m"; then
    bad "$f: go version -m holds a vcs stamp, so -buildvcs=false was not set"
  fi
  if grep -qE "^[[:space:]]+build[[:space:]]+GOFIPS140=" "$work/$n.m"; then
    bad "$f: the standard leg was built with GOFIPS140"
  fi
  if p=$(holds_checkout_path "$work/a/$f"); then
    bad "$f holds the checkout path: $p"
  fi

  "$work/a/$f" version > "$work/$n.version" 2>&1 || bad "$f version exited non-zero: $(cat "$work/$n.version")"
  grep -qE "Git Commit: +$commit\$" "$work/$n.version" || bad "$f version does not report commit $commit: $(cat "$work/$n.version")"
  grep -qE "Build Time: +$want_time\$" "$work/$n.version" || bad "$f version does not report the commit time $want_time: $(cat "$work/$n.version")"
  grep -qE "Version: +$version\$" "$work/$n.version" || bad "$f version does not report version $version"
done

# The stamps come from the environment when it sets them.
other=$(printf '%040d' 7)
(cd "$root" && VERSION=9.9.9-test GIT_COMMIT=$other SOURCE_DATE_EPOCH=86400 RELEASE_BUILD_CMDS=quicbaas \
  scripts/release-build.sh "$work/c" linux "$arch") > "$work/c.log" 2>&1 ||
  { tail -n 20 "$work/c.log" >&2; bad "leg C failed"; exit 1; }
"$work/c/quicbaas-9.9.9-test-linux-$arch" version > "$work/c.version" 2>&1 || true
grep -qE "Git Commit: +$other\$" "$work/c.version" || bad "GIT_COMMIT from the environment is not stamped: $(cat "$work/c.version")"
grep -qE "Build Time: +1970-01-02T00:00:00Z\$" "$work/c.version" || bad "SOURCE_DATE_EPOCH from the environment is not stamped: $(cat "$work/c.version")"
[ ! -e "$work/c/quicbaasd-9.9.9-test-linux-$arch" ] || bad "RELEASE_BUILD_CMDS=quicbaas still built quicbaasd"

if [ "$fail" != 0 ]; then
  exit 1
fi
echo "release-build_test: ok"
