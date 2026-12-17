#!/bin/sh
# lint-scope.sh: the package directories a scoped lint or vet runs for the
# change BASE..TIP (make lint-go LINT_BASE=, make vet VET_BASE=).
#
# Usage: scripts/lint-scope.sh BASE TIP [TAGS...]
#
# Each TAGS argument is one build-tag set the gate runs under; the importers
# of the changed packages are computed under every one of them and the union
# is printed. With no TAGS, scripts/touched-packages.sh's default (make's
# TEST_TAGS) is the one set. TIP must be checked out: the importers come from
# the working tree.
#
# It prints one of:
#   - nothing, when the change touches no Go package (a docs-only change);
#   - the single word ALL, when it changes go.mod, go.sum, go.work, a
#     .golangci config, a Makefile or *.mk, or any top-level file other than
#     *.md (a root .go file included), or when the package list itself fails;
#   - one `./dir` per line (`.` for the module root): the changed packages of
#     the main module and their direct importers, test imports included. The
#     Go SDK module (sdk/go) is never printed: `./...` of the main module, which
#     the full gate runs, does not reach it, but its importers in the main
#     module are printed.
set -euf

usage() {
	echo "usage: $0 BASE TIP [TAGS...]" >&2
	exit 2
}

[ $# -ge 2 ] || usage
base=$1
tip=$2
shift 2
cd "$(git rev-parse --show-toplevel)"
for rev in "$base" "$tip"; do
	case $rev in
	'' | -*) usage ;;
	esac
	git rev-parse --verify --quiet "$rev^{commit}" >/dev/null || usage
done

files=$(git -c core.quotePath=false diff --name-only --no-renames "$base" "$tip") || {
	echo "$0: git diff $base $tip failed" >&2
	exit 2
}
while IFS= read -r file; do
	[ -n "$file" ] || continue
	case $file in
	go.mod | go.sum | go.work | go.work.sum | */go.mod | */go.sum | \
		.golangci* | Makefile | */Makefile | *.mk)
		echo ALL
		exit 0
		;;
	*/* | *.md) ;;
	*)
		echo ALL
		exit 0
		;;
	esac
done <<EOF
$files
EOF

# all prints ALL for a package list that failed: a scope that cannot be
# computed runs the whole gate rather than less of it.
all() {
	echo "$0: the package list failed; the scope is ALL" >&2
	echo ALL
	exit 0
}

dirs=
if [ $# -eq 0 ]; then
	dirs=$(TOUCHED_FORMAT=dirs sh scripts/touched-packages.sh "$base" "$tip") || all
else
	for tags in "$@"; do
		out=$(TOUCHED_TAGS=$tags TOUCHED_FORMAT=dirs sh scripts/touched-packages.sh "$base" "$tip") || all
		dirs="$dirs
$out"
	done
fi

printf '%s\n' "$dirs" | LC_ALL=C sort -u | while IFS= read -r d; do
	case $d in
	'' | sdk/go | sdk/go/*) ;;
	.) echo . ;;
	*) echo "./$d" ;;
	esac
done
