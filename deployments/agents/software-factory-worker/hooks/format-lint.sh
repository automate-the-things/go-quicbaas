#!/bin/bash
# Refuses a staged change that the project's format commands would change, or
# that a format or lint command fails on. The commands run in a throwaway
# worktree of the staged tree, in the scratch directory, so the checkout and the
# folder it is in are never written. The checkout's neighbours are linked beside
# the worktree, so ../name leads where it leads from the checkout.
#
# QUICBAAS_HOOK_FORMAT and QUICBAAS_HOOK_LINT are JSON lists of shell commands.
# Unset or empty: does nothing.

# The seconds one command may run: one that hangs refuses the commit.
limit=600

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "format-lint: refused: common.sh cannot be read" >&2; exit 2; }

if [ -z "${QUICBAAS_HOOK_FORMAT:-}" ] && [ -z "${QUICBAAS_HOOK_LINT:-}" ]; then
    inert "$@"
fi
format=() lint=()
read_list QUICBAAS_HOOK_FORMAT format
read_list QUICBAAS_HOOK_LINT lint
[ $((${#format[@]} + ${#lint[@]})) -gt 0 ] || exit 0
snapshot
[ -n "$commit" ] || exit 0

checkout=$(git rev-parse --show-toplevel) || die "git cannot name the checkout"
leave_git_environment
neighbours=$scratch/tree
worktree=$neighbours/${checkout##*/}
mkdir -- "$neighbours" || die "no worktree can be made in the scratch directory"
shopt -s nullglob dotglob
for neighbour in "${checkout%/*}"/*; do
    [ "$neighbour" -ef "$checkout" ] || ln -s -- "$neighbour" "$neighbours/" ||
        die "$(quoted "$neighbour") cannot be linked beside the worktree"
done
shopt -u nullglob dotglob
git --git-dir="$git_dir" -c core.hooksPath=/dev/null worktree add --quiet --detach "$worktree" "$commit" \
    >/dev/null 2>&1 || die "git cannot check out the staged tree"

# run KIND COMMAND runs one command in the worktree and refuses when it fails or
# does not end in time. It runs without the hooks' settings: a commit the
# command makes somewhere else is not this task's.
run() {
    local status=0 started=$SECONDS
    (
        unset "${!QUICBAAS_HOOK_@}"
        cd "$worktree" && exec timeout -k 10 "$limit" sh -c "$2" </dev/null >/dev/null 2>&1
    ) || status=$?
    case $status in
    0) return 0 ;;
    124 | 137)
        if [ $((SECONDS - started)) -ge "$limit" ]; then
            refuse "the $1 command $(quoted "$2") did not finish within $limit seconds"
            return 0
        fi
        ;;
    esac
    refuse "the $1 command $(quoted "$2") failed with status $status"
}

for command in ${format[@]+"${format[@]}"}; do
    run "format" "$command"
done
[ "$refused" -eq 0 ] || exit 2
mapfile -d '' -t changed < <(git -C "$worktree" --no-replace-objects -c core.fsmonitor=false status --porcelain -z \
    --no-renames --untracked-files=all 2>/dev/null)
wait "$!" || die "git cannot list what the format commands changed"
for entry in ${changed[@]+"${changed[@]}"}; do
    refuse "$(quoted "${entry:3}") is not formatted: the project's format commands change it"
done
[ "$refused" -eq 0 ] || exit 2
for command in ${lint[@]+"${lint[@]}"}; do
    run "lint" "$command"
done
