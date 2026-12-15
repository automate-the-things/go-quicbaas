#!/usr/bin/env bash
# Run a command in the toolchain image against a copy of the checkout.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: $0 <image> <command...>" >&2
  exit 2
fi
image=$1
shift
network=${IN_IMAGE_NETWORK:-none}
case $network in
  none | bridge) ;;
  *) echo "IN_IMAGE_NETWORK must be none or bridge: $network" >&2; exit 2 ;;
esac

uid=${IN_IMAGE_UID:-10001}
case $uid in
  "" | 0 | *[!0-9]*) echo "IN_IMAGE_UID must be a non-root numeric uid: $uid" >&2; exit 2 ;;
esac
prefix=${CI_STACK_PREFIX:-$(basename "$PWD")-ci-}
name="${prefix}tc-$$-${RANDOM}"
cache=${CI_CACHE:-on}
case $cache in
  on | off) ;;
  *) echo "CI_CACHE must be on or off: $cache" >&2; exit 2 ;;
esac
class=${CI_CACHE_CLASS:-pr}
case $class in
  pr | main) ;;
  *) echo "CI_CACHE_CLASS must be pr or main: $class" >&2; exit 2 ;;
esac
cpus=${IN_IMAGE_CPUS:-}
if [ -z "$cpus" ]; then
  quota=max period=100000
  if [ -r /sys/fs/cgroup/cpu.max ]; then read -r quota period < /sys/fs/cgroup/cpu.max; fi
  case $quota in
    max | "" | *[!0-9]*) cpus=$(nproc) ;;
    *) cpus=$(((quota + period - 1) / period)) ;;
  esac
fi
# require_cpu_count exits 2 unless $2 is a decimal integer from 1 to 999999
# with no leading zero: "00" would be a zero CPU quota and -p=00, and a value
# past the shell's integer range would make the -gt comparisons below fail
# quietly inside an if, so Docker would still be asked.
require_cpu_count() {
  if ! [[ $2 =~ ^[1-9][0-9]{0,5}$ ]]; then
    echo "$1 must be a positive integer from 1 to 999999: $2" >&2
    exit 2
  fi
}
require_cpu_count IN_IMAGE_CPUS "$cpus"
# IN_IMAGE_CPUS_MAX (default 8) caps the stage's --cpus, GOMAXPROCS and -p,
# whatever the job's cgroup or nproc reports: on a 112-CPU runner host with no
# job quota the stage would otherwise take every CPU, outside the host's CI
# CPU budget.
cpus_max=${IN_IMAGE_CPUS_MAX:-8}
require_cpu_count IN_IMAGE_CPUS_MAX "$cpus_max"
if [ "$cpus" -gt "$cpus_max" ]; then cpus=$cpus_max; fi
# CI_CGROUP_PARENT (default ci.slice) is the container's --cgroup-parent, so
# the runner host's ci.slice bounds every CI container together; without it a
# container runs in system.slice, outside that bound. Set it empty to pass no
# --cgroup-parent (a developer host with no ci.slice). A nested or absolute
# path (ci.slice/builds, /ci/builds for the cgroupfs driver) is accepted; each
# /-separated component must start with a letter, digit or underscore, so an
# empty, dot (. or ..) or dash-led component is refused.
cgroup_parent=${CI_CGROUP_PARENT-ci.slice}
cgroup_parent_re='^/?[A-Za-z0-9_][A-Za-z0-9_.@:-]*(/[A-Za-z0-9_][A-Za-z0-9_.@:-]*)*$'
if [ -n "$cgroup_parent" ] && ! [[ $cgroup_parent =~ $cgroup_parent_re ]]; then
  echo "CI_CGROUP_PARENT must be a cgroup name or path such as ci.slice or /ci/builds, or empty: $cgroup_parent" >&2
  exit 2
