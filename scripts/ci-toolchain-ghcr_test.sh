#!/usr/bin/env bash
# ci-toolchain-ghcr_test.sh: drives scripts/ci-toolchain-ghcr.sh against stub
# docker, make and timeout binaries on PATH, so no daemon or registry is needed.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
script="$here/ci-toolchain-ghcr.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

bin="$work/bin"
mkdir -p "$bin"
cat > "$bin/make" <<'EOF'
#!/usr/bin/env bash
[ "$*" = "-s toolchain-image" ] && { echo "go-quicbaas-devcontainer:toolchain-abc123"; exit 0; }
echo "make $*" >> "$STUB_LOG"
exit 2
EOF
cat > "$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$* config=${DOCKER_CONFIG:-}" >> "$STUB_LOG"
case "$1 ${2:-}" in
  "image inspect") [ "${STUB_HAS_LOCAL:-}" = 1 ] && exit 0; exit 1 ;;
  "login "*)
    pw=$(cat)
    [ -n "$pw" ] && echo "login-stdin-nonempty" >> "$STUB_LOG"
    [ "${STUB_LOGIN:-ok}" = ok ] && exit 0; exit 1 ;;
  "manifest inspect") [ "${STUB_MANIFEST:-fail}" = ok ] && exit 0; exit 1 ;;
  "pull "*) [ "${STUB_PULL:-fail}" = ok ] && exit 0; exit 1 ;;
  "push "*) [ "${STUB_PUSH:-fail}" = ok ] && exit 0; exit 1 ;;
  "tag "*) exit 0 ;;
esac
exit 0
EOF
cat > "$bin/timeout" <<'EOF'
#!/usr/bin/env bash
shift
exec "$@"
EOF
chmod +x "$bin/make" "$bin/docker" "$bin/timeout"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }

# run <args...>: runs the script with the stubs first on PATH; sets out and rc.
run() {
  out=$(cd "$work" && PATH="$bin:$PATH" "$script" "$@" 2>&1) && rc=0 || rc=$?
}

# logged <pattern>: true when a stub log line matches the shell pattern.
logged() {
  local l
  while IFS= read -r l; do
    # shellcheck disable=SC2053
    [[ $l == $1 ]] && return 0
  done < "$STUB_LOG"
  return 1
}

newcase() {
  export STUB_LOG="$work/log-$1" GITHUB_OUTPUT="$work/out-$1"
  : > "$STUB_LOG"
  : > "$GITHUB_OUTPUT"
  unset STUB_PULL STUB_PUSH STUB_HAS_LOCAL STUB_MANIFEST STUB_LOGIN GHCR_TOKEN
  export GITHUB_SERVER_URL=https://github.com GITHUB_REPOSITORY_OWNER=Some-Owner GITHUB_ACTOR=some-actor
  export GITHUB_EVENT_NAME=push GITHUB_REF=refs/heads/main
}

ref=ghcr.io/some-owner/go-quicbaas-toolchain:toolchain-abc123
local_tag=go-quicbaas-devcontainer:toolchain-abc123
token=stub-token-0123456789

# (a) ref on github.com: the lower-case owner and the toolchain tag.
newcase a
run ref
[ "$rc" = 0 ] || fail "(a) ref exited $rc"
[ "$out" = "$ref" ] || fail "(a) ref printed '$out'"

# (b) ref off github.com, or with no owner: empty.
newcase b
export GITHUB_SERVER_URL=https://forge.example
run ref
[ "$rc" = 0 ] && [ -z "$out" ] || fail "(b) ref off github.com: rc=$rc out='$out'"
newcase b2
export GITHUB_REPOSITORY_OWNER=
run ref
[ "$rc" = 0 ] && [ -z "$out" ] || fail "(b2) ref with no owner: rc=$rc out='$out'"
run pull
[ "$rc" = 0 ] && [ ! -s "$STUB_LOG" ] || fail "(b2) pull with no ref: rc=$rc log=$(tr '\n' ';' < "$STUB_LOG")"

# (c) pull hit: pulls anonymously and tags the local tag.
newcase c
export STUB_PULL=ok
run pull
[ "$rc" = 0 ] || fail "(c) pull exited $rc"
[ "$out" = "pulled $ref" ] || fail "(c) pull printed '$out'"
logged "pull -q $ref config=?*" || fail "(c) no pull into a private DOCKER_CONFIG: $(tr '\n' ';' < "$STUB_LOG")"
logged "tag $ref $local_tag config=*" || fail "(c) the pulled image was not tagged $local_tag"
! logged "login *" || fail "(c) pull logged in"

# (d) pull miss: exits 0, tags nothing, builds nothing.
newcase d
run pull
[ "$rc" = 0 ] || fail "(d) pull exited $rc"
[ "$out" = "miss $ref; the job builds it" ] || fail "(d) pull printed '$out'"
! logged "tag *" || fail "(d) a miss tagged an image"
! logged "make *" || fail "(d) a miss ran make"

