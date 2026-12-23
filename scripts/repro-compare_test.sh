#!/usr/bin/env bash
# scripts/repro-compare_test.sh: proves scripts/repro-compare.sh (SPEC row
# reproducible-builds, docs/plans/3809.md slice 2). Run by
# `make check-repro-compare`, part of TEST_CHECKS.
#
# Identical builds pass; a changed byte, a missing file and an extra file each
# fail naming the file, and every differing file is named in one run; a file
# holding a builder's checkout path, user or host name fails naming the file
# even when both builds hold it alike; every input the comparison cannot stand
# on is refused with status 2.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
cmpsh=$here/repro-compare.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
bad() {
	echo "FAIL: $*" >&2
	failures=$((failures + 1))
}

# run <args...>: runs the script, leaving its status in $rc and its combined
# output in $out.
run() {
	set +e
	out=$(sh "$cmpsh" "$@" 2>&1)
	rc=$?
	set -e
}

expect_rc() { # <want> <case>
	if [ "$rc" -ne "$1" ]; then
		bad "$2: exit $rc, want $1; output: $out"
	fi
}

expect_line() { # <line> <case>
	if ! grep -qxF -- "$1" <<<"$out"; then
		bad "$2: no line '$1'; output: $out"
	fi
}

expect_no() { # <text> <case>
	if grep -qF -- "$1" <<<"$out"; then
		bad "$2: output names '$1'; output: $out"
	fi
}

# fixture <dir>: one build's assets, binaries with bytes no text tool would
# keep, a sub-directory and a name with a space.
fixture() {
	mkdir -p "$1/sdk"
	printf '\177ELF\000\001\002quicbaasd body\000\377' >"$1/quicbaasd-1.0.0-linux-amd64"
	printf '\177ELF\000\003\004quicbaas body\000\376' >"$1/quicbaas-1.0.0-linux-amd64"
	printf 'abc  quicbaasd-1.0.0-linux-amd64\n' >"$1/quicbaasd-1.0.0-linux-amd64.sha256"
	printf 'tgz\000bytes' >"$1/sdk/quicbaas-sdk 1.0.0.tgz"
}

fresh() { # <name>: two identical builds under $work/<name>/{a,b}
	rm -rf "${work:?}/$1"
	fixture "$work/$1/a"
	fixture "$work/$1/b"
	A=$work/$1/a
	B=$work/$1/b
}

F=(--forbid /home/builder-a/src)

# --- refusals: status 2, never a pass -------------------------------------
fresh refuse
run
expect_rc 2 "no arguments"
run "${F[@]}" "$A"
expect_rc 2 "one directory"
run "${F[@]}" "$A" "$B" "$work/third"
expect_rc 2 "three directories"
run "${F[@]}" "$A" "$work/nope"
expect_rc 2 "missing directory"
expect_line "repro-compare: $work/nope is not a directory" "missing directory"
run "${F[@]}" "$A" "$A/../a"
expect_rc 2 "one directory twice"
mkdir -p "$work/empty"
run "${F[@]}" "$work/empty" "$B"
expect_rc 2 "empty build a"
expect_line "repro-compare: $work/empty holds no file" "empty build a"
run "${F[@]}" "$A" "$work/empty"
expect_rc 2 "empty build b"
run "$A" "$B"
expect_rc 2 "no forbidden string"
run --forbid '' "$A" "$B"
expect_rc 2 "empty forbidden string"
run --forbid abc "$A" "$B"
expect_rc 2 "short forbidden string"
run --forbid "$(printf 'host\nname')" "$A" "$B"
expect_rc 2 "forbidden string with a newline"
run --forbid "$A" "$B"
expect_rc 2 "--forbid eats a directory, leaving one"
run --forbid-file "$work/nope.txt" "$A" "$B"
expect_rc 2 "unreadable forbid file"
: >"$work/empty.txt"
# With another string passed, only the empty file itself can be the refusal.
run "${F[@]}" --forbid-file "$work/empty.txt" "$A" "$B"
expect_rc 2 "empty forbid file"
expect_line "repro-compare: forbid file $work/empty.txt holds no string" "empty forbid file"
printf '/home/builder-a\n\nbuilder-a\n' >"$work/gap.txt"
run --forbid-file "$work/gap.txt" "$A" "$B"
expect_rc 2 "forbid file with an empty line"
expect_line "repro-compare: a forbidden string is empty ($work/gap.txt line 2)" "forbid file with an empty line"
run --frobnicate "$A" "$B"
expect_rc 2 "unknown option"

# --- identical builds pass ----------------------------------------------
fresh same
run "${F[@]}" "$A" "$B"
expect_rc 0 "identical builds"
expect_line "repro-compare: ok: 4 file(s) identical in $A and $B, no builder string in any" "identical builds"

