#!/usr/bin/env bash
# reap-stale-ci-stacks_test.sh: drives scripts/reap-stale-ci-stacks.sh against
# a stub docker on PATH, so no daemon is needed, and checks that the CI
# Integration job tears its stack down through the integration compose file.
#
# The leak it covers: a cancelled CI run's Integration teardown named the
# devcontainer compose file, so `down --volumes` removed the project's
# containers but none of the integration file's named volumes. The reaper
# found projects only through their containers, so those volumes stayed on
# the runner host for good (61 on one host, from 21 cancelled runs).
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/reap-stale-ci-stacks.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

bin="$work/bin"
mkdir -p "$bin"
# The stub reads its world from files in $STUB_DIR:
#   containers: "<id> <project> <status> <finished-at> [<name> <volume>]" per
#               line ("-" = no project); a buildx builder's <finished-at> is
#               also its created time, and ps filters on name=^ and volume=
#   volumes:    "<name> <project> <created-at>" per line ("-" = anonymous)
#   ps-fails:   when present, `docker ps` filtered on one project exits 1
#   hang:       container ids whose `docker inspect` never answers, one per line
#   images:     "<ref> <id> <created-at> <tag-time|fail>" per line; `fail`
#               makes the tag-time inspect of that image exit 1; `docker
#               images --filter reference=<repo>` lists the refs of <repo>;
#               several reference filters list the refs of any of them, and
#               a filter may be a pattern (*/*/<repo>)
#   run-labels: "<container-id> <ref>" per line: the container carries the
#               label ci.run-image=<ref>, and ps filters on it
cat > "$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$STUB_DIR/log"
C="$STUB_DIR/containers"; V="$STUB_DIR/volumes"
touch "$C" "$V"
label_value() { case "$1" in label=com.docker.compose.project=*) echo "${1#label=com.docker.compose.project=}" ;; esac; }
case "$1" in
  ps)
    shift; quiet=0; want=; fmt=; namepfx=; wantvol=; runimg=
    while [ $# -gt 0 ]; do
      case "$1" in
        -a) ;; -q) quiet=1 ;; -aq) quiet=1 ;;
        --filter) shift; v=$(label_value "$1"); [ -n "$v" ] && want=$v
          [ "$1" = label=com.docker.compose.project ] && want='*'
          case "$1" in name=^*) namepfx=${1#name=^} ;; volume=*) wantvol=${1#volume=} ;;
            label=ci.run-image=*) runimg=${1#label=ci.run-image=} ;; esac ;;
        --format) shift; fmt=$1 ;;
      esac
      shift
    done
    if [ -n "$runimg" ]; then
      [ ! -f "$STUB_DIR/run-labels" ] && exit 0
      while read -r cid ref; do [ "$ref" != "$runimg" ] || echo "$cid"; done < "$STUB_DIR/run-labels"
      exit 0
    fi
    # ps-fails: a lookup of one project's containers fails with empty stdout.
    if [ -f "$STUB_DIR/ps-fails" ] && [ -n "$want" ] && [ "$want" != '*' ]; then
      echo "Cannot connect to the Docker daemon" >&2; exit 1
    fi
    while read -r id project status finished name vol; do
      [ -n "$id" ] || continue
      case $want in
        '') ;;
        '*') [ "$project" != - ] || continue ;;
        *) [ "$project" = "$want" ] || continue ;;
      esac
      if [ -n "$namepfx" ]; then case $name in "$namepfx"*) ;; *) continue ;; esac; fi
      if [ -n "$wantvol" ]; then [ "$vol" = "$wantvol" ] || continue; fi
      if [ "$quiet" = 1 ]; then echo "$id"
      elif [ -n "$fmt" ] && [ "$want" = '*' ]; then echo "$project"
      elif [ -n "$fmt" ] && [ -n "$namepfx" ]; then echo "$id $name"
      fi
    done < "$C"
    ;;
  inspect)
    id=${!#}
    if [ -f "$STUB_DIR/hang" ] && grep -qxF -- "$id" "$STUB_DIR/hang"; then sleep 30; fi
    while read -r cid project status finished _; do
      [ "$cid" = "$id" ] && { echo "$status $finished $finished"; exit 0; }
    done < "$C"
    exit 1 ;;
  volume)
    case "$2" in
      ls)
        shift 2; want=; fmt=
        while [ $# -gt 0 ]; do
          case "$1" in
            --filter) shift; v=$(label_value "$1"); [ -n "$v" ] && want=$v
              [ "$1" = label=com.docker.compose.project ] && want='*' ;;
            --format) shift; fmt=$1 ;;
          esac
          shift
        done
        while read -r name project created; do
          [ -n "$name" ] || continue
          case $want in
            '') ;;
            '*') [ "$project" != - ] || continue ;;
            *) [ "$project" = "$want" ] || continue ;;
          esac
          if [ -n "$fmt" ]; then echo "$name $project"; else echo "$name"; fi
        done < "$V"
        ;;
      inspect)
        name=${!#}
        while read -r vname project created; do
          [ "$vname" = "$name" ] && { echo "$created"; exit 0; }
        done < "$V"
        exit 1 ;;
      rm) exit 0 ;;
    esac
    ;;
  network) [ "$2" = ls ] && exit 0; exit 0 ;;
  images)
    [ -f "$STUB_DIR/images" ] || exit 0
    repos=()
    while [ $# -gt 0 ]; do case "$1" in reference=*) repos+=("${1#reference=}") ;; esac; shift; done
    while read -r ref _; do
      [ -n "$ref" ] || continue
      hit=${repos[*]:+no}
      for repo in ${repos[@]+"${repos[@]}"}; do
        # shellcheck disable=SC2053 # a filter may be a pattern
        [[ ${ref%:*} != $repo ]] || hit=''
      done
      [ -z "$hit" ] || continue
      echo "$ref"
    done < "$STUB_DIR/images"
    exit 0 ;;
  image)
    [ "$2" = inspect ] || exit 0
    [ "$3" = -f ] || exit 0
    while read -r ref iid created tagged; do
      [ "$ref" = "$5" ] || continue
      case $4 in
        *LastTagTime*) [ "$tagged" != fail ] || exit 1; echo "$tagged" ;;
        *) echo "$iid $created" ;;
      esac
      exit 0
    done < <(cat "$STUB_DIR/images" 2>/dev/null)
    exit 1 ;;
  rm) exit 0 ;;
