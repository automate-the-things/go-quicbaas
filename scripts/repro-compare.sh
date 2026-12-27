#!/bin/sh
# scripts/repro-compare.sh: compare two builds of one commit (SPEC row
# reproducible-builds, docs/plans/3809.md slice 2).
#
# Usage:
#   scripts/repro-compare.sh [--forbid STRING]... [--forbid-file FILE]... <dir-a> <dir-b>
#
# <dir-a> and <dir-b> hold the assets of two builds of one commit, built in
# separate jobs. The script fails when:
#   - a file of <dir-a> is missing from <dir-b>       ("missing from <dir-b>: <file>")
#   - <dir-b> holds a file <dir-a> does not            ("extra in <dir-b>: <file>")
#   - a file is in both but its bytes differ           ("differs: <file>")
#   - an entry is not a regular file or directory      ("not a regular file: <dir>/<file>")
#   - a file of either build holds a forbidden string  ("leaks <string>: <dir>/<file>")
# and names every such file, not only the first. The forbidden strings are
# what a released binary must never hold (SPEC row reproducible-builds): the
# checkout path, $HOME, the user name and the host name of each job that built
# the assets. The comparison job runs on another runner than the builds, so
# each build job records its own values (one per line) and passes them in
# with --forbid-file; --forbid adds one string.
#
# Exit status: 0 when the two builds are identical and leak nothing, 1 when
# any file is named above, 2 on a usage error. Every input the comparison
# cannot stand on is refused with 2 rather than passed: a missing directory,
# both arguments naming one directory, a build with no files, no forbidden
# string at all, and a forbidden string that is empty, shorter than four
# characters (it would match by chance) or read from an empty line.
set -eu

die() {
	echo "repro-compare: $*" >&2
	exit 2
}

usage() {
	die "usage: repro-compare.sh [--forbid STRING]... [--forbid-file FILE]... <dir-a> <dir-b>"
}

tmp=$(mktemp -d) || die "cannot create a temporary directory"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 130' INT TERM
: >"$tmp/forbid"

add_forbid() {
	case $1 in
	'') die "a forbidden string is empty${2:+ ($2)}" ;;
	*'
'*) die "a forbidden string holds a newline${2:+ ($2)}" ;;
	esac
	[ "${#1}" -ge 4 ] || die "forbidden string '$1' is shorter than four characters${2:+ ($2)}"
	printf '%s\n' "$1" >>"$tmp/forbid"
}

add_forbid_file() {
	[ -f "$1" ] && [ -r "$1" ] || die "cannot read forbid file $1"
	n=0
	while IFS= read -r line || [ -n "$line" ]; do
		n=$((n + 1))
		add_forbid "$line" "$1 line $n"
	done <"$1"
	[ "$n" -gt 0 ] || die "forbid file $1 holds no string"
}

while [ $# -gt 0 ]; do
	case $1 in
	--forbid)
		[ $# -ge 2 ] || usage
		add_forbid "$2"
		shift 2
		;;
	--forbid-file)
		[ $# -ge 2 ] || usage
		add_forbid_file "$2"
		shift 2
		;;
	--)
		shift
		break
		;;
	-*) die "unknown option $1" ;;
	*) break ;;
	esac
done
[ $# -eq 2 ] || usage
a=$1
b=$2
[ -d "$a" ] || die "$a is not a directory"
[ -d "$b" ] || die "$b is not a directory"
[ "$(cd "$a" && pwd -P)" != "$(cd "$b" && pwd -P)" ] || die "$a and $b are one directory"
[ -s "$tmp/forbid" ] || die "no forbidden string: pass each build's path, \$HOME, user and host with --forbid or --forbid-file"

# list <dir> <out>: the regular files under <dir>, relative, in byte order.
list() {
	(cd "$1" && find . -type f -print) | sed 's|^\./||' | LC_ALL=C sort >"$2"
}
list "$a" "$tmp/a"
list "$b" "$tmp/b"
[ -s "$tmp/a" ] || die "$a holds no file"
[ -s "$tmp/b" ] || die "$b holds no file"

problems=0
fail() {
	echo "$*"
	problems=$((problems + 1))
}

for d in "$a" "$b"; do
	(cd "$d" && find . ! -type f ! -type d -print) | sed 's|^\./||' | LC_ALL=C sort >"$tmp/odd"
	while IFS= read -r f; do
		fail "not a regular file: $d/$f"
	done <"$tmp/odd"
done

LC_ALL=C comm -23 "$tmp/a" "$tmp/b" >"$tmp/missing"
while IFS= read -r f; do
	fail "missing from $b: $f"
done <"$tmp/missing"

LC_ALL=C comm -13 "$tmp/a" "$tmp/b" >"$tmp/extra"
while IFS= read -r f; do
	fail "extra in $b: $f"
done <"$tmp/extra"

LC_ALL=C comm -12 "$tmp/a" "$tmp/b" >"$tmp/common"
same=0
while IFS= read -r f; do
	if cmp -s "$a/$f" "$b/$f"; then
		same=$((same + 1))
	else
		fail "differs: $f"
	fi
done <"$tmp/common"

for d in "$a" "$b"; do
	if [ "$d" = "$a" ]; then lst=$tmp/a; else lst=$tmp/b; fi
	while IFS= read -r f; do
		while IFS= read -r s; do
			if grep -aqF -e "$s" -- "$d/$f"; then
				fail "leaks $s: $d/$f"
			fi
		done <"$tmp/forbid"
	done <"$lst"
done

if [ "$problems" -gt 0 ]; then
	echo "repro-compare: FAIL: $problems problem(s) between $a and $b" >&2
	exit 1
fi
echo "repro-compare: ok: $same file(s) identical in $a and $b, no builder string in any"