# --- one changed byte fails naming that file only -----------------------
fresh byte
printf '\177ELF\000\001\002quicbaasd bodY\000\377' >"$B/quicbaasd-1.0.0-linux-amd64"
run "${F[@]}" "$A" "$B"
expect_rc 1 "changed byte"
expect_line "differs: quicbaasd-1.0.0-linux-amd64" "changed byte"
expect_no "quicbaas-1.0.0" "changed byte"
expect_no ".sha256" "changed byte"

# --- a missing file and an extra file each fail naming the file ---------
fresh missing
rm "$B/sdk/quicbaas-sdk 1.0.0.tgz"
run "${F[@]}" "$A" "$B"
expect_rc 1 "missing file"
expect_line "missing from $B: sdk/quicbaas-sdk 1.0.0.tgz" "missing file"

fresh extra
printf 'x' >"$B/quicbaasd-1.0.0-darwin-arm64"
run "${F[@]}" "$A" "$B"
expect_rc 1 "extra file"
expect_line "extra in $B: quicbaasd-1.0.0-darwin-arm64" "extra file"

# --- every problem is named in one run, not only the first --------------
fresh many
printf 'changed' >"$B/quicbaas-1.0.0-linux-amd64"
printf 'changed' >"$B/quicbaasd-1.0.0-linux-amd64.sha256"
rm "$B/quicbaasd-1.0.0-linux-amd64"
printf 'x' >"$B/sdk/extra.tgz"
run "${F[@]}" "$A" "$B"
expect_rc 1 "many problems"
expect_line "differs: quicbaas-1.0.0-linux-amd64" "many problems"
expect_line "differs: quicbaasd-1.0.0-linux-amd64.sha256" "many problems"
expect_line "missing from $B: quicbaasd-1.0.0-linux-amd64" "many problems"
expect_line "extra in $B: sdk/extra.tgz" "many problems"
expect_line "repro-compare: FAIL: 4 problem(s) between $A and $B" "many problems"

# --- a symlink is not an asset ------------------------------------------
fresh link
ln -s quicbaas-1.0.0-linux-amd64 "$B/quicbaas-latest"
run "${F[@]}" "$A" "$B"
expect_rc 1 "symlink"
expect_line "not a regular file: $B/quicbaas-latest" "symlink"

# --- a builder's path, user or host fails naming the file ---------------
# Both builds hold the string alike, so the bytes match: only the scan fails.
fresh path
printf '\177ELF\000/home/builder-a/src/cmd/quicbaasd/main.go\000' >"$A/quicbaasd-1.0.0-linux-amd64"
cp "$A/quicbaasd-1.0.0-linux-amd64" "$B/quicbaasd-1.0.0-linux-amd64"
run "${F[@]}" "$A" "$B"
expect_rc 1 "checkout path"
expect_line "leaks /home/builder-a/src: $A/quicbaasd-1.0.0-linux-amd64" "checkout path"
expect_line "leaks /home/builder-a/src: $B/quicbaasd-1.0.0-linux-amd64" "checkout path"
expect_no "differs:" "checkout path"
expect_no "quicbaas-1.0.0" "checkout path"

printf '/home/builder-a/src\n/home/builder-a\nbuilder-a\nrunner-host-a7\n' >"$work/leg-a.txt"
printf '/tmp/elsewhere/src\n/tmp/home-b\nbuilder-b\nrunner-host-b9' >"$work/leg-b.txt"

fresh user
printf '\177ELF\000built by builder-b\000' >"$A/quicbaas-1.0.0-linux-amd64"
cp "$A/quicbaas-1.0.0-linux-amd64" "$B/quicbaas-1.0.0-linux-amd64"
run --forbid-file "$work/leg-a.txt" --forbid-file "$work/leg-b.txt" "$A" "$B"
expect_rc 1 "user name (last line of a file with no trailing newline is read)"
expect_line "leaks builder-b: $A/quicbaas-1.0.0-linux-amd64" "user name"
expect_line "leaks builder-b: $B/quicbaas-1.0.0-linux-amd64" "user name"

fresh host
printf 'tgz\000runner-host-a7\000' >"$B/sdk/quicbaas-sdk 1.0.0.tgz"
run --forbid-file "$work/leg-a.txt" --forbid-file "$work/leg-b.txt" "$A" "$B"
expect_rc 1 "host name in one build"
expect_line "differs: sdk/quicbaas-sdk 1.0.0.tgz" "host name in one build"
expect_line "leaks runner-host-a7: $B/sdk/quicbaas-sdk 1.0.0.tgz" "host name in one build"
expect_no "leaks runner-host-a7: $A/" "host name in one build"

fresh extraleak
printf 'tgz\000runner-host-b9\000' >"$B/sdk/stray.tgz"
run --forbid-file "$work/leg-b.txt" "$A" "$B"
expect_rc 1 "leak in an extra file"
expect_line "extra in $B: sdk/stray.tgz" "leak in an extra file"
expect_line "leaks runner-host-b9: $B/sdk/stray.tgz" "leak in an extra file"

if [ "$failures" -gt 0 ]; then
	echo "repro-compare_test: $failures failure(s)" >&2
	exit 1
fi
echo "repro-compare_test: ok"
