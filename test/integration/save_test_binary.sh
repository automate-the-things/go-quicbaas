#!/bin/sh
# save_test_binary.sh BINARY [ARG...] keeps a linked test binary instead of
# running it. run_packages.sh gives it to go test as -exec, so go test calls it
# in the package's directory with the binary and its -test.* arguments.
#
# The record is the directory .test-binary below
# $QUICBAAS_TEST_BINARY_DIR<the package's directory>, so two packages whose
# binaries have the same name have a record each. It holds the binary under its
# own name, and the files
#   args  the arguments, one per line
#   path  the PATH go test gives the tests
#   name  the binary's name, written last: a record without it is not complete
set -eu

[ $# -ge 1 ] || {
	echo "usage: QUICBAAS_TEST_BINARY_DIR=DIR save_test_binary.sh BINARY [ARG...]" >&2
	exit 2
}
binary=$1
shift
record=${QUICBAAS_TEST_BINARY_DIR:?}$(pwd)/.test-binary
name=${binary##*/}

mkdir -p "$record"
cp "$binary" "$record/${name:?}"
for arg in "$@"; do
	printf '%s\n' "$arg"
done >"$record/args"
printf '%s\n' "$PATH" >"$record/path"
printf '%s\n' "$name" >"$record/name"
