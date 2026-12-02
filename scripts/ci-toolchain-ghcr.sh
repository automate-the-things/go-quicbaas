#!/usr/bin/env bash
# ci-toolchain-ghcr.sh: the toolchain image on ghcr.io, keyed by its hash: ref | pull | probe | push.
set -euo pipefail

# The key is the tag `make -s toolchain-image` prints (the devcontainer hash);
# the ref is ghcr.io/<lower-case owner>/go-quicbaas-toolchain:<that tag>.
# Only on github.com; elsewhere every subcommand does nothing.
#
#   ref    print the ref (nothing off github.com)
#   pull   anonymous pull into an empty DOCKER_CONFIG, tagged as the local tag;
#          a miss leaves the build step to build it
#   probe  write hit=true|false and ref=<ref> to $GITHUB_OUTPUT
#   push   on a push to main only: push the local tag as the ref
#
# GHCR_TOKEN is read only by probe and push and reaches docker on stdin only.
# Every subcommand exits 0: a registry fault never fails a job.

local_tag=
ref=

resolve() {
  local owner
  [ "${GITHUB_SERVER_URL:-}" = https://github.com ] || return 0
  owner=${GITHUB_REPOSITORY_OWNER:-}
  [ -n "$owner" ] || return 0
  local_tag=$(make -s toolchain-image 2>/dev/null) || { local_tag=; return 0; }
  case $local_tag in
    *:*) ;;
    *) local_tag=; return 0 ;;
  esac
  owner=$(printf '%s' "$owner" | tr '[:upper:]' '[:lower:]')
  ref="ghcr.io/$owner/go-quicbaas-toolchain:${local_tag##*:}"
}

cfg=
cleanup() { [ -z "$cfg" ] || rm -rf "$cfg"; }
trap cleanup EXIT

new_config() { cfg=$(mktemp -d); }

# login: logs in to ghcr.io inside $cfg with GHCR_TOKEN on stdin.
login() {
  printf '%s' "$GHCR_TOKEN" \
    | DOCKER_CONFIG=$cfg docker login ghcr.io -u "${GITHUB_ACTOR:-}" --password-stdin >/dev/null 2>&1
}

out() { echo "$1" >> "${GITHUB_OUTPUT:-/dev/null}"; }

resolve
case ${1:-} in
  ref)
    [ -z "$ref" ] || echo "$ref"
    ;;
  pull)
    [ -n "$ref" ] || exit 0
    docker image inspect "$local_tag" >/dev/null 2>&1 && exit 0
    new_config
    if DOCKER_CONFIG=$cfg timeout 300 docker pull -q "$ref" >/dev/null 2>&1 \
      && docker tag "$ref" "$local_tag" >/dev/null 2>&1; then
      echo "pulled $ref"
    else
      echo "miss $ref; the job builds it"
    fi
    ;;
  probe)
    if [ -z "$ref" ]; then
      out hit=false
      exit 0
    fi
    new_config
    if [ -n "${GHCR_TOKEN:-}" ] && ! login; then
      echo "::warning::login to ghcr.io failed; the job builds the toolchain image"
      out hit=false
      out "ref=$ref"
      exit 0
    fi
    if DOCKER_CONFIG=$cfg timeout 120 docker manifest inspect "$ref" >/dev/null 2>&1; then
      echo "ghcr.io holds $ref"
      out hit=true
    else
      echo "ghcr.io lacks $ref"
      out hit=false
    fi
    out "ref=$ref"
    ;;
  push)
    if ! { [ "${GITHUB_EVENT_NAME:-}" = push ] && [ "${GITHUB_REF:-}" = refs/heads/main ]; }; then
      echo "ci-toolchain-ghcr: push runs on a push to main only; nothing pushed"
      exit 0
    fi
    [ -n "$ref" ] || exit 0
    if [ -z "${GHCR_TOKEN:-}" ]; then
      echo "::warning::GHCR_TOKEN is not set; nothing pushed"
      exit 0
    fi
    new_config
    if ! login; then
      echo "::warning::login to ghcr.io failed; nothing pushed"
      exit 0
    fi
    if docker tag "$local_tag" "$ref" >/dev/null 2>&1 \
      && DOCKER_CONFIG=$cfg timeout 900 docker push -q "$ref" >/dev/null 2>&1; then
      echo "pushed $ref"
    else
      echo "::warning::push to GHCR failed"
    fi
    ;;
  *)
    echo "usage: ci-toolchain-ghcr.sh ref | pull | probe | push" >&2
    exit 2
    ;;
esac
exit 0
