#!/usr/bin/env bash
# sdk-pack.sh packs the TypeScript SDK (sdk/typescript, @quicbaas/sdk) for a
# release and checks the tarball before release.yml publishes it (#3466).
#
#   sdk-pack.sh pack <version> <out-dir>
#       Build sdk/typescript from a clean install, stamp <version> into its
#       package.json, pack it as <out-dir>/go-quicbaas-sdk-<version>.tgz and
#       write the tarball's .sha256 and .integrity (its npm sha512 integrity
#       string) beside it. The tarball is verified before the command returns.
#
#   sdk-pack.sh verify <tgz> <integrity>
#       Refuse the tarball unless it holds only package/package.json and the
#       built package/dist/ output, and its npm sha512 integrity string is
#       <integrity>.
#
# Node computes the integrity string (npm's own algorithm: "sha512-" and the
# base64 SHA-512 of the tarball), so the check needs only node and tar.
set -euo pipefail

die() {
  echo "sdk-pack: $*" >&2
  exit 1
}

# integrity_of prints the npm sha512 integrity string of file $1.
integrity_of() {
  node -e '
    const fs = require("fs");
    const crypto = require("crypto");
    const sum = crypto.createHash("sha512").update(fs.readFileSync(process.argv[1])).digest("base64");
    process.stdout.write("sha512-" + sum);
  ' "$1"
}

verify() {
  local tgz="$1" want="$2" got entries entry dist=0
  [ -s "$tgz" ] || die "verify: tarball ${tgz} is missing or empty"
  [ -n "$want" ] || die "verify: no integrity string to check ${tgz} against"

  got="$(integrity_of "$tgz")" || die "verify: cannot compute the integrity of ${tgz}"
  [ "$got" = "$want" ] || die "verify: ${tgz} integrity is ${got}, want ${want}"

  entries="$(tar -tzf "$tgz")" || die "verify: cannot list ${tgz}"
  [ -n "$entries" ] || die "verify: ${tgz} is empty"
  while IFS= read -r entry; do
    case "$entry" in
      package/package.json) ;;
      *..*) die "verify: ${tgz} holds a path that leaves dist: ${entry}" ;;
      package/dist/ | package/dist) ;;
      package/dist/*) dist=1 ;;
      *) die "verify: ${tgz} holds ${entry}, outside the built dist output" ;;
    esac
  done <<<"$entries"
  [ "$dist" = 1 ] || die "verify: ${tgz} holds no built dist output"
  echo "sdk-pack: ${tgz} holds only package.json and dist/, integrity ${got}"
}

pack() {
  local version="$1" out="$2" name tgz packed integrity
  [ -n "$version" ] || die "pack: no version"
  [ -n "$out" ] || die "pack: no output directory"
  sdk="$(cd "$(dirname "$0")/../sdk/typescript" && pwd)"
  mkdir -p "$out"
  out="$(cd "$out" && pwd)"
  name="go-quicbaas-sdk-${version}.tgz"
  tgz="${out}/${name}"

  # npm version rewrites the manifest and lock file: put them back on exit,
  # errors included (sdk and keep are global so the trap still sees them).
  keep="$(mktemp -d)"
  cp "${sdk}/package.json" "${sdk}/package-lock.json" "$keep/"
  trap 'cp "${keep}/package.json" "${keep}/package-lock.json" "${sdk}/" && rm -rf "${keep}"' EXIT

  (
    cd "$sdk" &&
      npm ci --no-audit --no-fund &&
      rm -rf dist &&
      npm run build &&
      npm version "$version" --no-git-tag-version --allow-same-version
  ) >&2 || die "pack: building ${sdk} failed"

  packed="$(cd "$sdk" && npm pack --silent --pack-destination "$out")" || die "pack: npm pack failed"
  packed="$(printf '%s\n' "$packed" | tail -n 1)"
  [ -f "${out}/${packed}" ] || die "pack: npm pack wrote no ${out}/${packed}"
  mv "${out}/${packed}" "$tgz"

  integrity="$(integrity_of "$tgz")" || die "pack: cannot compute the integrity of ${tgz}"
  verify "$tgz" "$integrity"

  (cd "$out" && sha256sum "$name" >"${name}.sha256") || die "pack: cannot write ${name}.sha256"
  printf '%s\n' "$integrity" >"${tgz}.integrity"
  echo "$tgz"
}

case "${1:-}" in
  pack) pack "${2:-}" "${3:-}" ;;
  verify) verify "${2:-}" "${3:-}" ;;
  *) die "usage: sdk-pack.sh pack <version> <out-dir> | verify <tgz> <integrity>" ;;
esac
