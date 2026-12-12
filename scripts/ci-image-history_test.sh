#!/usr/bin/env bash
# ci-image-history_test.sh: runs scripts/ci-image-history.sh with a stub
# docker first on PATH, so the history and config checks are proven without a
# daemon, and its --tree mode against throwaway git work trees and this one.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
script="$root/scripts/ci-image-history.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

bin="$work/bin"
mkdir -p "$bin"
cat > "$bin/docker" <<'EOF'
#!/usr/bin/env bash
case "$1 $2" in
  "history --no-trunc") cat "$STUB_HISTORY" ;;
  "image inspect") cat "$STUB_CONFIG" ;;
  *) exit 1 ;;
esac
EOF
chmod +x "$bin/docker"
export STUB_HISTORY="$work/history" STUB_CONFIG="$work/config"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }

sentinel='sentinel-not-an-address'
clean_history='RUN /bin/sh -c set -eu; go build ./... # buildkit
ENV PATH=/usr/local/bin:/usr/bin
RUN |2 GO_VERSION=1.0 BUILD_TAGS=x /bin/sh -c true # buildkit'
clean_config='{"Env":["PATH=/usr/local/bin:/usr/bin","GOPROXY=off"],"Labels":{"a":"b"}}'

# check <history> <config>: runs the image check on one stub image; sets rc
# and leaves stderr in $work/err.
check() {
  printf '%s\n' "$1" > "$STUB_HISTORY"
  printf '%s\n' "$2" > "$STUB_CONFIG"
  PATH="$bin:$PATH" bash "$script" img:1 > "$work/out" 2> "$work/err" && rc=0 || rc=$?
}

# expect_fail <case> <wanted stderr text>
expect_fail() {
  [ "$rc" = 1 ] || fail "($1) exited $rc, want 1"
  [[ "$(< "$work/err")" == *"$2"* ]] || fail "($1) stderr lacks '$2': $(< "$work/err")"
  [[ "$(< "$work/err")" != *"$sentinel"* ]] || fail "($1) stderr carries the value"
}

# (1) a clean history and config pass.
check "$clean_history" "$clean_config"
[ "$rc" = 0 ] || fail "(1) clean image exited $rc: $(< "$work/err")"

# (2) a build arg in a BuildKit RUN entry fails, naming the variable.
check "$clean_history
RUN |1 DEVCACHE_GOPROXY=$sentinel /bin/sh -c true # buildkit" "$clean_config"
expect_fail 2 'img:1: history entry 4 passes DEVCACHE_GOPROXY as a build arg'

# (2b) the legacy builder's form fails too.
check "|2 GO_VERSION=1 GO_BUILD_PROXY=$sentinel /bin/sh -c true" "$clean_config"
expect_fail 2b 'history entry 1 passes GO_BUILD_PROXY as a build arg'

# (3) an ENV entry fails.
check "$clean_history
ENV GO_BUILD_PROXY=$sentinel" "$clean_config"
expect_fail 3 'history entry 4 sets GO_BUILD_PROXY as ENV'

# (3b) the legacy builder's ENV form fails too.
check "/bin/sh -c #(nop)  ENV https_proxy=$sentinel" "$clean_config"
expect_fail 3b 'history entry 1 sets https_proxy as ENV'

# (4) a config Env item fails.
check "$clean_history" "{\"Env\":[\"PATH=/usr/bin\",\"HTTP_PROXY=$sentinel\"]}"
expect_fail 4 'img:1: its config Env sets HTTP_PROXY'

# (5) a RUN whose script alone names a variable it reads from a secret passes.
check "$clean_history
RUN /bin/sh -c DEVCACHE_GOPROXY=\"\$(cat /run/secrets/devcache_goproxy)\"; export DEVCACHE_GOPROXY # buildkit
RUN |1 GO_VERSION=1 /bin/sh -c DEVCACHE_GOPROXY=\"\$(cat /run/secrets/devcache_goproxy)\" # buildkit" "$clean_config"
[ "$rc" = 0 ] || fail "(5) secret read in a RUN script exited $rc: $(< "$work/err")"

