#!/bin/sh
# Copyright (c) 2026 Jeremy Hahn
# Copyright (c) 2026 Automate The Things, LLC
#
# This file is part of go-quicbaas.
#
# go-quicbaas is dual-licensed:
#
# 1. GNU Affero General Public License v3.0 (AGPL-3.0)
#    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
#
# 2. Commercial License
#    Contact licensing@automatethethings.com for commercial licensing options.

# Read the Go Cryptographic Module pin, and check what a built binary records.
#
#   usage: scripts/check-fips-module.sh --pin
#          scripts/check-fips-module.sh fips <binary>...
#          scripts/check-fips-module.sh standard <binary>...
#
# --pin prints FIPS_MODULE of pkg/version/toolchain.mk, the value to build with.
# fips passes only if `go version -m` of every binary shows GOFIPS140 as exactly
# FIPS_MODULE_RECORD and fips140=on in DefaultGODEBUG. standard passes only if no
# binary shows a GOFIPS140 setting. Both fail on a missing file and on a file
# without Go build information.
#
# POSIX sh, without bash and git: it runs in the alpine and bookworm build images.
set -eu

die() {
  echo "check-fips-module: $*" >&2
  exit 1
}
usage() {
  echo "usage: $0 --pin | fips <binary>... | standard <binary>..." >&2
  exit 2
}

mk=$(cd "$(dirname "$0")/.." && pwd)/pkg/version/toolchain.mk

# pin_value <name>: prints the value of the one `<name> := <value>` line.
pin_value() {
  [ -r "$mk" ] || die "$mk is not readable"
  found=
  while read -r name op value || [ -n "$name" ]; do
    [ "$name" = "$1" ] || continue
    [ "$op" = ":=" ] && [ -z "$found" ] || die "$mk: $1 needs exactly one := line"
    case $value in
      "" | *[!A-Za-z0-9.-]*) die "$mk: $1 is not a module version: '$value'" ;;
    esac
    found=$value
  done < "$mk"
  [ -n "$found" ] || die "$mk has no $1 line"
  printf '%s\n' "$found"
}

[ "$#" -ge 1 ] || usage
mode=$1
shift
case $mode in
  --pin)
    [ "$#" -eq 0 ] || usage
    pin_value FIPS_MODULE
    exit 0
    ;;
  fips | standard) [ "$#" -ge 1 ] || usage ;;
  *) usage ;;
esac

record=$(pin_value FIPS_MODULE_RECORD) || exit 1
tab=$(printf '\t')

for bin in "$@"; do
  [ -f "$bin" ] || die "$bin: no such file"
  info=$(go version -m "$bin" 2>&1) || die "$bin: go version -m failed: $info"
  built=no module= debug=
  while IFS= read -r line; do
    case $line in "${tab}build${tab}"*) built=yes ;; *) continue ;; esac
    setting=${line#"${tab}build${tab}"}
    case $setting in
      GOFIPS140=*)
        module=${setting#GOFIPS140=}
        [ "$mode" = fips ] || die "$bin: a standard binary records GOFIPS140=$module"
        [ "$module" = "$record" ] || die "$bin: records GOFIPS140=$module, want $record"
        ;;
      DefaultGODEBUG=*) debug=${setting#DefaultGODEBUG=} ;;
    esac
  done << EOF
$info
EOF
  [ "$built" = yes ] || die "$bin: no Go build information"
  if [ "$mode" = standard ]; then
    echo "check-fips-module: $bin: standard, no GOFIPS140 recorded"
    continue
  fi
  [ -n "$module" ] || die "$bin: records no GOFIPS140, want $record"
  case ",$debug," in
    *,fips140=on,*) ;;
    *) die "$bin: DefaultGODEBUG is '$debug', without fips140=on" ;;
  esac
  echo "check-fips-module: $bin: GOFIPS140=$module, fips140=on"
done