esac
exit 0
EOF
chmod +x "$bin/docker"

fails=0
fail() { echo "FAIL: $*" >&2; fails=$((fails + 1)); }

old=$(date -u -d '-2 days' +%Y-%m-%dT%H:%M:%SZ)
new=$(date -u -d '-5 minutes' +%Y-%m-%dT%H:%M:%SZ)

# reap: runs the reaper in dry-run mode against the stub world in $STUB_DIR.
reap() {
  out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_DRY_RUN=1 bash "$script" go-quicbaas-ci- 2>&1) || fail "reaper exited non-zero: $out"
}

# 1. A project whose containers are gone: its old volumes are reaped.
STUB_DIR="$work/w1"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "go-quicbaas-ci-100-1_quicbaas-certs go-quicbaas-ci-100-1 $old" \
  "go-quicbaas-ci-100-1_integration-test-results go-quicbaas-ci-100-1 $old" \
  > "$STUB_DIR/volumes"
reap
for v in go-quicbaas-ci-100-1_quicbaas-certs go-quicbaas-ci-100-1_integration-test-results; do
  case $out in *"dry   docker volume rm $v"*) ;; *) fail "case 1: orphaned volume $v was not reaped: $out" ;; esac
done

# 2. A project volume created within min-age is kept: its run may be starting.
STUB_DIR="$work/w2"; mkdir -p "$STUB_DIR"
echo "go-quicbaas-ci-200-1_quicbaas-certs go-quicbaas-ci-200-1 $new" > "$STUB_DIR/volumes"
reap
case $out in *"volume rm go-quicbaas-ci-200-1_quicbaas-certs"*) fail "case 2: a fresh volume was reaped: $out" ;; esac

# 3. Another repository's volumes and anonymous volumes are never touched.
STUB_DIR="$work/w3"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "qrdb-ci-300-1_data qrdb-ci-300-1 $old" \
  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef - $old" \
  > "$STUB_DIR/volumes"
reap
case $out in *"volume rm"*) fail "case 3: a volume outside the prefix was reaped: $out" ;; esac