# (5b) a config Env holding a credential's shape fails, without the value;
# the token is built here, so no token-shaped literal is committed.
tok="ghp_$(printf '%036d' 0)"
check "$clean_history" "{\"Env\":[\"PATH=/usr/bin\",\"GH_TOKEN=$tok\"]}"
expect_fail 5b 'its config (env, labels, command) carries a credential'
[[ "$(< "$work/err")" != *"$tok"* ]] || fail "(5b) stderr carries the token"

# (5c) a history entry with a URL password fails, without the value.
check "$clean_history
RUN /bin/sh -c curl https://u:$sentinel@example.invalid/x # buildkit" "$clean_config"
expect_fail 5c 'history entry 4 carries a credential'

# tree <dir>: runs --tree on dir; sets rc and leaves stderr in $work/err.
tree() {
  bash "$script" --tree "$1" > "$work/out" 2> "$work/err" && rc=0 || rc=$?
}

# repo <name> <file> <text>: a throwaway work tree tracking one file.
repo() {
  local dir="$work/$1"
  mkdir -p "$dir/$(dirname "$2")"
  printf '%s\n' "$3" > "$dir/$2"
  git -C "$dir" init -q
  git -C "$dir" add -A
  echo "$dir"
}

# (6) --tree: an ARG of a runner variable in a Dockerfile fails.
tree "$(repo arg Dockerfile $'FROM img:1\nARG DEVCACHE_GOPROXY\nRUN true')"
[ "$rc" = 1 ] || fail "(6) exited $rc, want 1"
[[ "$(< "$work/err")" == *'Dockerfile:2 passes DEVCACHE_GOPROXY'* ]] || fail "(6) stderr: $(< "$work/err")"

# (7) --tree: a --build-arg of one in a Makefile fails, without the value.
tree "$(repo buildarg Makefile $'img:\n\tdocker build --build-arg GO_BUILD_PROXY='"$sentinel"' .')"
[ "$rc" = 1 ] || fail "(7) exited $rc, want 1"
[[ "$(< "$work/err")" == *'Makefile:2 passes GO_BUILD_PROXY'* ]] || fail "(7) stderr: $(< "$work/err")"
[[ "$(< "$work/err")" != *"$sentinel"* ]] || fail "(7) stderr carries the value"

# (8) --tree: one in a compose build's args map fails; the same name in a
# service environment or a secret's source does not.
tree "$(repo compose compose.yaml $'services:\n  a:\n    build:\n      args:\n        GO_VERSION: "1"\n        GO_BUILD_PROXY: ${GO_BUILD_PROXY:-}\n    environment:\n      HTTP_PROXY: x\nsecrets:\n  s:\n    environment: GO_BUILD_PROXY')"
[ "$rc" = 1 ] || fail "(8) exited $rc, want 1"
[[ "$(< "$work/err")" == *'compose.yaml:6 passes GO_BUILD_PROXY as a compose build arg'* ]] || fail "(8) stderr: $(< "$work/err")"
[[ "$(< "$work/err")" != *'compose.yaml:8'* ]] || fail "(8) a service environment was flagged"

# (9) --tree: a variable read from a secret, and a comment, pass.
tree "$(repo secret Dockerfile $'FROM img:1\n# ARG DEVCACHE_GOPROXY was a build arg\nRUN --mount=type=secret,id=s DEVCACHE_GOPROXY="$(cat /run/secrets/s)"; true')"
[ "$rc" = 0 ] || fail "(9) exited $rc: $(< "$work/err")"

# (10) --tree on this repository passes and prints nothing.
tree "$root"
[ "$rc" = 0 ] || fail "(10) this repository exited $rc: $(< "$work/err")"
[ ! -s "$work/out" ] && [ ! -s "$work/err" ] || fail "(10) this repository printed output"

if [ "$fails" -ne 0 ]; then
  echo "ci-image-history_test: $fails failure(s)" >&2
  exit 1
fi
echo "ci-image-history_test: OK"
