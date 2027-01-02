#!/usr/bin/env bash
# Run a command in the toolchain image against a COPY of the checkout.
#
#   usage: scripts/in-toolchain-image.sh <image> <command...>
#   e.g.   scripts/in-toolchain-image.sh go-enclave-toolchain:abc make build
#
# in-toolchain-template: v8 (ci-template v1.85.3; v7 was v1.85.0; v6 was v1.36; v5 was v1.34.1),
# with go-quicbaas's memory bound, CPU cap and no-credential rule kept (LOCAL).
# v8: a `pr` or `mq` volume that is nearly empty is seeded too, not only an
#   empty one: each kind (gobuild, golangci, gomod) is copied from main's
#   when the class's holds less than SEED_MIN_KIB (512 MiB) and less than a
#   quarter of main's, so a volume a cancelled or failed first run left with
#   a few files no longer runs cold (a go-quicbaas lint ran 29 minutes on an
#   81 MiB pr volume). The quarter keeps a seeded volume from being copied
#   again until main's grows fourfold.
# v7 (Tenant Agent, ruling 1906 and the cache trust split):
# - CI_CACHE_CLASS takes `mq` for a merge_group run beside `main` (a push or
#   a schedule on main) and `pr` (everything else). A merge group is about
#   to become main, so it never shares the `pr` caches a pull request
#   writes. A `pr` or `mq` volume that is still empty is seeded once from
#   main's, which the helper mounts read-only: both read main's cache, write
#   only their own, and no class but main ever writes main's.
# - CI_GO_CACHE_DIR (a GitHub-hosted job's restored Actions cache, ci.yml
#   v1.85.0): when set, the stage binds <dir>/gobuild, <dir>/golangci and,
#   on a bridge stage, <dir>/gomod in place of the named volumes, owned by
#   IN_IMAGE_UID for the run. The job saves the directory only on main.
set -euo pipefail

# v8: the size under which a pr or mq cache volume counts as nearly empty.
SEED_MIN_KIB=524288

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
  pr | mq | main) ;;
  *) echo "CI_CACHE_CLASS must be pr, mq or main: $class" >&2; exit 2 ;;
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
  --pids-limit 16384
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
if [ "$cache" = on ] && [ -n "${CI_GO_CACHE_DIR:-}" ]; then
  # v7: the hosted Actions cache directory, bound in place of the volumes.
  case $CI_GO_CACHE_DIR in
    /*) ;;
    *) echo "CI_GO_CACHE_DIR must be an absolute path: $CI_GO_CACHE_DIR" >&2; exit 2 ;;
  esac
  mkdir -p "$CI_GO_CACHE_DIR/gobuild" "$CI_GO_CACHE_DIR/golangci" "$CI_GO_CACHE_DIR/gomod"
  docker run --rm --network none --cap-drop ALL --cap-add CHOWN \
    --security-opt no-new-privileges:true --user 0:0 -v "$CI_GO_CACHE_DIR:/c" \
    "$image" chown -R "$uid:$uid" /c/gobuild /c/golangci /c/gomod >/dev/null
  args+=(
    -v "$CI_GO_CACHE_DIR/gobuild:/cache/gobuild" --env GOCACHE=/cache/gobuild
    -v "$CI_GO_CACHE_DIR/golangci:/cache/golangci" --env GOLANGCI_LINT_CACHE=/cache/golangci
  )
  if [ "$network" = bridge ]; then
    args+=(-v "$CI_GO_CACHE_DIR/gomod:/cache/gomod")
    modcache=/cache/gomod
  fi
elif [ "$cache" = on ]; then
  vols="${prefix}cache-${class}"
  main="${prefix}cache-main"
  # v8: a pr or mq volume that is empty or nearly empty (under SEED_MIN_KIB
  # and under a quarter of main's, by du -sk) starts from main's (read-only
  # here); main's is never mounted writable by another class.
  seed=
  if [ "$class" != main ]; then
    seed="for k in gobuild golangci gomod; do [ -d /m/\$k ] || continue; c=\$(du -sk /c/\$k 2>/dev/null | cut -f1); m=\$(du -sk /m/\$k 2>/dev/null | cut -f1); c=\${c:-0}; m=\${m:-0}; if [ -n \"\$(ls -A /c/\$k 2>/dev/null)\" ]; then [ \"\$c\" -lt $SEED_MIN_KIB ] && [ \$((c * 4)) -lt \"\$m\" ] || continue; fi; cp -a /m/\$k/. /c/\$k/ 2>/dev/null || true; done; "
  fi
  margs=()
  if [ -n "$seed" ]; then
    margs=(-v "$main-gobuild:/m/gobuild:ro" -v "$main-golangci:/m/golangci:ro" -v "$main-gomod:/m/gomod:ro")
  fi
  docker run --rm --network none --cap-drop ALL --cap-add CHOWN \
    --security-opt no-new-privileges:true --user 0:0 \
    -v "$vols-gobuild:/c/gobuild" -v "$vols-golangci:/c/golangci" -v "$vols-gomod:/c/gomod" "${margs[@]}" \
    "$image" sh -c "${seed}for d in /c/*; do [ \"\$(stat -c %u:%g \"\$d\")\" = $uid:$uid ] || chown -R $uid:$uid \"\$d\"; done" >/dev/null
  args+=(
    -v "$vols-gobuild:/cache/gobuild" --env GOCACHE=/cache/gobuild
    -v "$vols-golangci:/cache/golangci" --env GOLANGCI_LINT_CACHE=/cache/golangci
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
