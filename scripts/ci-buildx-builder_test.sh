#!/usr/bin/env bash
# ci-buildx-builder_test.sh: drives scripts/ci-buildx-builder.sh against a
# stub docker on PATH, so no daemon is needed, and checks the workflows that
# call it.
#
# It proves:
#   1. create runs BuildKit from the pinned image, moby/buildkit v0.35.1 by
#      tag and digest, with the docker-container driver and the ci.slice,
#      default-load and network=host driver opts.
#   2. The builder name is unique to the job: it differs by run, attempt,
#      job id and matrix leg.
#   3. create records the name in $GITHUB_ENV before it creates the builder,
#      so a create that fails still leaves rm a name to remove.
#   4. rm removes the recorded builder with --force, never fails the job,
#      removes the state volume buildx rm leaves behind, and is a no-op
#      when no builder was recorded.
#   5. Every workflow job that creates a builder removes it in its last step,
#      under always(), so the builder goes at job end even on a failure.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/ci-buildx-builder.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

want_image='moby/buildkit:v0.35.1@sha256:baf6138eb8c37644800c7c913fba051e840ebb9ba13eaf92d92ef9a1712d0b4c'

bin="$work/bin"
mkdir -p "$bin"
# The stub logs each call to $STUB_DIR/log. When $STUB_DIR/create-fails
# exists, `docker buildx create` exits 1; when rm-fails exists, rm exits 1.
# `docker volume inspect` finds a volume only when state-volume exists, and
# `docker volume rm` exits 1 when volume-rm-fails exists.
cat >"$bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$STUB_DIR/log"
case "$1 $2" in
"buildx create") [ ! -f "$STUB_DIR/create-fails" ] || exit 1 ;;
"buildx rm") [ ! -f "$STUB_DIR/rm-fails" ] || exit 1 ;;
"volume inspect") [ -f "$STUB_DIR/state-volume" ] || exit 1 ;;
"volume rm") [ ! -f "$STUB_DIR/volume-rm-fails" ] || exit 1 ;;
esac
exit 0
EOF
chmod +x "$bin/docker"

fails=0
fail() {
	echo "FAIL: $*" >&2
	fails=$((fails + 1))
}

# run DIR ARGS...: runs the script in a fresh stub world; sets rc and out.
# Its knobs are BX_-prefixed because the Makefile exports RUN_ID to every recipe.
run() {
	STUB_DIR="$1"
	shift
	mkdir -p "$STUB_DIR"
	: >"$STUB_DIR/log"
	touch "$STUB_DIR/env"
	env_file="$STUB_DIR/env"
	set +e
	out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" GITHUB_ENV="$env_file" \
		GITHUB_REPOSITORY="${BX_REPO:-acme/go-quicbaas}" GITHUB_RUN_ID="${BX_RUN_ID:-700}" GITHUB_RUN_ATTEMPT="${BX_ATTEMPT:-1}" GITHUB_JOB="${BX_JOB:-unit}" \
		bash "$script" "$@" 2>&1)
	rc=$?
	set -e
}

# 1. The pinned image and the driver opts.
run "$work/w1" create 0
[ "$rc" -eq 0 ] || fail "case 1: create exited $rc: $out"
log=$(cat "$work/w1/log")
case $log in
*"--driver-opt image=$want_image "*) ;;
*) fail "case 1: create does not pin BuildKit to $want_image: $log" ;;
esac
for opt in "--driver docker-container" "--driver-opt default-load=true" \
	"--driver-opt network=host" "--driver-opt cgroup-parent=ci.slice" "--bootstrap"; do
	case $log in
	*"$opt"*) ;;
	*) fail "case 1: create does not pass $opt: $log" ;;
	esac
done
case $log in
*"image=moby/buildkit:latest"* | *"image=moby/buildkit "*) fail "case 1: create names an unpinned BuildKit image: $log" ;;
esac

# 2. One name per job: run, attempt, job id and matrix leg each change it.
name_of() { sed -n 's/^BUILDX_BUILDER=//p' "$1/env"; }
run "$work/w2a" create 0
a=$(name_of "$work/w2a")
[ "$a" = go-quicbaas-ci-buildx-700-1-unit-0 ] || fail "case 2: unexpected builder name: $a"
run "$work/w2b" create 1
b=$(name_of "$work/w2b")
BX_JOB=lint run "$work/w2c" create 0
c=$(name_of "$work/w2c")
BX_RUN_ID=701 run "$work/w2d" create 0
d=$(name_of "$work/w2d")
BX_ATTEMPT=2 run "$work/w2e" create 0
e=$(name_of "$work/w2e")
BX_REPO=acme/other run "$work/w2f" create 0
f=$(name_of "$work/w2f")
[ "$f" = other-ci-buildx-700-1-unit-0 ] || fail "case 2: the builder name does not start with the repository: $f"
uniq=$(printf '%s\n' "$a" "$b" "$c" "$d" "$e" "$f" | sort -u | wc -l)
[ "$uniq" -eq 6 ] || fail "case 2: builder names are not unique per job: $a $b $c $d $e $f"
case $(cat "$work/w2b/log") in
*"--name $b "*) ;;
*) fail "case 2: create does not name the builder $b" ;;
esac

