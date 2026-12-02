#!/bin/sh
# shard_packages.sh selects the integration packages one CI shard runs.
#
#   shard_packages.sh SHARD          read package import paths on stdin, one per
#                                    line (the last line may lack its newline),
#                                    and print the ones shard SHARD runs
#   shard_packages.sh --list         print the shard names, in order
#   shard_packages.sh --flags SHARD  print the shard's extra go test flags on
#                                    one line (an empty line when it has none)
#
# The shards split the suite so each fits its own job limit (#3002):
#   cli1     the package ending /test/integration/cli, only the top-level
#            tests matching $CLI1_TESTS (go test -run)
#   cli2     the same cli package, every other top-level test (go test -skip);
#            cli1 and cli2 share the package and split it by test name
#   iam      the package ending /test/integration/iam
#   core     the packages ending /test/integration/cluster, /api/grpc, /auth
#            and /scheduler
#   secrets  the package ending /test/integration/secrets
#   rest2    the packages named in in_shard's rest2 list (about half of the
#            remaining time, measured in queue run 46901807716)
#   rest1    every other package: the catch-all, where a new package lands
#
# An empty SHARD prints every package unchanged (the whole suite) and has no
# extra flags. An unknown shard and a missing argument exit 2. A shard that
# selects no package exits 1: a renamed package must not leave a green shard
# that ran nothing.
#
# Run by the integration-test service (docker-compose.integration.yml) with
# QUICBAAS_TEST_SHARD; tested by shard_packages_test.sh and
# test/buildgates/ci_integration_partition_test.go.
set -eu

SHARDS='cli1 cli2 iam core secrets rest1 rest2'

# CLI1_TESTS selects cli1's top-level cli tests; cli2 skips exactly these.
CLI1_TESTS='^(TestCredential|TestBarrier|TestAgentAccount)'

usage() {
	echo "usage: shard_packages.sh SHARD < packages | shard_packages.sh --list | shard_packages.sh --flags SHARD" >&2
	echo "shards: $SHARDS (empty: every package)" >&2
}

unknown() {
	echo "shard_packages.sh: unknown shard '$1'; valid shards: $SHARDS" >&2
	exit 2
}

if [ $# -lt 1 ]; then
	usage
	exit 2
fi

shard=$1

if [ "$shard" = --list ]; then
	echo "$SHARDS"
	exit 0
fi

if [ "$shard" = --flags ]; then
	if [ $# -lt 2 ]; then
		usage
		exit 2
	fi
	case "$2" in
	cli1) echo "-run=$CLI1_TESTS" ;;
	cli2) echo "-skip=$CLI1_TESTS" ;;
	'' | iam | core | secrets | rest1 | rest2) echo ;;
	*) unknown "$2" ;;
	esac
	exit 0
fi

# in_shard PKG SHARD exits 0 when shard SHARD runs package PKG.
in_shard() {
	case "$1" in
	*/test/integration/cli) owners='cli1 cli2' ;;
	*/test/integration/cluster | */test/integration/api/grpc | \
		*/test/integration/auth | */test/integration/scheduler) owners=core ;;
	*/test/integration/iam) owners=iam ;;
	*/test/integration/secrets) owners=secrets ;;
	*/test/integration/api/rest | */test/integration/batch | \
		*/test/integration/certfixture/cmd | */test/integration/dek | \
		*/test/integration/durability | */test/integration/embedded | \
		*/test/integration/helpers | */test/integration/kms | \
		*/test/integration/lifecycle | */test/integration/placement | \
		*/test/integration/routing | */test/integration/server | \
		*/test/integration/session_attach | */test/integration/storage/object | \
		*/test/integration/transactions | */test/integration/vector | \
		*/test/integration/vector/grpcauthz | */test/integration/workerimage) owners=rest2 ;;
	*) owners=rest1 ;;
	esac
	for o in $owners; do
		[ "$o" = "$2" ] && return 0
	done
	return 1
}

case "$shard" in
'')
	while IFS= read -r pkg || [ -n "$pkg" ]; do
		[ -n "$pkg" ] || continue
		echo "$pkg"
	done
	exit 0
	;;
cli1 | cli2 | iam | core | secrets | rest1 | rest2) ;;
*) unknown "$shard" ;;
esac

selected=0
while IFS= read -r pkg || [ -n "$pkg" ]; do
	[ -n "$pkg" ] || continue
	if in_shard "$pkg" "$shard"; then
		echo "$pkg"
		selected=$((selected + 1))
	fi
done

if [ "$selected" -eq 0 ]; then
	echo "shard_packages.sh: shard '$shard' selects no package; a renamed package must not leave a shard that runs nothing" >&2
	exit 1
fi
