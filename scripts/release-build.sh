#!/bin/sh
# Build the release binaries of one leg as a function of the commit alone
# (SPEC row reproducible-builds, docs/plans/3809.md).
#
#   usage: scripts/release-build.sh <outdir> <goos> <goarch> [standard|fips]
#
# Writes <outdir>/quicbaasd-<version>-<goos>-<goarch>[-fips] and
# <outdir>/quicbaas-<version>-<goos>-<goarch>[-fips], each with a .sha256
# beside it in sha256sum's format. goos is linux or darwin, goarch amd64 or
# arm64; fips is linux only, built with the Go Cryptographic
# Module that pkg/version/toolchain.mk pins (FIPS_MODULE). Each binary is checked
# with scripts/check-fips-module.sh before its checksum is written: a fips binary
# must record that module, a standard one must record none.
#
# Environment:
#   VERSION            the release version (default: the VERSION file)
#   GIT_COMMIT         the full commit hash (default: git rev-parse HEAD)
#   SOURCE_DATE_EPOCH  the commit time, Unix seconds (default: git log -1
#                      --format=%ct)
#   RELEASE_BUILD_CMDS the commands to build (default: quicbaasd quicbaas)
#
# pkg/version is stamped with VERSION, the full GIT_COMMIT and, as BuildTime,
# the commit time in UTC (RFC 3339): never the clock. The build runs with
# -trimpath and -buildvcs=false, so no checkout path, home directory, user or
# host name reaches a binary, and every Go setting that changes the output
# (CGO_ENABLED, GOFLAGS, GOAMD64, GOARM64, GOEXPERIMENT, GOFIPS140) is set
# here, not inherited. The script is POSIX sh: release.yml runs it in the
# digest-pinned golang alpine image, which has no bash and no git, and passes
# GIT_COMMIT and SOURCE_DATE_EPOCH in from the checkout.
set -eu

usage() {
  echo "usage: $0 <outdir> <goos> <goarch> [standard|fips]" >&2
  exit 2
}
die() {
  echo "release-build: $*" >&2
  exit 2
}

[ "$#" -ge 3 ] && [ "$#" -le 4 ] || usage
out=$1 goos=$2 goarch=$3 variant=${4:-standard}
[ -n "$out" ] || usage
case $goos in linux | darwin) ;; *) die "goos must be linux or darwin: $goos" ;; esac
case $goarch in amd64 | arm64) ;; *) die "goarch must be amd64 or arm64: $goarch" ;; esac
case $variant in
  standard) suffix= ;;
  fips)
    [ "$goos" = linux ] || die "the fips variant is built for linux only, not $goos"
    suffix=-fips
    ;;
  *) die "variant must be standard or fips: $variant" ;;
esac

# The output directory is taken relative to the caller, then the build runs
# from the repository root.
mkdir -p "$out"
out=$(cd "$out" && pwd)
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

fips=off
if [ "$variant" = fips ]; then
  fips=$(sh scripts/check-fips-module.sh --pin) || die "cannot read the FIPS module pin"
fi

version=${VERSION:-}
if [ -z "$version" ]; then
  [ -r VERSION ] || die "VERSION is unset and $root/VERSION is unreadable"
  version=$(tr -d ' \n' < VERSION)
fi
case $version in
  "" | *[!A-Za-z0-9._+-]*) die "VERSION must be a non-empty version string: '$version'" ;;
esac

commit=${GIT_COMMIT:-}
if [ -z "$commit" ]; then
  commit=$(git rev-parse HEAD) || die "GIT_COMMIT is unset and git rev-parse HEAD failed"
fi
# A full SHA-1 or SHA-256 object name, never a short or symbolic one.
case ${#commit} in 40 | 64) ;; *) die "GIT_COMMIT must be a full commit hash: '$commit'" ;; esac
case $commit in *[!0-9a-f]*) die "GIT_COMMIT must be a full commit hash: '$commit'" ;; esac

epoch=${SOURCE_DATE_EPOCH:-}
if [ -z "$epoch" ]; then
  epoch=$(git log -1 --format=%ct "$commit") || die "SOURCE_DATE_EPOCH is unset and git log of $commit failed"
fi
case $epoch in "" | *[!0-9]*) die "SOURCE_DATE_EPOCH must be Unix seconds: '$epoch'" ;; esac
# GNU and busybox date take -d @<seconds>; BSD date takes -r <seconds>.
build_time=$(date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null ||
  date -u -r "$epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null) ||
  die "cannot format SOURCE_DATE_EPOCH $epoch as a UTC time"

pkg=github.com/jeremyhahn/go-quicbaas/pkg/version
ldflags="-s -w -X $pkg.Version=$version -X $pkg.BuildTime=$build_time -X $pkg.GitCommit=$commit"

export CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" GOFIPS140="$fips"
export GOFLAGS=-mod=readonly GOAMD64=v1 GOARM64=v8.0 GOEXPERIMENT=

echo "release-build: $goos/$goarch $variant, version $version, commit $commit, built $build_time"
for cmd in ${RELEASE_BUILD_CMDS:-quicbaasd quicbaas}; do
  case $cmd in quicbaasd | quicbaas) ;; *) die "unknown command: $cmd" ;; esac
  name=$cmd-$version-$goos-$goarch$suffix
  # gms_pure_go: dolthub/go-mysql-server's internal/regex has no file for a
  # CGO_ENABLED=0 build without it (the Makefile's tag too).
  go build -trimpath -buildvcs=false -tags gms_pure_go -ldflags="$ldflags" \
    -o "$out/$name" "./cmd/$cmd"
  sh scripts/check-fips-module.sh "$variant" "$out/$name"
  chmod 0755 "$out/$name"
  if command -v sha256sum > /dev/null 2>&1; then
    (cd "$out" && sha256sum "$name" > "$name.sha256")
  else
    (cd "$out" && shasum -a 256 "$name" > "$name.sha256")
  fi
  echo "release-build: wrote $out/$name"
done