fi
# cgroup_memory_limit prints the tightest numeric memory.max from the
# caller's cgroup v2 path (/proc/self/cgroup's 0:: line) up to the cgroup
# root, or nothing when every level is unbounded or unreadable. A path that
# leaves the cgroup namespace (/..) reads the root only.
cgroup_memory_limit() {
  local root=${IN_IMAGE_CGROUP_ROOT:-/sys/fs/cgroup} self=${IN_IMAGE_PROC_CGROUP:-/proc/self/cgroup}
  local path="" line dir value best=""
  if [ -r "$self" ]; then
    while IFS= read -r line || [ -n "$line" ]; do
      case $line in 0::*) path=${line#0::} ;; esac
    done < "$self"
  fi
  case $path in /*) ;; *) path=/ ;; esac
  case $path in */.. | */../*) path=/ ;; esac
  dir=${path%/}
  while :; do
    value=""
    if [ -r "$root$dir/memory.max" ]; then read -r value < "$root$dir/memory.max" || true; fi
    case $value in
      "" | max | *[!0-9]*) ;;
      *) if [ -z "$best" ] || [ "$value" -lt "$best" ]; then best=$value; fi ;;
    esac
    [ -n "$dir" ] || break
    dir=${dir%/*}
  done
  printf '%s' "$best"
}
memory=${IN_IMAGE_MEMORY:-}
if [ -z "$memory" ]; then
  memory=$(cgroup_memory_limit)
  [ -n "$memory" ] || memory=8g
fi
if [ "$memory" != none ] && ! [[ $memory =~ ^[1-9][0-9]*[mg]?$ ]]; then
  echo "IN_IMAGE_MEMORY must be a size in bytes, m or g, e.g. 16g: $memory" >&2
  exit 2
fi
scratch=${IN_IMAGE_SCRATCH:-/var/tmp}
case $scratch in
  /*) ;;
  *) echo "IN_IMAGE_SCRATCH must be an absolute path: $scratch" >&2; exit 2 ;;
esac
# The daemon refuses --cpus above its own CPU count, and the job container can
# see more CPUs than the daemon that runs the stage (a pooled runner host), so
# the bound is capped at the daemon's NCPU when the daemon reports one. It
# runs after every argument check, so a bad value fails before Docker is asked.
if ! daemon_cpus=$(docker info --format '{{.NCPU}}' 2>/dev/null); then daemon_cpus=; fi
case $daemon_cpus in
  "" | 0 | *[!0-9]*) ;;
  *) if [ "$cpus" -gt "$daemon_cpus" ]; then cpus=$daemon_cpus; fi ;;
esac
args=(
  --name "$name"
  --cpus "$cpus"
  --env GOMAXPROCS="$cpus"
  --env GOFLAGS="-p=$cpus"
  --init
  --cap-drop ALL
  --security-opt no-new-privileges:true
  --pids-limit 4096
  --ulimit memlock=67108864:67108864
  --ulimit core=1048576:1048576
  --ulimit nofile=65536:65536
  --tmpfs "/tmp:rw,exec,nosuid,nodev,size=3g,mode=1777"
  # Go's build and link scratch on disk, not the tmpfs (v4, above).
  -v "$scratch"
  --env TMPDIR="$scratch"
  --env GOTMPDIR="$scratch"
  --network "$network"
  --user "$uid:$uid"
  --workdir /src
  --env HOME=/tmp
  --env CI="${CI:-}"
)
if [ "$memory" != none ]; then args+=(--memory "$memory" --memory-swap "$memory"); fi
# The sidecar is then charged to the runner's slice, not the daemon root.
if [ -n "$cgroup_parent" ]; then args+=(--cgroup-parent "$cgroup_parent"); fi
modcache=/tmp/gomodcache
# go-quicbaas (#3483): CI_CACHE_DIR, an absolute host directory, holds the Go
# build and golangci-lint caches in place of the named volumes: a
# GitHub-hosted job is a fresh VM whose volumes are always empty, so ci.yml
# restores that directory from the Actions cache before the stage and saves
# it after a push to main. The restored files belong to the runner's user, so
# both caches are handed to the run's user recursively. The module cache
# stays a volume.
cache_dir=${CI_CACHE_DIR:-}
if [ -n "$cache_dir" ]; then
  case $cache_dir in
    /*) ;;
    *) echo "CI_CACHE_DIR must be an absolute path: $cache_dir" >&2; exit 2 ;;
  esac
  if [ "$cache" != on ]; then
    echo "CI_CACHE_DIR needs CI_CACHE=on: $cache" >&2
    exit 2
  fi
fi
if [ "$cache" = on ]; then
  vols="${prefix}cache-${class}"
  gobuild_src="$vols-gobuild" golangci_src="$vols-golangci" chown_r=""
  if [ -n "$cache_dir" ]; then
    mkdir -p "$cache_dir/gobuild" "$cache_dir/golangci"
    gobuild_src="$cache_dir/gobuild" golangci_src="$cache_dir/golangci" chown_r=yes
  fi
  docker run --rm --network none --cap-drop ALL --cap-add CHOWN \
    --security-opt no-new-privileges:true --user 0:0 \
    -v "$gobuild_src:/c/gobuild" -v "$golangci_src:/c/golangci" -v "$vols-gomod:/c/gomod" \
    "$image" sh -c "for d in /c/*; do if [ -n \"$chown_r\" ] && [ \"\$d\" != /c/gomod ]; then chown -R $uid:$uid \"\$d\"; elif [ \"\$(stat -c %u:%g \"\$d\")\" != $uid:$uid ]; then chown $uid:$uid \"\$d\"; fi; done" >/dev/null
  args+=(
    -v "$gobuild_src:/cache/gobuild" --env GOCACHE=/cache/gobuild
    -v "$golangci_src:/cache/golangci" --env GOLANGCI_LINT_CACHE=/cache/golangci
  )
  if [ "$network" = bridge ]; then
    args+=(-v "$vols-gomod:/cache/gomod")
    modcache=/cache/gomod
  fi
fi
if [ "$network" = bridge ]; then
  # The baked module cache is read-only to the run's user and holds only the
  # root module's build list; the nested modules deps-check walks fetch more.
  # Athens first when the runner sets DEVCACHE_GOPROXY (v4, above), and no
  # `direct` entry (v5). go-quicbaas: no forge credential reaches a job (the
  # jobs refuse injected GIT_CONFIG_*), so none is passed to the stage.
  args+=(--env "GOPROXY=${DEVCACHE_GOPROXY:+$DEVCACHE_GOPROXY|}https://proxy.golang.org" --env "GOMODCACHE=$modcache")
  # ci-template v1.36: the Trivy database repositories the runner sets (the
  # dev-cache ghcr mirror on the LAN first, the public ones after) travel
  # with the stage, so `make security` and `trivy image` fetch the vulnerability
  # and Java databases from the LAN instead of the internet.
  for v in TRIVY_DB_REPOSITORY TRIVY_JAVA_DB_REPOSITORY TRIVY_INSECURE; do
    if [ -n "${!v:-}" ]; then args+=(--env "$v"); fi
  done
fi

cleanup() { docker rm -f -v "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT

# A scratch directory the image lacks, or the run's user cannot write, fails
# the stage here by name, not later as a tool's ENOSPC or EACCES.
# shellcheck disable=SC2016 # expands in the container, not here
guard='[ -d "$TMPDIR" ] && [ -w "$TMPDIR" ] || { echo "in-toolchain-image: scratch directory $TMPDIR is missing or not writable" >&2; exit 2; }'
docker create "${args[@]}" "$image" sh -c "$guard; $*" >/dev/null
tar -C "$PWD" --owner="$uid" --group="$uid" --numeric-owner -cf - . |
  docker cp -a - "$name:/src"
docker start -a "$name"
