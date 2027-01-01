#!/bin/bash
# Refuses a staged change that carries a credential: gitleaks over a commit of
# the staged tree, the way the daemon scans a pushed diff. The config and the
# ignore file are the image's own, never the checkout's, and what is found is
# redacted.
#
# It runs when QUICBAAS_HOOK_PROTECTED_PATHS is set: a profile that protects
# paths is the one whose diffs are scanned. Unset or empty: does nothing.

# shellcheck source=common.sh
. "${BASH_SOURCE[0]%/*}/common.sh" || { echo "credentials: refused: common.sh cannot be read" >&2; exit 2; }

guard=/etc/quicbaas/gitleaks

[ -n "${QUICBAAS_HOOK_PROTECTED_PATHS:-}" ] || inert "$@"
if [ ! -r "$guard/gitleaks.toml" ] || [ ! -r "$guard/.gitleaksignore" ]; then
    die "$guard does not hold the scanner's config and ignore file"
fi
command -v gitleaks >/dev/null || die "gitleaks is not installed"
snapshot
[ -n "$commit" ] || exit 0

leave_git_environment
export GIT_DIR=$git_dir GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null/no-grafts \
    GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null \
    GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.attributesFile GIT_CONFIG_VALUE_0=/dev/null
range=${parent:+$parent..}$commit
[ "$(git rev-list --count "$range" 2>/dev/null)" = 1 ] || die "git cannot read the staged commit"
gitleaks git --no-banner --redact --exit-code 1 --config "$guard/gitleaks.toml" \
    --gitleaks-ignore-path "$guard/.gitleaksignore" \
    --report-format json --report-path "$scratch/report.json" \
    --log-opts="--text --no-textconv --no-ext-diff $range" "$guard" </dev/null >/dev/null 2>&1
status=$?
[ "$status" -ne 0 ] || exit 0
# Two strings per finding: the file, then the line and the rule.
mapfile -d '' -t findings < <(jq --raw-output0 \
    '.[] | .File, "line \(.StartLine): gitleaks rule \(.RuleID)"' "$scratch/report.json" 2>/dev/null)
wait "$!" || die "gitleaks failed with status $status"
[ "${#findings[@]}" -gt 0 ] || die "gitleaks failed with status $status"
for ((i = 0; i + 1 < ${#findings[@]}; i += 2)); do
    refuse "$(quoted "${findings[i]}") carries a credential (${findings[i + 1]})"
done
