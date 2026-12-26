#!/bin/bash
# Refuses a staged change that the project's format commands would change, or
# that a format or lint command fails on. The commands run in a throwaway
# worktree of the staged tree, beside the checkout, so a path relative to it
# leads where it leads from the checkout, which is never written.
#
# QUICBAAS_HOOK_FORMAT and QUICBAAS_HOOK_LINT are JSON lists of shell commands.
# Unset or empty: does nothing.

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
worktree=$(mktemp -d "${checkout%/*}/.quicbaas-hook-XXXXXXXX") || die "no worktree can be made beside the checkout"
git --git-dir="$git_dir" -c core.hooksPath=/dev/null worktree add --quiet --detach "$worktree" "$commit" \
    >/dev/null 2>&1 || die "git cannot check out the staged tree"

# run COMMAND runs one command in the worktree, without the hooks' settings: a
# commit the command makes somewhere else is not this task's.
run() (
    unset "${!QUICBAAS_HOOK_@}"
    cd "$worktree" && exec sh -c "$1" </dev/null >/dev/null 2>&1
)

for command in ${format[@]+"${format[@]}"}; do
    run "$command" || refuse "the format command $(quoted "$command") failed with status $?"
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
    run "$command" || refuse "the lint command $(quoted "$command") failed with status $?"
done