# 4. A project with a running container keeps its volumes, however old.
STUB_DIR="$work/w4"; mkdir -p "$STUB_DIR"
echo "c4 go-quicbaas-ci-400-1 running $old" > "$STUB_DIR/containers"
echo "go-quicbaas-ci-400-1_quicbaas-certs go-quicbaas-ci-400-1 $old" > "$STUB_DIR/volumes"
reap
case $out in *"volume rm go-quicbaas-ci-400-1_quicbaas-certs"*) fail "case 4: a live project's volume was reaped: $out" ;; esac

# 5. When the container lookup of a project fails, its volumes are kept:
#    an empty answer from a failed docker ps is no proof the project is gone.
STUB_DIR="$work/w5"; mkdir -p "$STUB_DIR"
echo "go-quicbaas-ci-450-1_quicbaas-certs go-quicbaas-ci-450-1 $old" > "$STUB_DIR/volumes"
touch "$STUB_DIR/ps-fails"
reap
case $out in *"volume rm go-quicbaas-ci-450-1_quicbaas-certs"*) fail "case 5: a volume was reaped after its project's container lookup failed: $out" ;; esac
case $out in *"keep  volume go-quicbaas-ci-450-1_quicbaas-certs"*) ;; *) fail "case 5: the reaper did not report keeping the volume: $out" ;; esac

# 7. Orphaned buildx builders: an old one (running included) goes with its
#    state volume; a young one, another repository's one and its volume
#    stay; an old state volume with no container goes; a dry run only echoes.
bx=buildx_buildkit_go-quicbaas-ci-buildx
STUB_DIR="$work/w7"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "b1 - running $old ${bx}-700-1-unit-00 ${bx}-700-1-unit-00_state" \
  "b2 - running $new ${bx}-701-1-unit-00 ${bx}-701-1-unit-00_state" \
  "b3 - running $old buildx_buildkit_qrdb-ci-buildx-702-1-unit-00 buildx_buildkit_qrdb-ci-buildx-702-1-unit-00_state" \
  > "$STUB_DIR/containers"
printf '%s\n' \
  "${bx}-700-1-unit-00_state - $old" \
  "${bx}-701-1-unit-00_state - $new" \
  "buildx_buildkit_qrdb-ci-buildx-702-1-unit-00_state - $old" \
  "${bx}-703-1-unit-00_state - $old" \
  "buildx_buildkit_qrdb-ci-buildx-704-1-unit-00_state - $old" \
  > "$STUB_DIR/volumes"
: > "$STUB_DIR/log"
reap
for want in "dry   docker rm -f -v b1" "dry   docker volume rm ${bx}-700-1-unit-00_state" \
  "dry   docker volume rm ${bx}-703-1-unit-00_state"; do
  case $out in *"$want"*) ;; *) fail "case 7: the dry run does not echo '$want': $out" ;; esac
done
for keep in " b2" " b3" "701-1-unit-00_state" "702-1-unit-00_state" "704-1-unit-00_state"; do
  case $out in *"rm -f -v$keep"* | *"volume rm buildx_buildkit_"*"$keep"*) fail "case 7: the reaper would remove$keep: $out" ;; esac
done
while read -r line; do
  case $line in "rm "* | "volume rm "*) fail "case 7: the dry run removed something: $line" ;; esac
done < "$STUB_DIR/log"
: > "$STUB_DIR/log"
out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_LOCK_WAIT=1 bash "$script" go-quicbaas-ci- 2>&1) || fail "case 7: reaper exited non-zero: $out"
log=$(cat "$STUB_DIR/log")
for want in "rm -f -v b1" "volume rm ${bx}-700-1-unit-00_state" "volume rm ${bx}-703-1-unit-00_state"; do
  case $log in *"$want"*) ;; *) fail "case 7: the reaper did not run '$want': $log" ;; esac
done
case $log in *"rm -f -v b2"* | *"rm -f -v b3"* | *"volume rm ${bx}-701"* | *"volume rm buildx_buildkit_qrdb"*) fail "case 7: the reaper removed a young or foreign builder: $log" ;; esac

