#!/usr/bin/env bash
# devcontainer-build_test.sh (#2503): runs the real `make` DEVCONTAINER_BUILD
# path (make docker-build-toolchain-image, make docker-build) with a stub
# docker first on PATH, so the compose and plain docker build paths are proven
# without a daemon.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

bin="$work/bin"
mkdir -p "$bin"
cat > "$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$STUB_LOG"
case $1 in
  compose)
    if [ "${2:-}" = version ]; then [ "${STUB_COMPOSE:-}" = 1 ]; exit; fi
    [ "${STUB_COMPOSE:-}" = 1 ] && exit 0
    echo "unknown shorthand flag: 'f' in -f" >&2
    exit 125 ;;
  image)
    case "$*" in *:toolchain-*) [ "${STUB_HAS_TAG:-}" = 1 ] && exit 0 ;; esac
    exit 1 ;;
  build)
    for a in "$@"; do
      case $a in
        id=goproxy,src=*) cat "${a#id=goproxy,src=}" > "$STUB_LOG.goproxy" ;;
        id=devcache_apt_proxy,src=*) cat "${a#id=devcache_apt_proxy,src=}" > "$STUB_LOG.apt" ;;
        id=devcache_npm_registry,src=*) cat "${a#id=devcache_npm_registry,src=}" > "$STUB_LOG.npm" ;;
      esac
    done
    [ "${STUB_BUILD_FAIL:-}" = 1 ] && exit 1; exit 0 ;;
esac
exit 0
EOF
chmod +x "$bin/docker"
: > "$work/gomodauth.env"
# The caller's own cache variables must not stand in for what a case sets.
mapfile -t devcache_vars < <(compgen -v DEVCACHE_ || :)
unset "${devcache_vars[@]}" GO_BUILD_PROXY 2>/dev/null || :

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }

# build <target>: runs make with the stub first on PATH; sets rc.
build() {
  PATH="$bin:$PATH" make -C "$root" --no-print-directory "$1" \
    MODULE_ENV_FILE="$work/gomodauth.env" > "$work/out" 2>&1 && rc=0 || rc=$?
}

newcase() {
  export STUB_LOG="$work/log-$1"
  : > "$STUB_LOG"
  unset STUB_COMPOSE STUB_HAS_TAG STUB_BUILD_FAIL
}

# lines <glob>: prints the stub log lines that match the glob.
lines() {
  local l
  while IFS= read -r l; do
    # shellcheck disable=SC2254
    case $l in $1) echo "$l" ;; esac
  done < "$STUB_LOG"
}

# (1) compose available: the compose build runs, no plain docker build.
newcase compose
export STUB_COMPOSE=1
build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(1) make exited $rc: $(tail -n 3 "$work/out")"
[ -n "$(lines 'compose -f build/docker/devcontainer/compose.yaml build toolchain')" ] \
  || fail "(1) no compose build: $(tr '\n' ';' < "$STUB_LOG")"
[ -z "$(lines 'build *')" ] || fail "(1) plain docker build ran"

# (2) compose missing: plain docker build with the Dockerfile, build args,
# secrets, target and toolchain tag.
newcase plain
export DEVCACHE_GOPROXY=http://module-cache.invalid:3000
build docker-build-toolchain-image
unset DEVCACHE_GOPROXY
[ "$rc" = 0 ] || fail "(2) make exited $rc: $(tail -n 3 "$work/out")"
b=$(lines 'build *')
for want in '-f build/docker/devcontainer/Dockerfile' '--build-arg GO_VERSION=' \
  '--build-arg GO_IMAGE_DIGEST=' \
  "--secret id=gomodauth,src=$work/gomodauth.env" '--secret id=goproxy,src=' \
  '--target toolchain' '-t quicbaas-devcontainer:toolchain-'; do
  case $b in *"$want"*) ;; *) fail "(2) docker build lacks '$want': '$b'" ;; esac
done
# The module cache's address is a BuildKit secret, never a build argument
# (a build argument is recorded in the image history), and its file is gone
# once make returns.
case $b in *GO_BUILD_PROXY*|*module-cache.invalid*) fail "(2) the module cache is on the build's command line: '$b'" ;; esac
[ "$(cat "$STUB_LOG.goproxy" 2>/dev/null)" = http://module-cache.invalid:3000 ] \
  || fail "(2) the goproxy secret does not hold DEVCACHE_GOPROXY"
gp=${b#*--secret id=goproxy,src=}
gp=${gp%% *}
[ -n "$gp" ] && [ ! -e "$gp" ] || fail "(2) the goproxy secret file '$gp' outlived the build"
[ -z "$(lines 'compose * build*')" ] || fail "(2) compose build ran"

# (2c) compose missing, a module cache set: it reaches the build only as the
# goproxy secret file written from DEVCACHE_GOPROXY, and its value appears in
# neither the docker command line nor make's output.
newcase plain-cache
DEVCACHE_GOPROXY=sentinel-not-an-address build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(2c) make exited $rc: $(tail -n 3 "$work/out")"
b=$(lines 'build *')
case $b in
  *'--secret id=goproxy,src='*) ;;
  *) fail "(2c) docker build lacks the goproxy secret: '$b'" ;;
