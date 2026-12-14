#!/usr/bin/env bash
# ci-image-cache_test.sh (#2503, v6 for ci-template v1.85.0): drives
# scripts/ci-image-cache.sh v6 against stub make, docker and curl binaries on
# PATH, so no daemon, registry or network is needed. It proves the github.com
# path (ghcr.io pull by digest, publish refusals), the forge path and the
# no-forge no-op, that `push` is a usage error, and that ci.yml carries the
# three v1.77 pull steps and no push step.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/ci-image-cache.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

digest="sha256:$(printf '0123456789abcdef%.0s' 1 2 3 4)"

bin="$work/bin"
mkdir -p "$bin"
# make: prints the toolchain tag; logs every call.
printf '%s\n' '#!/usr/bin/env bash' \
  'echo "$*" >> "$STUB_LOG.make"' \
  '[ "$*" = "-s toolchain-image" ] && { echo "go-quicbaas-toolchain:abc123"; exit 0; }' \
  'exit 2' > "$bin/make"
# curl: reads and discards stdin, logs its argv (never stdin); a /token URL
# prints a token, a /manifests/ URL prints the digest header. STUB_TOKEN=fail
# or STUB_MANIFEST=fail makes that call fail.
printf '%s\n' '#!/usr/bin/env bash' \
  'cat > /dev/null' \
  'echo "$*" >> "$STUB_LOG.curl"' \
  'for a in "$@"; do case $a in' \
  '  https://ghcr.io/token*) [ "${STUB_TOKEN:-ok}" = ok ] || exit 22; echo "{\"token\":\"t0k\"}"; exit 0 ;;' \
  '  https://ghcr.io/v2/*/manifests/*) [ "${STUB_MANIFEST:-ok}" = ok ] || exit 22' \
  '    printf "HTTP/2 200\r\nDocker-Content-Digest: %s\r\n\r\n" "$STUB_DIGEST"; exit 0 ;;' \
  'esac; done' \
  'exit 2' > "$bin/curl"
# docker: logs its argv (never stdin); `image inspect` of the local tag hits
# only with STUB_HAS_LOCAL=1 (with -f it prints the held image id, v6); login reads its stdin; pull succeeds unless
# STUB_PULL=fail, and then prints STUB_PULL_ERR on stderr and a digest on stdout.
printf '%s\n' '#!/usr/bin/env bash' \
  'echo "$*" >> "$STUB_LOG.docker"' \
  'case "$1 ${2:-}" in' \
  '  "image inspect")' \
  '    case "$*" in *--format*) echo "unknown"; exit 0 ;; esac' \
  '    [ "${STUB_HAS_LOCAL:-}" = 1 ] || exit 1' \
  '    case "$*" in *" -f "*) echo "sha256:local" ;; esac; exit 0 ;;' \
  '  "manifest inspect") exit 1 ;;' \
  '  "login "*) cat > /dev/null; exit 0 ;;' \
  '  "pull "*) [ "${STUB_PULL:-ok}" = ok ] && exit 0' \
  '    echo "sha256:stdout-not-an-error"; [ -z "${STUB_PULL_ERR:-}" ] || printf "%s" "$STUB_PULL_ERR" >&2; exit 1 ;;' \
  'esac' \
  'exit 0' > "$bin/docker"
chmod +x "$bin/make" "$bin/docker" "$bin/curl"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }
passed=()

# run <args...>: runs the script with the stubs first on PATH; sets out and rc.
run() {
  out=$(cd "$work" && PATH="$bin:$PATH" "$script" "$@" 2>&1) && rc=0 || rc=$?
}

newcase() {
  export STUB_LOG="$work/log-$1"
  : > "$STUB_LOG.make"; : > "$STUB_LOG.docker"; : > "$STUB_LOG.curl"
  unset STUB_HAS_LOCAL STUB_PULL STUB_PULL_ERR STUB_TOKEN STUB_MANIFEST GITHUB_SERVER_URL GITHUB_REPOSITORY \
    GHCR_TOKEN CI_CACHE_CLASS CI_IMAGE_NAMESPACE CI_IMAGE_REGISTRY RELEASE_REGISTRY RELEASE_REGISTRY_USER \
    RELEASE_REGISTRY_TOKEN
  export STUB_DIGEST="$digest" GITHUB_EVENT_NAME=push GITHUB_REF=refs/heads/main
}

# github <case>: a github.com case with the repository set.
github() {
  newcase "$1"
  export GITHUB_SERVER_URL=https://github.com GITHUB_REPOSITORY=Owner/Repo
}

# has <file> <line>: the log file has exactly this line.
has() {
  local l
  while IFS= read -r l; do [ "$l" = "$2" ] && return 0; done < "$1"
  return 1
}

# has_prefix <file> <prefix>: some line in the log file starts with prefix.
has_prefix() {
  local l
  while IFS= read -r l; do [[ $l == "$2"* ]] && return 0; done < "$1"
  return 1
}

