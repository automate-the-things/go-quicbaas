#!/bin/sh
# scripts/repro-leg.sh: one leg of the double build (SPEC row
# reproducible-builds, docs/plans/3809.md).
#
#   usage: scripts/repro-leg.sh <outdir> <identity-file>
#
# Builds every release binary target of this checkout into <outdir> with
# scripts/release-build.sh (beside this script), then writes <identity-file>:
# the strings that would show this leg's builder in a released binary, one
# per line, for scripts/repro-compare.sh --forbid-file. Two legs of one
# commit, built in separate jobs, are compared with
#
#   scripts/repro-compare.sh --forbid-file a.id --forbid-file b.id a/ b/
#
# Environment:
#   REPRO_TARGETS  goos/goarch/variant triples to build (default: every
#                  release target, linux/amd64/standard linux/amd64/fips
#                  linux/arm64/standard linux/arm64/fips darwin/amd64/standard
#                  darwin/arm64/standard)
#   VERSION, GIT_COMMIT, SOURCE_DATE_EPOCH, RELEASE_BUILD_CMDS: passed to
#                  release-build.sh, which takes GIT_COMMIT and
#                  SOURCE_DATE_EPOCH from git when they are unset (a checkout
#                  with no .git, such as a git archive, must pass both).
#
# The identity holds what a build without -trimpath records for each file it
# compiles: the checkout's code directories ($root/cmd/, $root/pkg/, ...),
# $GOROOT/src/ and $GOMODCACHE/; then $HOME/ and the host name. Strings a
# binary holds by chance are left out, since every binary would then fail the
# scan: a $HOME of one path component (/tmp, /root), and a host name shorter
# than eight characters or named localhost. The bare user name is never
# written for the same reason ("runner", "agent" and the like are words in
# every quicbaasd). A $HOME/ or host name that a file of the checkout's cmd,
# pkg, internal, sdk or deployments directory holds is left out too: the
# source puts it in the binary whoever builds it (quicbaasd names
# /home/agent/.config/opencode as a sandbox mount target), so it says nothing
# of the builder. A user, host or home that reached a binary any other way
# differs between the two legs, and the byte comparison names the file.
set -eu

die() {
	echo "repro-leg: $*" >&2
	exit 2
}

[ "$#" -eq 2 ] || die "usage: repro-leg.sh <outdir> <identity-file>"
[ -n "$1" ] && [ -n "$2" ] || die "usage: repro-leg.sh <outdir> <identity-file>"
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)

mkdir -p "$1" || die "cannot create $1"
out=$(cd "$1" && pwd)
# Assets left from another run would be compared as this commit's.
[ -z "$(ls -A "$out")" ] || die "the output directory $1 is not empty"
iddir=$(dirname "$2")
[ -d "$iddir" ] || die "the identity file's directory $iddir does not exist"
id=$(cd "$iddir" && pwd)/$(basename "$2")
# The identity is not an asset: inside <outdir> it would be compared as one.
case $id in "$out"/*) die "the identity file $2 is inside the output directory $1" ;; esac

targets=${REPRO_TARGETS-linux/amd64/standard linux/amd64/fips linux/arm64/standard linux/arm64/fips darwin/amd64/standard darwin/arm64/standard}
[ -n "$targets" ] || die "REPRO_TARGETS is empty"
# split <target>: sets goos, goarch and variant, or refuses the target.
split() {
	case $1 in */*/*) ;; *) die "a target is goos/goarch/variant: $1" ;; esac
	goos=${1%%/*}
	rest=${1#*/}
	goarch=${rest%%/*}
	variant=${rest#*/}
	case $goos/$goarch/$variant in
	/* | */ | *//* | */*/*/*) die "a target is goos/goarch/variant: $1" ;;
	esac
}
n=0
for t in $targets; do
	split "$t"
	n=$((n + 1))
done
# A list of blanks gets past the check above and would build nothing.
[ "$n" -gt 0 ] || die "REPRO_TARGETS is empty"

for t in $targets; do
	split "$t"
	sh "$here/release-build.sh" "$out" "$goos" "$goarch" "$variant" ||
		die "release-build.sh $goos $goarch $variant failed (exit $?)"
done
# RELEASE_BUILD_CMDS of blanks builds no command: an empty output would
# compare identical with any other.
[ -n "$(ls -A "$out")" ] || die "no asset was built: RELEASE_BUILD_CMDS names no command"

# by_chance <string>: the checkout's own source holds <string>, so every
# binary built from it may hold it too. A grep error counts as not found,
# so the string is still scanned for.
by_chance() {
	for d in cmd pkg internal sdk deployments; do
		if [ -d "$root/$d" ] && grep -rqF -e "$1" -- "$root/$d" 2>/dev/null; then
			return 0
		fi
	done
	return 1
}

goroot=$(go env GOROOT) || die "go env GOROOT failed"
modcache=$(go env GOMODCACHE) || die "go env GOMODCACHE failed"
{
	for d in cmd pkg internal sdk; do
		if [ -d "$root/$d" ]; then printf '%s/%s/\n' "$root" "$d"; fi
	done
	printf '%s/src/\n' "$goroot"
	if [ -n "$modcache" ]; then printf '%s/\n' "$modcache"; fi
	home=${HOME:-}
	home=${home%/}
	case $home in
	/*/*) if ! by_chance "$home/"; then printf '%s/\n' "$home"; fi ;;
	esac
	host=$(uname -n 2>/dev/null || true)
	case $host in
	localhost*) ;;
	*) if [ "${#host}" -ge 8 ] && ! by_chance "$host"; then printf '%s\n' "$host"; fi ;;
	esac
} >"$id.tmp" || {
	rm -f "$id.tmp"
	die "cannot write $id"
}
mv "$id.tmp" "$id" || {
	rm -f "$id.tmp"
	die "cannot write $id"
}
echo "repro-leg: built $n target(s) into $out; builder identity in $id"