# 3. A failed create still records the name for rm.
mkdir -p "$work/w3"
touch "$work/w3/create-fails"
run "$work/w3" create 0
[ "$rc" -ne 0 ] || fail "case 3: create succeeded although docker buildx create failed"
[ "$(name_of "$work/w3")" = go-quicbaas-ci-buildx-700-1-unit-0 ] || fail "case 3: a failed create left no BUILDX_BUILDER for rm"

# 4. rm removes the recorded builder, survives a failed rm, and no-ops when
#    no builder was recorded.
rm_run() {
	STUB_DIR="$1"
	shift
	mkdir -p "$STUB_DIR"
	: >"$STUB_DIR/log"
	set +e
	out=$(PATH="$bin:$PATH" STUB_DIR="$STUB_DIR" "$@" bash "$script" rm 2>&1)
	rc=$?
	set -e
}
bname=go-quicbaas-ci-buildx-700-1-unit-0
rm_run "$work/w4a" env BUILDX_BUILDER=$bname
[ "$rc" -eq 0 ] || fail "case 4: rm exited $rc: $out"
case $(cat "$work/w4a/log") in
"buildx rm --force $bname"*) ;;
*) fail "case 4: rm did not remove the builder with --force: $(cat "$work/w4a/log")" ;;
esac
case $(cat "$work/w4a/log") in
*"volume rm"*) fail "case 4: rm removed a state volume that does not exist: $(cat "$work/w4a/log")" ;;
esac
mkdir -p "$work/w4b"
touch "$work/w4b/rm-fails"
rm_run "$work/w4b" env BUILDX_BUILDER=$bname
[ "$rc" -eq 0 ] || fail "case 4: a failed docker buildx rm failed the job"
# 4d. The state volume buildx rm leaves behind is removed; a failed
#     volume removal warns and never fails the job.
mkdir -p "$work/w4d"
touch "$work/w4d/state-volume"
rm_run "$work/w4d" env BUILDX_BUILDER=$bname
[ "$rc" -eq 0 ] || fail "case 4d: rm exited $rc: $out"
case $(cat "$work/w4d/log") in
*"volume rm buildx_buildkit_${bname}0_state"*) ;;
*) fail "case 4d: rm left the state volume buildx_buildkit_${bname}0_state: $(cat "$work/w4d/log")" ;;
esac
mkdir -p "$work/w4e"
touch "$work/w4e/state-volume" "$work/w4e/volume-rm-fails"
rm_run "$work/w4e" env BUILDX_BUILDER=$bname
[ "$rc" -eq 0 ] || fail "case 4d: a failed docker volume rm failed the job"
case $out in
*"::warning::docker volume rm"*) ;;
*) fail "case 4d: a failed docker volume rm gave no warning: $out" ;;
esac
rm_run "$work/w4c" env -u BUILDX_BUILDER
[ "$rc" -eq 0 ] || fail "case 4: rm with no builder exited $rc"
[ ! -s "$work/w4c/log" ] || fail "case 4: rm with no builder called docker: $(cat "$work/w4c/log")"

# 5. Each job that creates a builder removes it in its last step under
#    always(). The awk prints "<job> <creates> <last step name> <last if>".
# check_workflow WF: sets wf_jobs to the number of jobs that create a builder.
check_workflow() {
	wf=$1
	wf_jobs=0
	while read -r job creates last_if last_name; do
		[ "$creates" = 1 ] || continue
		wf_jobs=$((wf_jobs + 1))
		[ "$last_name" = "Remove the ci.slice image builder (self-hosted)" ] ||
			fail "case 5: $wf job $job creates a builder but its last step is '$last_name', not the builder removal"
		case $last_if in
		*'always()'*) ;;
		*) fail "case 5: $wf job $job removes its builder without always(): $last_if" ;;
		esac
	done < <(awk '
		function flush() { if (job != "") printf "%s %d %s %s\n", job, creates, (lastif == "" ? "-" : lastif), lastname }
		/^jobs:/ { injobs = 1; next }
		injobs && /^  [A-Za-z0-9_-]+:[[:space:]]*$/ {
			flush(); job = $1; sub(/:$/, "", job); creates = 0; lastname = ""; lastif = ""; step = 0; next
		}
		injobs && /^[^ #]/ { flush(); job = ""; injobs = 0 }
		job != "" && /^      - / {
			step = 1; lastname = ""; lastif = ""
			if (match($0, /- name: /)) lastname = substr($0, RSTART + RLENGTH)
			next
		}
		job != "" && step && /^        if: / { lastif = $0; sub(/^        if: /, "", lastif); gsub(/ /, "", lastif) }
		job != "" && /ci-buildx-builder\.sh create/ { creates = 1 }
		END { flush() }
	' "$root/$wf")
}
for wf in .github/workflows/ci.yml .github/workflows/integration.yml; do
	check_workflow "$wf"
	[ "$wf_jobs" -gt 0 ] || fail "case 5: no job in $wf creates a builder"
done

if [ "$fails" -ne 0 ]; then
	echo "ci-buildx-builder_test: $fails failure(s)" >&2
	exit 1
fi
echo "ci-buildx-builder_test: ok"