# contains <file> <text>: some line in the log file contains text.
contains() {
  local l
  while IFS= read -r l; do [[ $l == *"$2"* ]] && return 0; done < "$1"
  return 1
}

# lineno <file> <line>: prints the 1-based number of the first exact match, or 0.
lineno() {
  local l n=0
  while IFS= read -r l; do n=$((n + 1)); [ "$l" = "$2" ] && { echo "$n"; return; }; done < "$1"
  echo 0
}

# (a) no GITHUB_SERVER_URL: both verbs are a no-op before any make/docker/curl.
newcase a
for verb in pull publish; do
  run "$verb"
  [ "$rc" = 0 ] || fail "(a) $verb exited $rc"
  [ "$out" = "ci-image-cache: no forge on this host; nothing to do" ] || fail "(a) $verb printed '$out'"
done
for t in make docker curl; do
  [ ! -s "$STUB_LOG.$t" ] || fail "(a) $t was called"
done
passed+=(a)

# (b) github.com, a pr-class job whose daemon holds the tag: no pull, no curl
# (v6: only a pr job uses a held tag; main and mq jobs take main's digest).
github b
export STUB_HAS_LOCAL=1 GHCR_TOKEN=secret-tok CI_CACHE_CLASS=pr
run pull
[ "$rc" = 0 ] || fail "(b) pull exited $rc"
[[ $out == *"no pull"* ]] || fail "(b) pull printed '$out'"
! has_prefix "$STUB_LOG.docker" "pull " || fail "(b) docker pull was called"
[ ! -s "$STUB_LOG.curl" ] || fail "(b) curl was called"
passed+=(b)

# (c) github.com, no GHCR_TOKEN: pull exits 1 without curl.
github c
run pull
[ "$rc" = 1 ] || fail "(c) pull exited $rc, not 1"
[ ! -s "$STUB_LOG.curl" ] || fail "(c) curl was called"
! has_prefix "$STUB_LOG.docker" "pull " || fail "(c) docker pull was called"
passed+=(c)

# (d) github.com hit: token, manifest digest, pull by digest, local tag.
github d
export GHCR_TOKEN=secret-tok
run pull
ghref="ghcr.io/owner/repo/toolchain@$digest"
[ "$rc" = 0 ] || fail "(d) pull exited $rc: $out"
[ "$out" = "ci-image-cache: pulled $ghref (abc123-main) as go-quicbaas-toolchain:abc123" ] \
  || fail "(d) pull printed '$out'"
np=$(lineno "$STUB_LOG.docker" "pull -q $ghref")
nt=$(lineno "$STUB_LOG.docker" "tag $ghref go-quicbaas-toolchain:abc123")
[ "$np" != 0 ] || fail "(d) no 'docker pull -q $ghref'"
[ "$nt" != 0 ] || fail "(d) no 'docker tag $ghref go-quicbaas-toolchain:abc123'"
[ "$np" = 0 ] || [ "$nt" = 0 ] || [ "$np" -lt "$nt" ] || fail "(d) docker tag ran before docker pull"
contains "$STUB_LOG.curl" "https://ghcr.io/token?scope=repository:owner/repo/toolchain:pull" \
  || fail "(d) curl asked no token for repository:owner/repo/toolchain:pull"
contains "$STUB_LOG.curl" "https://ghcr.io/v2/owner/repo/toolchain/manifests/abc123-main" \
  || fail "(d) curl read no /v2/owner/repo/toolchain/manifests/abc123-main"
for t in docker curl make; do
  ! contains "$STUB_LOG.$t" secret-tok || fail "(d) secret-tok on a $t command line"
  ! contains "$STUB_LOG.$t" t0k || fail "(d) the pull token on a $t command line"
done
passed+=(d)

# (e) github.com, the manifest HEAD fails, and separately the token call fails.
for miss in STUB_MANIFEST STUB_TOKEN; do
  github e
  export GHCR_TOKEN=secret-tok "$miss=fail"
  run pull
  [ "$rc" = 1 ] || fail "(e $miss) pull exited $rc, not 1"
  ! has_prefix "$STUB_LOG.docker" "pull " || fail "(e $miss) docker pull was called"
done
passed+=(e)

# (f) github.com publish refuses outside a push to main with a token.
for c in "pull_request refs/heads/main tok" "push refs/heads/other tok" "push refs/heads/main -"; do
  read -r ev ref tok <<< "$c"
  github f
  export GITHUB_EVENT_NAME=$ev GITHUB_REF=$ref
  [ "$tok" = - ] || export GHCR_TOKEN=secret-tok
  run publish
  [ "$rc" = 1 ] || fail "(f $c) publish exited $rc, not 1"
  ! has_prefix "$STUB_LOG.docker" "push " || fail "(f $c) docker push was called"
done
passed+=(f)