# 8. Bounded: a container whose inspect never answers is kept after
#    REAP_CMD_TIMEOUT, with a warning, and the reaper still exits 0 and goes on
#    to the next item.
STUB_DIR="$work/w8"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "h1 go-quicbaas-ci-800-1 exited $old" \
  "s1 go-quicbaas-ci-801-1 exited $old" \
  > "$STUB_DIR/containers"
echo h1 > "$STUB_DIR/hang"
out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_DRY_RUN=1 REAP_CMD_TIMEOUT=1 bash "$script" go-quicbaas-ci- 2>&1) || fail "case 8: reaper exited non-zero: $out"
case $out in *"warn  container h1 kept"*) ;; *) fail "case 8: a hung inspect was not reported as kept: $out" ;; esac
case $out in *"rm -v h1"*) fail "case 8: a container whose inspect hung was reaped: $out" ;; esac
case $out in *"dry   docker rm -v s1"*) ;; *) fail "case 8: the next project was not reaped after a hung inspect: $out" ;; esac

# 9. Bounded: once REAP_BUDGET is spent no new item starts (orphan volumes and
#    buildx builders included), a warning says so, and the reaper exits 0.
STUB_DIR="$work/w9"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "c9 go-quicbaas-ci-900-1 exited $old" \
  "b9 - running $old ${bx}-900-1-unit-00 ${bx}-900-1-unit-00_state" \
  > "$STUB_DIR/containers"
printf '%s\n' \
  "go-quicbaas-ci-901-1_quicbaas-certs go-quicbaas-ci-901-1 $old" \
  "${bx}-902-1-unit-00_state - $old" \
  > "$STUB_DIR/volumes"
out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_DRY_RUN=1 REAP_BUDGET=0 bash "$script" go-quicbaas-ci- 2>&1) || fail "case 9: reaper exited non-zero: $out"
case $out in *"::warning::reaper: the 0s budget is spent"*) ;; *) fail "case 9: no budget warning: $out" ;; esac
case $out in *"dry   docker"*) fail "case 9: an item was reaped after the budget was spent: $out" ;; esac

# 10. An image whose tag-time inspect fails is kept, however old its creation;
#     an old image whose tag time reads is reaped.
STUB_DIR="$work/w10"; mkdir -p "$STUB_DIR"
printf '%s\n' \
  "go-quicbaas-ci-it:aaa sha256:aaa $old fail" \
  "go-quicbaas-ci-it:bbb sha256:bbb $old 0001-01-01T00:00:00Z" \
  > "$STUB_DIR/images"
out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_DRY_RUN=1 bash "$script" go-quicbaas-ci- 2>&1) || fail "case 10: reaper exited non-zero: $out"
case $out in *"keep  image go-quicbaas-ci-it:aaa (its tag time could not be read"*) ;; *) fail "case 10: an image whose tag time failed was not kept: $out" ;; esac
case $out in *"image rm go-quicbaas-ci-it:aaa"*) fail "case 10: an image whose tag time failed was reaped: $out" ;; esac
case $out in *"dry   docker image rm go-quicbaas-ci-it:bbb"*) ;; *) fail "case 10: an old image was not reaped: $out" ;; esac

# 11. The runs' own tags (<image>-r<run>-<attempt>, scripts/ci-image-once.sh
#     tag), all on one image id that a container uses: the integration and
#     test-runner tags whose label a container of their run carries stay; the
#     tags of runs without such a container go (the integration image, the
#     test-runner image and the toolchain image, under REAP_TOOLCHAIN_REPO,
#     and <prefix>it); the shared tags without a run stay. Under a registry
#     name (<registry>/<owner>/<image>, as a job with IMAGE_REGISTRY names
#     them) the run tags go and the shared tags stay. Without the labelled
#     container the run's tags go too.
STUB_DIR="$work/w11"; mkdir -p "$STUB_DIR"
tr=quicbaas-devcontainer
printf '%s\n' \
  "$tr:integration-abc-r11-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "$tr:integration-abc-test-r11-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "$tr:integration-abc-test-r12-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "$tr:toolchain-abc-r11-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "$tr:toolchain-abc sha256:ccc $old 0001-01-01T00:00:00Z" \
  "$tr:integration-abc sha256:ccc $old 0001-01-01T00:00:00Z" \
  "go-quicbaas-ci-it:abc-r12-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/$tr:toolchain-abc-r11-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/$tr:toolchain-abc sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/go-quicbaas-ci-it:abc-r12-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/go-quicbaas-ci-it:abc sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/go-quicbaas-ci-it-test:abc-r12-1 sha256:ccc $old 0001-01-01T00:00:00Z" \
  "reg.invalid/o/go-quicbaas-ci-it-test:abc sha256:ccc $old 0001-01-01T00:00:00Z" \
  > "$STUB_DIR/images"
