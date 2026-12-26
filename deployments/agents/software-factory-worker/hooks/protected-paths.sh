#!/bin/bash
# Refuses a change to a path the project's profile protects.
#
#   protected-paths.sh          judges the staged change against HEAD
#   protected-paths.sh --edit   judges the one file of a tool call (standard input)
#
# QUICBAAS_HOOK_PROTECTED_PATHS is a JSON list. Unset or empty: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "protected-paths: refused: common.sh cannot be read" >&2; exit 2; }

[ -n "${QUICBAAS_HOOK_PROTECTED_PATHS:-}" ] || inert "$@"
protected=()
read_list QUICBAAS_HOOK_PROTECTED_PATHS protected

if [ "${1:-}" = --edit ]; then
    read_edit
    paths=(${edit_paths[@]+"${edit_paths[@]}"})
else
    read_head
    staged_paths paths "$against"
fi
for path in ${paths[@]+"${paths[@]}"}; do
    if covered "$path" ${protected[@]+"${protected[@]}"}; then
        refuse "$(quoted "$path") is a protected path of this project"
    fi
done
