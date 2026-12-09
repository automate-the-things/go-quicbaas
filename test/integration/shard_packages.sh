#!/bin/sh
# shard_packages.sh selects the integration packages one CI shard runs.
#
#   shard_packages.sh SHARD   read package import paths on stdin, one per line
#                             (the last line may lack its newline), and print
#                             the ones shard SHARD runs
#   shard_packages.sh --list  print the shard names, in order
#
# The shards split the suite by package so each fits its own job limit:
#   cli   the package ending /test/integration/cli
#   iam   the package ending /test/integration/iam
#   core  the packages ending /test/integration/cluster, /api/grpc, /auth and
#         /scheduler
#   rest  every other package
#
# An empty SHARD prints every package unchanged (the whole suite). An unknown
# shard and a missing argument exit 2. A shard that selects no package exits 1:
# a renamed package must not leave a green shard that ran nothing.
#
# Run by the integration-test service (docker-compose.integration.yml) with
# QUICBAAS_TEST_SHARD; tested by shard_packages_test.sh.
set -eu

SHARDS='cli iam core rest'

usage() {
	echo "usage: shard_packages.sh SHARD < packages | shard_packages.sh --list" >&2
	echo "shards: $SHARDS (empty: every package)" >&2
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

# shard_of prints the shard a package import path belongs to.
shard_of() {
	case "$1" in
	*/test/integration/cli) echo cli ;;
	*/test/integration/iam) echo iam ;;
	*/test/integration/cluster | */test/integration/api/grpc | \
		*/test/integration/auth | */test/integration/scheduler) echo core ;;
	*) echo rest ;;
	esac
}

case "$shard" in
'')
	while IFS= read -r pkg || [ -n "$pkg" ]; do
		[ -n "$pkg" ] || continue
		echo "$pkg"
	done
	exit 0
	;;
cli | iam | core | rest) ;;
*)
	echo "shard_packages.sh: unknown shard '$shard'; valid shards: $SHARDS" >&2
	exit 2
	;;
esac

selected=0
while IFS= read -r pkg || [ -n "$pkg" ]; do
	[ -n "$pkg" ] || continue
	if [ "$(shard_of "$pkg")" = "$shard" ]; then
		echo "$pkg"
		selected=$((selected + 1))
	fi
done

if [ "$selected" -eq 0 ]; then
	echo "shard_packages.sh: shard '$shard' selects no package; a renamed package must not leave a shard that runs nothing" >&2
	exit 1
fi