esac
case $b in *GO_BUILD_PROXY*) fail "(2c) docker build names GO_BUILD_PROXY: '$b'" ;; esac
if [[ "$(< "$STUB_LOG")" == *sentinel-not-an-address* ]]; then
  fail "(2c) the cache value reached the docker command line"
fi
if [[ "$(< "$work/out")" == *sentinel-not-an-address* ]]; then
  fail "(2c) the cache value reached make's output"
fi

# (2d) compose missing, the apt and npm caches set (go-quicbaas#3162): each
# reaches the build only as its secret file, holding the variable's value,
# which is gone once make returns and appears in neither the docker command
# line nor make's output.
newcase plain-apt-npm
DEVCACHE_APT_PROXY=http://apt-cache.invalid:3142 DEVCACHE_NPM_REGISTRY=http://npm-cache.invalid:4873 \
  build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(2d) make exited $rc: $(tail -n 3 "$work/out")"
b=$(lines 'build *')
for pair in devcache_apt_proxy:apt:http://apt-cache.invalid:3142 devcache_npm_registry:npm:http://npm-cache.invalid:4873; do
  id=${pair%%:*}; rest=${pair#*:}; log=${rest%%:*}; want=${rest#*:}
  case $b in *"--secret id=$id,src="*) ;; *) fail "(2d) docker build lacks the $id secret: '$b'" ;; esac
  [ "$(cat "$STUB_LOG.$log" 2>/dev/null)" = "$want" ] || fail "(2d) the $id secret does not hold $want"
  f=${b#*--secret id=$id,src=}
  f=${f%% *}
  [ -n "$f" ] && [ ! -e "$f" ] || fail "(2d) the $id secret file '$f' outlived the build"
done
for v in apt-cache.invalid npm-cache.invalid; do
  case $b in *"$v"*) fail "(2d) $v reached the docker command line: '$b'" ;; esac
  if [[ "$(< "$work/out")" == *"$v"* ]]; then fail "(2d) $v reached make's output"; fi
done
# Unset, both secrets are empty: the build keeps the public mirrors.
newcase plain-no-apt-npm
build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(2d) unset: make exited $rc: $(tail -n 3 "$work/out")"
[ -z "$(cat "$STUB_LOG.apt" 2>/dev/null)" ] || fail "(2d) unset: the apt secret is not empty"
[ -z "$(cat "$STUB_LOG.npm" 2>/dev/null)" ] || fail "(2d) unset: the npm secret is not empty"

# (2b) compose missing, both images: the integration build gets its target
# and BUILD_TAGS.
newcase both
build docker-build
[ "$rc" = 0 ] || fail "(2b) make exited $rc: $(tail -n 3 "$work/out")"
[ -n "$(lines 'build *--target integration --build-arg BUILD_TAGS=*-t quicbaas-devcontainer:integration-*')" ] \
  || fail "(2b) no integration build: $(tr '\n' ';' < "$STUB_LOG")"

# (3) compose missing, the daemon holds the toolchain tag: no build.
newcase skip
export STUB_HAS_TAG=1
build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(3) make exited $rc: $(tail -n 3 "$work/out")"
[ -z "$(lines 'build *')" ] || fail "(3) docker build ran: $(lines 'build *')"

# (3b) compose available, the daemon holds the toolchain tag: compose builds
# no toolchain, and builds integration when both are requested.
newcase compose-skip
export STUB_COMPOSE=1 STUB_HAS_TAG=1
build docker-build-toolchain-image
[ "$rc" = 0 ] || fail "(3b) make exited $rc: $(tail -n 3 "$work/out")"
[ -z "$(lines 'compose * build*')" ] || fail "(3b) compose build ran: $(lines 'compose * build*')"
: > "$STUB_LOG"
build docker-build
[ "$rc" = 0 ] || fail "(3b) make docker-build exited $rc: $(tail -n 3 "$work/out")"
[ -z "$(lines 'compose * build*toolchain*')" ] || fail "(3b) compose built toolchain: $(lines 'compose * build*')"
[ -n "$(lines 'compose -f build/docker/devcontainer/compose.yaml build integration')" ] \
  || fail "(3b) no compose build of integration: $(tr '\n' ';' < "$STUB_LOG")"
[ -z "$(lines 'build *')" ] || fail "(3b) plain docker build ran"

# (4) compose missing, the build fails: make fails.
newcase failing
export STUB_BUILD_FAIL=1
build docker-build-toolchain-image
[ "$rc" != 0 ] || fail "(4) make exited 0 on a failed docker build"

if [ "$fails" -ne 0 ]; then
  echo "devcontainer-build_test: $fails failure(s)" >&2
  exit 1
fi
echo "devcontainer-build_test: OK"
