#!/bin/sh
# docs-only.sh: whether a pull request, or a push to main, changes
# documentation alone, so ci.yml can skip the stages that only code needs.
#
# It prints two lines for $GITHUB_OUTPUT:
#   docs_only  true when every changed file of the pull request (EVENT
#              pull_request, BASE_SHA) or of the push is documentation.
#   docs_push  true when that change is a push to main (EVENT push, REF
#              refs/heads/main, BEFORE the previous tip); never on a pull
#              request.
#
# A pull request whose files cannot be listed fails. A push whose files cannot
# be listed, and every other event, answers false for both: any doubt runs
# everything.
set -eu

# What documentation is. DOCS_ONLY_PATTERN in ci.yml and the push paths-ignore
# lists of signatures.yml, codeql.yml and toolchain-image.yml say the same;
# .github/workflows/testdata/ci-docs-push-tests.py compares them.
DOCS='^(docs/|changelog\.d/)|^[^/]+\.md$|(^|/)README\.md$'

# all_docs <files>: the list is not empty and grep finds no line outside DOCS
# (its status 1; a grep that fails is not an answer).
all_docs() {
	[ -n "$1" ] || return 1
	rc=0
	printf '%s\n' "$1" | grep -vE "$DOCS" >/dev/null || rc=$?
	[ "$rc" -eq 1 ]
}

# is_commit <id>: a full, non-zero commit id this repository holds.
is_commit() {
	case "$1" in
	*[!0-9a-f]*) return 1 ;;
	*[!0]*) ;;
	*) return 1 ;;
	esac
	[ "${#1}" -eq 40 ] && git cat-file -e "$1^{commit}" 2>/dev/null
}

docs_only=false
docs_push=false
if [ "${EVENT:-}" = pull_request ]; then
	if [ -z "${BASE_SHA:-}" ]; then
		echo "::error::BASE_SHA is not set for a pull_request event" >&2
		exit 1
	fi
	if ! files=$(git diff --no-renames --name-only "$BASE_SHA"...HEAD); then
		echo "::error::cannot list the files this pull request changes" >&2
		exit 1
	fi
	if all_docs "$files"; then docs_only=true; fi
	printf 'changed files:\n%s\n' "$files" >&2
elif [ "${EVENT:-}" = push ] && [ "${REF:-}" = refs/heads/main ]; then
	if is_commit "${BEFORE:-}" && files=$(git diff --name-only --no-renames "$BEFORE" HEAD) && [ -n "$files" ]; then
		if all_docs "$files"; then docs_only=true docs_push=true; fi
		printf 'changed files:\n%s\n' "$files" >&2
	else
		echo "::notice::cannot list the files this push changes, or it changes none; everything runs" >&2
	fi
fi
echo "docs only: $docs_only; docs-only push to main: $docs_push" >&2
echo "docs_only=$docs_only"
echo "docs_push=$docs_push"