# (e) the daemon holds the local tag: no pull.
newcase e
export STUB_HAS_LOCAL=1 STUB_PULL=ok
run pull
[ "$rc" = 0 ] || fail "(e) pull exited $rc"
! logged "pull *" || fail "(e) pulled with the local tag present"

# (f) probe hit and miss write the outputs.
newcase f
export STUB_MANIFEST=ok GHCR_TOKEN=$token
run probe
[ "$rc" = 0 ] || fail "(f) probe exited $rc"
[ "$(tr '\n' ';' < "$GITHUB_OUTPUT")" = "hit=true;ref=$ref;" ] || fail "(f) probe hit wrote '$(tr '\n' ';' < "$GITHUB_OUTPUT")'"
logged "login ghcr.io -u some-actor --password-stdin config=?*" || fail "(f) probe did not log in on stdin"
newcase f2
export GHCR_TOKEN=$token
run probe
[ "$rc" = 0 ] || fail "(f2) probe exited $rc"
[ "$(tr '\n' ';' < "$GITHUB_OUTPUT")" = "hit=false;ref=$ref;" ] || fail "(f2) probe miss wrote '$(tr '\n' ';' < "$GITHUB_OUTPUT")'"
newcase f3
export GHCR_TOKEN=$token STUB_LOGIN=fail STUB_MANIFEST=ok
run probe
[ "$rc" = 0 ] || fail "(f3) probe exited $rc"
case $out in *'::warning::'*) ;; *) fail "(f3) a failed login printed no warning: '$out'" ;; esac
[ "$(head -n 1 "$GITHUB_OUTPUT")" = "hit=false" ] || fail "(f3) a failed login wrote '$(tr '\n' ';' < "$GITHUB_OUTPUT")'"
newcase f4
export GITHUB_SERVER_URL=https://forge.example
run probe
[ "$rc" = 0 ] && [ "$(tr '\n' ';' < "$GITHUB_OUTPUT")" = "hit=false;" ] || fail "(f4) probe off github.com wrote '$(tr '\n' ';' < "$GITHUB_OUTPUT")'"
[ ! -s "$STUB_LOG" ] || fail "(f4) probe off github.com called docker"

# (g) push refuses outside a push to main: a pull request, and another ref.
for ev in "pull_request refs/pull/1/merge" "push refs/heads/feature"; do
  newcase g
  export GHCR_TOKEN=$token STUB_PUSH=ok
  export GITHUB_EVENT_NAME=${ev% *} GITHUB_REF=${ev#* }
  run push
  [ "$rc" = 0 ] || fail "(g $ev) push exited $rc"
  [ "$out" = "ci-toolchain-ghcr: push runs on a push to main only; nothing pushed" ] || fail "(g $ev) push printed '$out'"
  [ ! -s "$STUB_LOG" ] || fail "(g $ev) push called docker: $(tr '\n' ';' < "$STUB_LOG")"
done

# (h) push on main logs in on stdin, tags and pushes; the token is never an argument.
newcase h
export GHCR_TOKEN=$token STUB_PUSH=ok
run push
[ "$rc" = 0 ] || fail "(h) push exited $rc"
[ "$out" = "pushed $ref" ] || fail "(h) push printed '$out'"
logged "login ghcr.io -u some-actor --password-stdin config=?*" || fail "(h) push did not log in with --password-stdin"
logged "login-stdin-nonempty" || fail "(h) the token did not reach docker login on stdin"
logged "tag $local_tag $ref config=*" || fail "(h) push did not tag $ref"
logged "push -q $ref config=?*" || fail "(h) push did not push $ref through the logged-in config"

# (h2) a failed push warns and exits 0.
newcase h2
export GHCR_TOKEN=$token
run push
[ "$rc" = 0 ] || fail "(h2) push exited $rc"
[ "$out" = "::warning::push to GHCR failed" ] || fail "(h2) push printed '$out'"

# (i) push without GHCR_TOKEN: a warning, exit 0, no docker call.
newcase i
export STUB_PUSH=ok
run push
[ "$rc" = 0 ] || fail "(i) push exited $rc"
case $out in *'::warning::'*) ;; *) fail "(i) push without a token printed '$out'" ;; esac
[ ! -s "$STUB_LOG" ] || fail "(i) push without a token called docker: $(tr '\n' ';' < "$STUB_LOG")"

# (j) the token string appears in no docker argument list and no script output.
for f in "$work"/log-* "$work"/out-*; do
  while IFS= read -r l; do
    case $l in *"$token"*) fail "the token appears in $f" ;; esac
  done < "$f"
done

if [ "$fails" -ne 0 ]; then
  echo "ci-toolchain-ghcr_test: $fails failure(s)" >&2
  exit 1
fi
echo "ci-toolchain-ghcr_test: OK"
