#!/usr/bin/env bash
# push-worker-image_test.sh (#3168): runs the real `make push-worker-image`
# with stub docker and trivy, so the refusal of a dev-cache build (in the
# environment or in the image history) and the clean push are proven
# without a daemon or a registry.
set -euo pipefail
# A dev cache in the caller's environment would make every case refuse.
# shellcheck disable=SC2046
unset $(compgen -v DEVCACHE_)

root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

bin="$work/bin"
mkdir -p "$bin"
cat > "$bin/docker" <<'STUB'
#!/usr/bin/env bash
echo "$*" >> "$STUB_LOG"
case $1 in
  history) printf '%s\n' "${STUB_HISTORY:-}" ;;
  tag) exit 0 ;;
  push) printf 'latest: digest: sha256:%s size: 1\n' "$(printf 'a%.0s' {1..64})" ;;
esac
exit 0
STUB
cat > "$bin/trivy" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB
chmod +x "$bin/docker" "$bin/trivy"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }

# push: runs make push-worker-image against the stubs; sets rc and out.
push() {
  make -C "$root" --no-print-directory -s push-worker-image \
    DOCKER="$bin/docker" TRIVY="$bin/trivy" \
    WORKER_IMAGE_REGISTRY=registry.invalid/owner/w > "$work/out" 2>&1 && rc=0 || rc=$?
  out=$(< "$work/out")
}

newcase() {
  export STUB_LOG="$work/log-$1"
  : > "$STUB_LOG"
  unset STUB_HISTORY
}

# pushed: succeeds when the stub log records a docker push.
pushed() {
  local l
  while IFS= read -r l; do
    case $l in push*) return 0 ;; esac
  done < "$STUB_LOG"
  return 1
}

# (a) a DEVCACHE_* variable in the environment: refused before docker runs.
newcase env
DEVCACHE_GOPROXY=x push
[ "$rc" != 0 ] || fail "(a) make exited 0 with DEVCACHE_GOPROXY set"
! pushed || fail "(a) docker push ran with DEVCACHE_GOPROXY set"
[[ $out == *DEVCACHE_GOPROXY* ]] || fail "(a) the refusal does not name DEVCACHE_GOPROXY: $out"

# (b) the image history records a dev-cache build arg: refused, and only the
# name is printed, never the value.
newcase history
export STUB_HISTORY='|1 DEVCACHE_GOPROXY=http://cache.invalid /bin/sh -c true'
push
[ "$rc" != 0 ] || fail "(b) make exited 0 on a dev-cache image history"
! pushed || fail "(b) docker push ran on a dev-cache image history"
[[ $out != *cache.invalid* ]] || fail "(b) the cache address reached the output"
[[ $out == *DEVCACHE_GOPROXY* ]] || fail "(b) the refusal does not name DEVCACHE_GOPROXY"

# (c) a clean history: scanned, tagged, pushed, and the digest ref printed.
newcase clean
export STUB_HISTORY='/bin/sh -c true'
push
[ "$rc" = 0 ] || fail "(c) make exited $rc: $(tail -n 3 "$work/out")"
pushed || fail "(c) no docker push: $(tr '\n' ';' < "$STUB_LOG")"
[[ $out == *WORKER_IMAGE_REF=registry.invalid/owner/w* ]] \
  || fail "(c) no WORKER_IMAGE_REF line: $(tail -n 3 "$work/out")"

if [ "$fails" -ne 0 ]; then
  echo "push-worker-image_test: $fails failure(s)" >&2
  exit 1
fi
echo "push-worker-image_test: OK"