echo "u11 - running $old go-quicbaas-ci-lease-11" > "$STUB_DIR/containers"
printf '%s\n' "m11 $tr:integration-abc-r11-1" "m12 $tr:integration-abc-test-r11-1" > "$STUB_DIR/run-labels"
reap11() {
  out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" REAP_DRY_RUN=1 REAP_TOOLCHAIN_REPO=$tr bash "$script" go-quicbaas-ci- 2>&1) || fail "case 11: reaper exited non-zero: $out"
}
reap11
for keep in "$tr:integration-abc-r11-1" "$tr:integration-abc-test-r11-1"; do
  case $out in *"image rm $keep"*) fail "case 11: the tag $keep of a run in progress would go: $out" ;; esac
  case $out in *"keep  image $keep (in use: 1 container(s) of its run)"*) ;; *) fail "case 11: $keep is not kept for its run's container: $out" ;; esac
done
for gone in "$tr:integration-abc-test-r12-1" "$tr:toolchain-abc-r11-1" "go-quicbaas-ci-it:abc-r12-1"; do
  case $out in *"dry   docker image rm $gone"*) ;; *) fail "case 11: the tag $gone of a run without a container stays: $out" ;; esac
done
for gone in "reg.invalid/o/$tr:toolchain-abc-r11-1" "reg.invalid/o/go-quicbaas-ci-it:abc-r12-1" "reg.invalid/o/go-quicbaas-ci-it-test:abc-r12-1"; do
  case $out in *"dry   docker image rm $gone"*) ;; *) fail "case 11: the run tag $gone under a registry name stays: $out" ;; esac
done
for shared in "$tr:toolchain-abc" "$tr:integration-abc" "reg.invalid/o/$tr:toolchain-abc" "reg.invalid/o/go-quicbaas-ci-it:abc" "reg.invalid/o/go-quicbaas-ci-it-test:abc"; do
  case $out in *"image rm $shared"$'\n'* | *"image rm $shared") fail "case 11: the shared tag $shared would go: $out" ;; esac
done
rm -f "$STUB_DIR/run-labels"
reap11
for gone in "$tr:integration-abc-r11-1" "$tr:integration-abc-test-r11-1"; do
  case $out in *"dry   docker image rm $gone"*) ;; *) fail "case 11: without its run's container the tag $gone stays: $out" ;; esac
done

# 6. The CI Integration job tears down through the integration compose file.
ci="$root/.github/workflows/ci.yml"
td=$(sed -n '/^  integration:/,/^  [a-z][a-z-]*:$/p' "$ci" | sed -n '/- name: Tear down/,/^      - /p')
# shellcheck disable=SC2016 # the workflow's literal $IT_PROJECT
case $td in
  *'make cluster-down-integration IT_PROJECT="$IT_PROJECT"'*) ;;
  *) fail "case 6: the Integration job's Tear down does not run make cluster-down-integration with its IT_PROJECT" ;;
esac
case $td in
  *devcontainer/compose.yaml*) fail "case 6: the Integration job's Tear down still names the devcontainer compose file" ;;
esac
dn=$(cd "$root" && make -s -n cluster-down-integration IT_PROJECT=go-quicbaas-ci-500-1 2>/dev/null) || fail "case 6: make -n cluster-down-integration failed"
case $dn in
  *"-p go-quicbaas-ci-500-1 -f test/integration/docker-compose.integration.yml down --volumes"*) ;;
  *) fail "case 6: cluster-down-integration does not take the job's project down with its volumes: $dn" ;;
esac

if [ "$fails" -ne 0 ]; then
  echo "reap-stale-ci-stacks_test: $fails failure(s)" >&2
  exit 1
fi
echo "reap-stale-ci-stacks_test: ok"
