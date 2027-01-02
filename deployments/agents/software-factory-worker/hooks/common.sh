# shellcheck shell=bash disable=SC2034 # a sourcing hook reads what is set here
# What the profile hooks share. Each hook sources this file; it is not run.
#
# A hook refuses with exit status 2, the one status Claude Code reads as "do
# not run this edit"; git reads any status but 0 as a refusal. An error of the
# hook itself is a refusal too, never a pass.

set -uo pipefail

rule=${0##*/}
rule=${rule%.sh}
refused=0
scratch=
worktree=
git_dir=

# refuse prints one line that names the rule, and lets the hook go on so that
# it can name every refusal.
refuse() {
    printf '%s: refused: %s\n' "$rule" "$1" >&2
    refused=1
}

# die refuses for an error of the hook itself.
die() {
    refuse "$1"
    exit 2
}

# finish removes what the hook made and makes every failure status 2.
finish() {
    local status=$?
    trap - EXIT
    if [ -n "$worktree" ]; then
        git --git-dir="$git_dir" worktree remove --force "$worktree" >/dev/null 2>&1
        rm -rf -- "${worktree:?}" || status=2
    fi
    if [ -n "$scratch" ]; then
        rm -rf -- "${scratch:?}" || status=2
    fi
    if [ "$status" -ne 0 ] || [ "$refused" -ne 0 ]; then
        exit 2
    fi
    exit 0
}
trap finish EXIT
trap 'exit 2' HUP INT TERM

# quoted prints a path or a command on one line, whatever it holds.
quoted() { printf '%q' "$1"; }

# read_list NAME ARRAY reads the setting NAME, a JSON list of strings, into
# ARRAY. An unset or empty setting is an empty list.
read_list() {
    local -n list_ref=$2
    local value=${!1:-}
    list_ref=()
    [ -n "$value" ] || return 0
    jq -es 'length == 1 and (.[0] | type == "array" and all(.[]; type == "string"))' \
        <<<"$value" >/dev/null 2>&1 || die "$1 is not a JSON list of strings, or jq cannot run"
    mapfile -d '' -t list_ref < <(jq --raw-output0 '.[]' <<<"$value" 2>/dev/null)
    wait "$!" || die "$1 cannot be read"
}

# covered PATH ENTRY... reports whether an entry covers PATH: an entry that ends
# in "/" is a prefix, any other is one exact path, and a blank one matches
# nothing.
covered() {
    local LC_ALL=C path=$1 entry
    shift
    for entry in "$@"; do
        [[ $entry =~ [^[:space:]] ]] || continue
        if [[ $path == "$entry" ]] || [[ $entry == */ && $path == "$entry"* ]]; then
            return 0
        fi
    done
    return 1
}

# read_head sets parent to the commit the staged change is judged against, or
# to nothing for the first commit of a repository, and against to its tree.
read_head() {
    local branch
    if parent=$(git rev-parse --verify --quiet 'HEAD^{commit}'); then
        against=$parent
        return 0
    fi
    parent=
    branch=$(git symbolic-ref --quiet HEAD) || die "HEAD cannot be read"
    if git show-ref --verify --quiet "$branch"; then
        die "HEAD names no commit"
    fi
    against=$(git hash-object -t tree /dev/null) || die "git cannot name the empty tree"
}

# staged_paths ARRAY TREE [OPTION...] lists every path the index changes
# against TREE. A rename is a delete and an add, so both of its sides are listed.
staged_paths() {
    local -n paths_ref=$1
    local tree=$2
    shift 2
    mapfile -d '' -t paths_ref < <(git --no-replace-objects diff-index --cached -z --no-renames \
        --no-relative --ignore-submodules=none --name-only "$@" "$tree" -- 2>/dev/null)
    wait "$!" || die "git cannot list the staged change"
}

# snapshot sets commit to a commit of the staged tree on top of HEAD. It is on
# no branch. It is made from a copy of the index, so the index is not written.
# commit is empty when nothing is staged.
snapshot() {
    local index tree held
    read_head
    index=$(git rev-parse --path-format=absolute --git-path index) || die "git cannot name the index"
    git_dir=$(git rev-parse --absolute-git-dir) || die "git cannot name the repository"
    scratch=$(mktemp -d) || die "no scratch directory can be made"
    if [ -e "$index" ]; then
        cp -- "$index" "$scratch/index" || die "the index cannot be copied"
    fi
    tree=$(GIT_INDEX_FILE=$scratch/index git write-tree 2>/dev/null) || die "git cannot write the staged tree"
    held=$(git rev-parse --verify --quiet "$against^{tree}") || die "the tree of HEAD cannot be read"
    commit=
    [ "$tree" != "$held" ] || return 0
    commit=$(GIT_AUTHOR_NAME=hook GIT_AUTHOR_EMAIL=hook@invalid GIT_COMMITTER_NAME=hook GIT_COMMITTER_EMAIL=hook@invalid \
        git commit-tree ${parent:+-p "$parent"} -m "$rule" "$tree" 2>/dev/null) || die "git cannot commit the staged tree"
}

# leave_git_environment drops what git set for the commit that runs the hook
# (its index above all), so a command run from here cannot write to it. The
# container's own git configuration stays: a project's private modules are
# reached through GIT_CONFIG_COUNT, and a lint command needs them.
leave_git_environment() {
    local names name
    names=$(git rev-parse --local-env-vars) || die "git cannot name its environment"
    for name in $names; do
        [ "$name" = GIT_CONFIG_COUNT ] || unset "$name"
    done
}

# read_edit reads the tool call an agent CLI sends on standard input and sets
# edit_roots and edit_paths: each repository and the path in it that the edit
# writes. A symbolic link is judged under its own name and under the file it
# leads to. A file in no repository gives none.
read_edit() {
    local fields file folder real candidate top
    edit_roots=()
    edit_paths=()
    leave_git_environment
    mapfile -d '' -t fields < <(jq --raw-output0 '
        (.tool_input.file_path // .tool_input.notebook_path | strings | select(. != "")),
        (.cwd // "" | strings)' 2>/dev/null)
    wait "$!" || die "the tool call cannot be read"
    [ "${#fields[@]}" -eq 2 ] || die "the tool call names no file"
    file=${fields[0]}
    if [[ $file != /* ]]; then
        [ -n "${fields[1]}" ] || die "the tool call names a relative file and no directory"
        file=${fields[1]}/$file
    fi
    IFS= read -r -d '' folder < <(realpath -z -m -- "${file%/*}/") || die "the edited file cannot be resolved"
    IFS= read -r -d '' real < <(realpath -z -m -- "$file") || die "the edited file cannot be resolved"
    for candidate in "${folder%/}/${file##*/}" "$real"; do
        top=${candidate%/*}
        while [ -n "$top" ] && [ ! -e "$top/.git" ]; do
            top=${top%/*}
        done
        [ -e "$top/.git" ] || continue
        [ "$(git -C "$top/" rev-parse --is-inside-work-tree 2>/dev/null)" = true ] ||
            die "git cannot read the repository of $(quoted "$candidate")"
        edit_roots+=("$top/")
        edit_paths+=("${candidate#"$top"/}")
        [ "$candidate" != "$real" ] || break
    done
}

# inert ends a hook whose setting is unset. An agent CLI's tool call is read to
# its end first, so the CLI does not write to a closed pipe.
inert() {
    if [ "${1:-}" = --edit ]; then
        cat >/dev/null
    fi
    exit 0
}
