#!/bin/sh
# lint-scope_test.sh proves scripts/lint-scope.sh prints the directories a
# scoped lint or vet runs (make lint-go LINT_BASE=, make vet VET_BASE=): the
# changed packages and their direct importers under every tag set it is given,
# nothing on a docs-only change, and ALL on a change every package depends on
# or when the package list fails. It runs the script on a temporary two-module
# repository.
#
# Usage: scripts/lint-scope_test.sh (make check-feature-map runs it).
set -eu

# The child make must not inherit the parent's jobserver or flags.
unset MAKEFLAGS MFLAGS MAKELEVEL

root=$(git rev-parse --show-toplevel)
failures=0

fail() {
	echo "FAIL: $*"
	failures=$((failures + 1))
}

tree=$(mktemp -d)
trap 'rm -rf "$tree"' EXIT

# tgit runs git in the temporary repository, never with the caller's config.
tgit() {
	GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -C "$tree" "$@"
}

# commit records every change in the temporary repository and prints its id.
commit() {
	tgit add -A
	tgit -c user.name=test -c user.email=test@example.invalid \
		-c commit.gpgsign=false commit -q -m "$1"
	tgit rev-parse HEAD
}

# gofile PATH PACKAGE [IMPORT...] writes a Go file importing each IMPORT.
gofile() {
	f=$tree/$1
	mkdir -p "${f%/*}"
	{
		echo "package $2"
		shift 2
		for i in "$@"; do
			echo "import _ \"$i\""
		done
	} >"$f"
}

# scope BASE TIP WANT [TAGS...] checks lint-scope.sh prints exactly WANT.
scope() {
	b=$1 t=$2 want=$3
	shift 3
	got=$(cd "$tree" && GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
		GOFLAGS=-mod=mod GOWORK=off GOTOOLCHAIN=local GOPROXY=off \
		sh scripts/lint-scope.sh "$b" "$t" "$@" 2>/dev/null) || got="exit $?"
	if [ "$got" != "$want" ]; then
		fail "lint-scope $b $t $*: got '$got', want '$want'"
	fi
}

tgit init -q
mkdir -p "$tree/scripts" "$tree/docs" "$tree/sdk/go"
cp "$root/scripts/lint-scope.sh" "$root/scripts/touched-packages.sh" "$tree/scripts/"
printf '%s\n' 'module example.com/m' '' 'go 1.21' '' \
	'require example.com/m/sdk/go v0.0.0' '' \
	'replace example.com/m/sdk/go => ./sdk/go' >"$tree/go.mod"
printf '%s\n' 'module example.com/m/sdk/go' '' 'go 1.21' >"$tree/sdk/go/go.mod"
printf 'all:\n' >"$tree/Makefile"
printf 'x:\n' >"$tree/tool.mk"
printf 'version: "2"\n' >"$tree/.golangci.yml"
echo x >"$tree/LICENSE"
echo x >"$tree/README.md"
echo x >"$tree/docs/x.md"
gofile pkg/a/a.go a
gofile pkg/b/b.go b example.com/m/pkg/a
gofile pkg/c/c.go c example.com/m/pkg/b
gofile pkg/d/d_test.go d_test example.com/m/pkg/a
gofile pkg/f/f.go f example.com/m/sdk/go/client/k
gofile sdk/go/client/k/k.go k
gofile root.go m
# pkg/t imports pkg/a only under the desktop tag.
mkdir -p "$tree/pkg/t"
printf '%s\n' '//go:build desktop' '' 'package t' '' 'import _ "example.com/m/pkg/a"' >"$tree/pkg/t/t.go"
gofile pkg/t/t_other.go t
prev=$(commit base)

# step FILE WANT [TAGS...] changes FILE, commits and checks the output is WANT.
step() {
	file=$1 want=$2
	shift 2
	echo "// $prev" >>"$tree/$file"
	next=$(commit "$file")
	scope "$prev" "$next" "$want" "$@"
	prev=$next
}

# One package: the package and its direct importers (test imports included),
# not the importers of its importers.
step pkg/a/a.go "./pkg/a
./pkg/b
./pkg/d" ""
# Every tag set's importers: pkg/t imports pkg/a under desktop alone.
step pkg/a/a.go "./pkg/a
./pkg/b
./pkg/d
./pkg/t" "" desktop
step pkg/c/c.go ./pkg/c "" desktop

# A package list that fails (TIP not checked out) is ALL, not nothing.
scope "$prev~2" "$prev~1" ALL ""
# The SDK module is not printed; its importers in the main module are.
step sdk/go/client/k/k.go ./pkg/f ""
# Docs only: nothing.
step docs/x.md '' ""
step README.md '' ""
# A change every package depends on: ALL.
step go.mod ALL ""
step sdk/go/go.mod ALL ""
step Makefile ALL ""
step tool.mk ALL ""
step .golangci.yml ALL ""
step LICENSE ALL ""
step root.go ALL ""

# A package that fails to load: ALL rather than a partial scope.
mkdir -p "$tree/pkg/m"
cp "$root/scripts/testdata/touched-packages/malformed.go.txt" "$tree/pkg/m/m.go"
prev=$(commit "malformed pkg/m")
step pkg/a/a.go ALL ""

# A bad revision is a usage error.
scope nosuchrev "$prev" "exit 2" ""

if [ "$failures" -ne 0 ]; then
	echo "lint-scope_test.sh: $failures failure(s)"
	exit 1
fi
echo "lint-scope_test.sh: ok"
