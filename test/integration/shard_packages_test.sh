#!/bin/sh
# shard_packages_test.sh runs shard_packages.sh against a fixed package list:
# each shard prints exactly its packages, the package shards and any one
# shard of each file-split package together partition the list (the cli
# package runs in each of cli-1 to cli-7, iam in iam-1 and iam-2, secrets in
# secrets-1 and secrets-2, every other package in exactly one shard), --run
# prints each file-split shard's -run pattern, an empty shard prints every
# package, an unknown
# shard and a missing argument exit 2, a shard that selects no package exits 1,
# and input whose last line has no newline selects the same packages.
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
	"$it/kms" \
	"$it/scheduler" \
	"$it/multiprotocol" \
	"$it/orchestration" \
	"$it/secrets" \
	"$it/secrets-resolver" \
	"$it/storage/object" \
	"$it/vector/grpcauthz" \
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

# (i) Each shard's exact output. vector/grpcauthz is in rest2-3 by its own
# exact pattern; secrets-resolver is not in secrets-N, and iamx is not in
# iam-N: both land in rest1-2, the catch-all.
for s in cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7; do
	expect "$s" "$it/cli"
done
expect iam-1 "$it/iam"
expect iam-2 "$it/iam"
expect core-1 "$it/cluster"
expect core-2 "$it/api/grpc" "$it/auth" "$it/scheduler"
expect secrets-1 "$it/secrets"
expect secrets-2 "$it/secrets"
expect rest1-1 "$it/orchestration"
expect rest1-2 "$it/iamx" "$it/secrets-resolver" "$m/cmd/quicbaasd"
expect rest2-1 "$it/api/rest" "$it/multiprotocol"
expect rest2-2 "$it/kms" "$it/storage/object"
expect rest2-3 "$it/vector/grpcauthz"

# (ii) --list names the shards, and together they partition the list.
want_list='cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7 iam-1 iam-2 core-1 core-2 secrets-1 secrets-2 rest1-1 rest1-2 rest2-1 rest2-2 rest2-3'
[ "$(sh "$script" --list)" = "$want_list" ] ||
	fail "--list printed '$(sh "$script" --list)'"
: >"$work/all"
# The shards of a file-split package all select that package and split it
# by test, so the package shards plus one shard of each file-split package
# partition the list.
for s in cli-1 iam-1 core-1 core-2 secrets-1 rest1-1 rest1-2 rest2-1 rest2-2 rest2-3; do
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
*"$want_list"*) ;;
*) fail "unknown shard message does not name the shards: $(cat "$work/err")" ;;
esac

# (v) A shard that selects no package exits 1.
rc=0
printf '%s\n' "$it/api/rest" | sh "$script" cli-1 >/dev/null 2>&1 || rc=$?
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
nonl cli-1 "$it/cli"
nonl cli-3 "$it/cli"
nonl iam-2 "$it/iam"
nonl core-2 "$it/api/grpc"
nonl rest2-1 "$it/api/rest"
nonl '' "$it/api/grpc
$it/api/rest
$it/iam
$it/cli"
for s in $(sh "$script" --list); do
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

# (viii) The old unsplit shards are gone: each is unknown and exits 2.
for s in cli iam core secrets rest1 rest2; do
	rc=0
	sh "$script" "$s" <"$work/pkgs" >/dev/null 2>&1 || rc=$?
	[ "$rc" -eq 2 ] || fail "shard '$s' exited $rc, want 2"
done

# (ix) --run: the package shards and the empty shard print nothing, each
# file-split shard prints one ^(Test...|...)$ line, and an unknown shard
# exits 2.
for s in core-1 core-2 rest1-1 rest1-2 rest2-1 rest2-2 rest2-3 ''; do
	got=$(sh "$script" --run "$s") || fail "--run '$s' exited $?"
	[ -z "$got" ] || fail "--run '$s' printed '$got', want nothing"
done
for s in cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7 iam-1 iam-2 secrets-1 secrets-2; do
	sh "$script" --run "$s" >"$work/run.$s" || fail "--run $s exited $?"
	[ "$(wc -l <"$work/run.$s")" -eq 1 ] || fail "--run $s printed more than one line"
	case "$(cat "$work/run.$s")" in
	'^(Test'*')$') ;;
	*) fail "--run $s printed '$(cat "$work/run.$s")', want ^(Test...)\$" ;;
	esac
done
rc=0
sh "$script" --run nope >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "--run nope exited $rc, want 2"

# (x) --run reads the files next to the script: a listed file that is missing
# exits 1, and a cli shard whose files hold no Test func exits 1.
mkdir "$work/fx" "$work/fx/cli"
cp "$script" "$work/fx/shard_packages.sh"
rc=0
sh "$work/fx/shard_packages.sh" --run cli-2 >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 1 ] || fail "--run with a missing cli file exited $rc, want 1"
case "$(cat "$work/err")" in
*account_test.go*) ;;
*) fail "--run with a missing cli file does not name it: $(cat "$work/err")" ;;
esac
for f in account_test.go ceremony_test.go kms_test.go orchestrator_test.go \
	scheduler_test.go vector_test.go; do
	printf 'package cli\n\nfunc helper() {}\n' >"$work/fx/cli/$f"
done
rc=0
sh "$work/fx/shard_packages.sh" --run cli-2 >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 1 ] || fail "--run with no Test func exited $rc, want 1"
printf 'package cli\n\nfunc TestFixture(t *testing.T) {\n}\n' >>"$work/fx/cli/kms_test.go"
[ "$(sh "$work/fx/shard_packages.sh" --run cli-2)" = '^(TestFixture)$' ] ||
	fail "--run fixture printed '$(sh "$work/fx/shard_packages.sh" --run cli-2)'"

# (xi) --files prints a file-split shard's files one per line and nothing
# for the package shards, an unknown shard exits 2, and --excluded prints
# exactly the cli files no shard runs.
[ "$(sh "$script" --files cli-1 | sed -n 1p)" = backup_test.go ] ||
	fail "--files cli-1 printed '$(sh "$script" --files cli-1 | sed -n 1p)' first, want backup_test.go"
[ "$(sh "$script" --files iam-1 | sed -n 1p)" = admin_assignment_retry_test.go ] ||
	fail "--files iam-1 printed '$(sh "$script" --files iam-1 | sed -n 1p)' first, want admin_assignment_retry_test.go"
[ "$(sh "$script" --files secrets-2 | sed -n 1p)" = multiprotocol_test.go ] ||
	fail "--files secrets-2 printed '$(sh "$script" --files secrets-2 | sed -n 1p)' first, want multiprotocol_test.go"
got=$(sh "$script" --files core-1) || fail "--files core-1 exited $?"
[ -z "$got" ] || fail "--files core-1 printed '$got', want nothing"
rc=0
sh "$script" --files nope >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "--files nope exited $rc, want 2"
[ "$(sh "$script" --excluded)" = 'embedding_test.go
ollama_test.go
orchestrator_inference_ollama_test.go' ] ||
	fail "--excluded printed '$(sh "$script" --excluded)'"

echo "shard_packages_test: ok"