# (g) there is no push verb: a usage error on github.com (v6's verbs) and on
# the forge path.
usage="ci-image-cache: usage: ci-image-cache.sh pull | publish [make args]"
github g
run push
[ "$rc" = 1 ] || fail "(g github.com) push exited $rc, not 1"
[[ $out == *"ci-image-cache: usage: ci-image-cache.sh resolve|pull [toolchain|it] | save toolchain|it <file> | publish [toolchain|it] [make args]"* ]] || fail "(g github.com) push printed '$out'"
newcase g
export GITHUB_SERVER_URL=https://forge.example:3000 CI_IMAGE_NAMESPACE=ns
run push
[ "$rc" = 1 ] || fail "(g forge) push exited $rc, not 1"
[[ $out == *"$usage"* ]] || fail "(g forge) push printed '$out'"
passed+=(g)

# (h) the forge path pulls <host>/<ns>/<tag>-main; no namespace stops it.
newcase h
export GITHUB_SERVER_URL=https://forge.example:3000 CI_IMAGE_NAMESPACE=ns
run pull
[ "$rc" = 0 ] || fail "(h) pull exited $rc: $out"
has "$STUB_LOG.docker" "pull -q forge.example:3000/ns/go-quicbaas-toolchain:abc123-main" \
  || fail "(h) did not pull forge.example:3000/ns/go-quicbaas-toolchain:abc123-main"
[ ! -s "$STUB_LOG.curl" ] || fail "(h) curl was called"
newcase h
export GITHUB_SERVER_URL=https://forge.example:3000
run pull
[ "$rc" = 1 ] || fail "(h no namespace) pull exited $rc, not 1"
passed+=(h)

# (j) #3464: a failed pull prints docker's error, on one line, in its failure
# line, on the ghcr.io path and on the forge path; docker's stdout is not an
# error; a pull with no stderr says so. Exactly one pull, no retry.
perr=$'Error response from daemon: toomanyrequests: retry-after: 9s\r\nhead "https://ghcr.io/v2/x": EOF\n'
pone='Error response from daemon: toomanyrequests: retry-after: 9s | head "https://ghcr.io/v2/x": EOF'
github j
export GHCR_TOKEN=secret-tok STUB_PULL=fail STUB_PULL_ERR="$perr"
run pull
[ "$rc" = 1 ] || fail "(j ghcr) pull exited $rc, not 1"
[ "$out" = "ci-image-cache: the pull of $ghref failed: $pone; the job builds go-quicbaas-toolchain:abc123" ] \
  || fail "(j ghcr) pull printed '$out'"
n=0
while IFS= read -r l; do [[ $l != "pull "* ]] || n=$((n + 1)); done < "$STUB_LOG.docker"
[ "$n" = 1 ] || fail "(j ghcr) docker pull ran $n times, not once"
github j
export GHCR_TOKEN=secret-tok STUB_PULL=fail
run pull
[ "$rc" = 1 ] || fail "(j ghcr, no stderr) pull exited $rc, not 1"
[[ $out == *"failed: docker printed no error; the job builds"* ]] || fail "(j ghcr, no stderr) pull printed '$out'"
newcase j
export GITHUB_SERVER_URL=https://forge.example:3000 CI_IMAGE_NAMESPACE=ns STUB_PULL=fail STUB_PULL_ERR="$perr"
run pull
[ "$rc" = 1 ] || fail "(j forge) pull exited $rc, not 1"
[ "$out" = "ci-image-cache: forge.example:3000/ns/go-quicbaas-toolchain:abc123-main is not in the registry (or the pull failed): $pone; the job builds it" ] \
  || fail "(j forge) pull printed '$out'"
passed+=(j)

# (i) ci.yml: eight pull steps, one in each job that builds the toolchain image
# (lint, lint-secure-analyzer, lint-vet, image, lint-gates, unit, coverage, unit-pass;
# registryPullSteps in test/buildgates/ci_image_registry_test.go), and no push step.
ci="$root/.github/workflows/ci.yml"
pulls=0 pushes=0 pushverb=0
while IFS= read -r l; do
  t=${l#"${l%%[![:space:]]*}"}
  [ "$t" != "- name: Pull the toolchain image from the registry cache" ] || pulls=$((pulls + 1))
  [[ $l != *"Push the toolchain image"* ]] || pushes=$((pushes + 1))
  [[ $l != *"ci-image-cache.sh push"* ]] || pushverb=$((pushverb + 1))
done < "$ci"
[ "$pulls" = 8 ] || fail "(i) ci.yml has $pulls 'Pull the toolchain image from the registry cache' steps, not 8"
[ "$pushes" = 0 ] || fail "(i) ci.yml has $pushes 'Push the toolchain image' lines, not 0"
[ "$pushverb" = 0 ] || fail "(i) ci.yml has $pushverb 'ci-image-cache.sh push' lines, not 0"
passed+=(i)

if [ "$fails" != 0 ]; then
  echo "ci-image-cache_test: $fails failure(s)" >&2
  exit 1
fi
echo "ci-image-cache_test: ok (${passed[*]})"
