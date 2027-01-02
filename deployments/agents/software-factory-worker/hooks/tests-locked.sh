#!/bin/bash
# Refuses a bug fix that changes, deletes or renames a test the base branch
# holds. A new test file passes, and so does a test put back to the base's
# content.
#
#   tests-locked.sh          judges the staged change against HEAD
#   tests-locked.sh --edit   judges the one file of a tool call (standard input)
#
# QUICBAAS_HOOK_BUG_FIX is 1 for a bug fix, QUICBAAS_HOOK_TEST_PATHS is a JSON
# list and QUICBAAS_HOOK_BASE_BRANCH is the base branch. Without the flag or the
# test paths: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "tests-locked: refused: common.sh cannot be read" >&2; exit 2; }

if [ -z "${QUICBAAS_HOOK_BUG_FIX:-}" ] || [ -z "${QUICBAAS_HOOK_TEST_PATHS:-}" ]; then
    inert "$@"
fi
[ "$QUICBAAS_HOOK_BUG_FIX" = 1 ] || die "QUICBAAS_HOOK_BUG_FIX is not 1"
tests=() staged=() changed=()
read_list QUICBAAS_HOOK_TEST_PATHS tests
base_ref=refs/remotes/origin/${QUICBAAS_HOOK_BASE_BRANCH:-}
git check-ref-format "$base_ref" 2>/dev/null || die "QUICBAAS_HOOK_BASE_BRANCH names no branch"

# read_base DIR sets base to the base branch's commit in the repository at DIR.
read_base() {
    base=$(git -C "$1" rev-parse --verify --quiet "$base_ref^{commit}") ||
        die "$base_ref is not in this repository, so the locked tests cannot be read"
}

locked() { refuse "$(quoted "$1") is a test the base branch holds, and a bug fix may only add tests"; }

if [ "${1:-}" = --edit ]; then
    read_edit
    for i in ${edit_paths[@]+"${!edit_paths[@]}"}; do
        covered "${edit_paths[i]}" ${tests[@]+"${tests[@]}"} || continue
        read_base "${edit_roots[i]}"
        held=$(GIT_LITERAL_PATHSPECS=1 git --no-replace-objects -C "${edit_roots[i]}" \
            ls-tree --full-tree --object-only "$base" -- "${edit_paths[i]}" 2>/dev/null) ||
            die "git cannot read the base branch"
        [ -z "$held" ] || locked "${edit_paths[i]}"
    done
    exit
fi

read_base .
read_head
staged_paths staged "$against"
# What the base holds and the index changes, deletes or renames away.
staged_paths changed "$base" --diff-filter=a
declare -A differs=()
for path in ${changed[@]+"${changed[@]}"}; do
    differs["x$path"]=1
done
for path in ${staged[@]+"${staged[@]}"}; do
    if [ -n "${differs["x$path"]:-}" ] && covered "$path" ${tests[@]+"${tests[@]}"}; then
        locked "$path"
    fi
done
