#!/bin/sh
# Proves that GO_TEST_PKGS and GO_LINT_PKGS leave every target's package list
# as it is when unset, and narrow it to exactly the named packages when set.
set -eu

MAKE=${MAKE:-make}
unset GO_TEST_PKGS GO_LINT_PKGS SHARD SHARDS COVER_PKGS COVERAGE_DIR SHARD_PKGS SHARD_TAGS MAKEFLAGS MFLAGS MAKELEVEL

m() { $MAKE -s --no-print-directory "$@"; }

fail=0
check() {
	name=$1 got=$2 want=$3
	if [ "$got" = "$want" ]; then
		return 0
	fi
	fail=$((fail + 1))
	printf 'FAIL %s\n  got:  %s\n  want: %s\n' "$name" "$got" "$want"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mod=github.com/jeremyhahn/go-quicbaas
nl='
'

# Unset: every target runs today's list.
unset_test="test: ./pkg/... ./cmd/... ./internal/... ./scripts/... ./test/buildgates/...${nl}race: ./pkg/... ./cmd/... ./internal/..."
got=$(m go-test-pkgs) || got="exit $?"
check "unset go-test-pkgs" "$got" "$unset_test"

got=$(m go-lint-pkgs) || got="exit $?"
check "unset go-lint-pkgs" "$got" "lint: ./...${nl}vet: ./...${nl}vet-minimal: ./...${nl}vet-desktop: ./..."

got=$(m go-test-pkgs GO_TEST_PKGS=' ') || got="exit $?"
check "blank GO_TEST_PKGS" "$got" "$unset_test"

cover=$(m coverage-shard-pkgs SHARD=0 SHARDS=1) || cover="exit $?"
if [ -z "$cover" ]; then
	check "unset coverage-shard-pkgs is not empty" "" "a package list"
fi
want=$(m shard-packages SHARD=0 SHARDS=1) || want="exit $?"
check "unset coverage-shard-pkgs matches shard-packages" "$cover" "$want"

# Set to two packages: exactly those two, split across two coverage shards.
two='./pkg/kvstore ./pkg/version'
got=$(m go-test-pkgs GO_TEST_PKGS="$two") || got="exit $?"
check "two-package go-test-pkgs" "$got" "test: $two${nl}race: $two"

s0=$(m coverage-shard-pkgs GO_TEST_PKGS="$two" SHARD=0 SHARDS=2) || s0="exit $?"
s1=$(m coverage-shard-pkgs GO_TEST_PKGS="$two" SHARD=1 SHARDS=2) || s1="exit $?"
case "$s0" in *"$nl"* | "") check "shard 0 of 2 holds one package" "$s0" "one line" ;; esac
case "$s1" in *"$nl"* | "") check "shard 1 of 2 holds one package" "$s1" "one line" ;; esac
if [ "$s0" = "$s1" ]; then
	check "shards 0 and 1 of 2 differ" "$s0" "not $s1"
fi
got=$(printf '%s\n' "$s0" "$s1" | LC_ALL=C sort)
check "shards of 2 together" "$got" "$mod/pkg/kvstore${nl}$mod/pkg/version"

rc=0
m coverage-shard GO_TEST_PKGS="$two" SHARD=3 SHARDS=4 COVERAGE_DIR="$tmp" >"$tmp/shard.log" 2>&1 || rc=$?
check "empty coverage shard exits 0" "$rc" "0"
got=$(cat "$tmp/coverage-shard-3-of-4.out" 2>/dev/null) || got="no profile"
check "empty coverage shard profile" "$got" "mode: atomic"

# A package outside race's list is only in test's run.
got=$(m go-test-pkgs GO_TEST_PKGS='./pkg/kvstore ./test/buildgates') || got="exit $?"
check "go-test-pkgs with test/buildgates" "$got" "test: ./pkg/kvstore ./test/buildgates${nl}race: ./pkg/kvstore"

got=$(m go-lint-pkgs GO_LINT_PKGS="$two") || got="exit $?"
check "two-package go-lint-pkgs" "$got" "lint: $two${nl}vet: $two${nl}vet-minimal: $two${nl}vet-desktop: $two"

[ "$fail" -eq 0 ] || exit 1
echo "go-pkgs-selection: ok"
