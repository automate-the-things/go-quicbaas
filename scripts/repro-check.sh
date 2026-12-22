#!/bin/sh
# scripts/repro-check.sh: build one commit twice on this machine and compare
# (SPEC row reproducible-builds, docs/plans/3809.md).
#
#   usage: scripts/repro-check.sh [<commit>]      (default: HEAD)
#
# Each leg exports the commit with git archive into its own directory and
# runs that export's scripts/repro-leg.sh; scripts/repro-compare.sh then
# compares the two legs' assets and scans both for each leg's builder
# identity. Leg B differs from leg A in checkout path and depth, umask (077),
# time zone, locale and an inherited GOFLAGS. Building from exports, not the
# working tree, makes both legs the commit's: an uncommitted change reaches
# neither. CI runs the legs in separate jobs on separate runners instead.
#
# Environment: REPRO_TARGETS and RELEASE_BUILD_CMDS pass to both legs
# (default: every release target, both commands).
#
# Exit status: 0 when the legs are identical and leak no builder, 1 when the
# comparison names a file or a leg fails to build, 2 on a usage error.
set -eu

die() {
	echo "repro-check: $*" >&2
	exit 2
}

[ "$#" -le 1 ] || die "usage: repro-check.sh [<commit>]"
root=$(cd "$(dirname "$0")/.." && pwd)
commit=$(git -C "$root" rev-parse --verify --quiet "${1:-HEAD}^{commit}") ||
	die "${1:-HEAD} is not a commit of $root"
epoch=$(git -C "$root" log -1 --format=%ct "$commit") || die "git log of $commit failed"

work=$(mktemp -d) || die "cannot create a temporary directory"
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT TERM

# The commit's tree, archived once (a file, not a pipe, so a failed archive
# is not read as an empty tree) and extracted into each leg's directory.
git -C "$root" archive --format=tar -o "$work/src.tar" "$commit" || die "git archive of $commit failed"
export_commit() {
	mkdir -p "$1"
	tar -xf "$work/src.tar" -C "$1" || die "cannot extract $commit into $1"
}

export GIT_COMMIT="$commit" SOURCE_DATE_EPOCH="$epoch"

export_commit "$work/a/src"
if ! (cd "$work/a/src" && sh scripts/repro-leg.sh "$work/a/out" "$work/a/identity"); then
	echo "repro-check: leg A failed to build $commit" >&2
	exit 1
fi

export_commit "$work/leg-b/another/checkout"
if ! (cd "$work/leg-b/another/checkout" && umask 077 &&
	TZ=Pacific/Kiritimati LC_ALL=C GOFLAGS=-tags=netgo \
		sh scripts/repro-leg.sh "$work/leg-b/out" "$work/leg-b/identity"); then
	echo "repro-check: leg B failed to build $commit" >&2
	exit 1
fi

rc=0
sh "$root/scripts/repro-compare.sh" --forbid-file "$work/a/identity" --forbid-file "$work/leg-b/identity" \
	"$work/a/out" "$work/leg-b/out" || rc=$?
case $rc in
0) echo "repro-check: two builds of $commit are identical" ;;
1) echo "repro-check: two builds of $commit differ (named above)" >&2 ;;
*) echo "repro-check: the comparison could not run (exit $rc)" >&2 ;;
esac
exit "$rc"
