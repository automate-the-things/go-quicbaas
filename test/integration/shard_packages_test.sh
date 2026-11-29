#!/bin/sh
# shard_packages_test.sh runs shard_packages.sh against a fixed package list:
# each shard prints exactly its packages, the four shards together partition
# the list, an empty shard prints every package, an unknown shard and a missing
# argument exit 2, a shard that selects no package exits 1, and input whose
# last line has no newline selects the same packages.
#
# Run by `make check-workspace-script`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script="$here/shard_packages.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
	echo "shard_packages_test: FAIL: $*" >&2
	exit 1
}

m=github.com/jeremyhahn/go-quicbaas
it=$m/test/integration
printf '%s\n' \
	"$it/api/grpc" \
	"$it/api/rest" \
	"$it/auth" \
	"$it/cli" \
	"$it/cluster" \
	"$it/iam" \
	"$it/iamx" \
	"$it/scheduler" \
	"$it/storage/object" \
	"$m/cmd/quicbaasd" >"$work/pkgs"

# expect SHARD WANT...: the shard prints exactly WANT, in input order.
expect() {
	shard=$1
	shift
	if [ $# -gt 0 ]; then
		printf '%s\n' "$@" >"$work/want"
	else
		: >"$work/want"
	fi
	sh "$script" "$shard" <"$work/pkgs" >"$work/got.$shard" ||
		fail "shard '$shard' exited $?"
	cmp -s "$work/want" "$work/got.$shard" ||
		fail "shard '$shard' printed:
$(cat "$work/got.$shard")
want:
$(cat "$work/want")"
}

# (i) Each shard's exact output.
expect cli "$it/cli"
expect iam "$it/iam"
expect core "$it/api/grpc" "$it/auth" "$it/cluster" "$it/scheduler"
expect rest "$it/api/rest" "$it/iamx" "$it/storage/object" "$m/cmd/quicbaasd"

# (ii) --list names the shards, and together they partition the list.
[ "$(sh "$script" --list)" = 'cli iam core rest' ] ||
	fail "--list printed '$(sh "$script" --list)'"
: >"$work/all"
for s in $(sh "$script" --list); do
	cat "$work/got.$s" >>"$work/all"
done
sort "$work/all" >"$work/all.sorted"
sort "$work/pkgs" >"$work/pkgs.sorted"
cmp -s "$work/all.sorted" "$work/pkgs.sorted" ||
	fail "the shards do not partition the package list"

# (iii) An empty shard prints every package unchanged.
sh "$script" '' <"$work/pkgs" >"$work/got.empty" || fail "empty shard exited $?"
cmp -s "$work/pkgs" "$work/got.empty" || fail "empty shard changed the list"

# (iv) An unknown shard exits 2 and names the valid shards.
rc=0
sh "$script" nosuch <"$work/pkgs" >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 2 ] || fail "unknown shard exited $rc, want 2"
case "$(cat "$work/err")" in
*'cli iam core rest'*) ;;
*) fail "unknown shard message does not name the shards: $(cat "$work/err")" ;;
esac

# (v) A shard that selects no package exits 1.
rc=0
printf '%s\n' "$it/api/rest" | sh "$script" cli >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 1 ] || fail "empty selection exited $rc, want 1"

# (vi) Input whose last line has no newline: every shard still selects its
# packages, including the last one, and the empty shard keeps it.
printf '%s\n' "$it/api/grpc" "$it/api/rest" "$it/iam" >"$work/pkgs.nonl"
printf '%s' "$it/cli" >>"$work/pkgs.nonl"
nonl() {
	shard=$1
	want=$2
	got=$(sh "$script" "$shard" <"$work/pkgs.nonl") ||
		fail "no-trailing-newline: shard '$shard' exited $?"
	[ "$got" = "$want" ] ||
		fail "no-trailing-newline: shard '$shard' printed '$got', want '$want'"
}
nonl cli "$it/cli"
nonl iam "$it/iam"
nonl core "$it/api/grpc"
nonl rest "$it/api/rest"
nonl '' "$it/api/grpc
$it/api/rest
$it/iam
$it/cli"
for s in cli iam core rest; do
	printf '%s' "$(sh "$script" '' <"$work/pkgs")" | sh "$script" "$s" >"$work/got.nonl.$s" ||
		fail "no-trailing-newline full list: shard '$s' exited $?"
	cmp -s "$work/got.$s" "$work/got.nonl.$s" ||
		fail "no-trailing-newline full list: shard '$s' printed a different selection"
done

# (vii) No argument prints usage and exits 2.
rc=0
sh "$script" </dev/null >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 2 ] || fail "no argument exited $rc, want 2"
case "$(cat "$work/err")" in
*usage*) ;;
*) fail "no argument printed no usage: $(cat "$work/err")" ;;
esac

echo "shard_packages_test: ok"
