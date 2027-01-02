#!/usr/bin/env bash
# scripts/ci-image-history.sh: fail when an image carries a private address or
# a runner variable, or when the tree's build files pass a runner variable as
# a build arg or ENV.
# A pool build takes the LAN caches as BuildKit secrets, which no layer and
# no history entry keeps; a build argument's value, by contrast, is recorded
# in every RUN of the history, and an ENV in the image config. A pool-built
# image may be pushed beyond the LAN, and internal addresses stay out of
# everything public, metadata included.
#
# For each image it reads the history (every entry's command and comment) and
# the config (env, labels, command) and fails on any RFC 1918 address, on a
# history entry that passes a runner variable (DEVCACHE_*, GO_BUILD_PROXY or a
# proxy variable) as a build arg or sets one as ENV, and on a config Env that
# sets one. Only the build-arg prefix of a RUN entry (`|N NAME=value ...`
# before /bin/sh) is read for names, never the RUN script, which may name a
# variable it reads from a secret. It names the image, the history entry and
# the variable, never the address or the value.
#
# The image mode also fails on a runner-provided internal address or host
# name, exactly the values scripts/ci-mask-lan.sh masks, matched as a whole
# word, and on a credential's shape (a GitHub token, an AWS access key id, a
# PEM private key, a URL with a password). It names the class, never the value.
#
# --tree [dir] needs no docker: it checks the tracked Dockerfiles, Makefiles,
# *.mk files, scripts/*.sh, compose files and .github/ of the git work tree at
# dir (default .) for an ARG or ENV of a runner variable, a --build-arg of one,
# or one in a compose build's args map, and prints file:line and the name.
#
# --archive <file> needs no docker either: it reads the one image of a docker
# archive (an image a builder wrote to a file and no daemon holds) and runs the
# image mode's checks on it. An archive it cannot read, one without exactly one
# image, and an image without a history or a config fail the check.
#
#   usage: scripts/ci-image-history.sh <image>...
#          scripts/ci-image-history.sh --archive <file>
#          scripts/ci-image-history.sh --tree [dir]
set -euo pipefail

usage() {
	echo "usage: scripts/ci-image-history.sh <image>..." >&2
	echo "       scripts/ci-image-history.sh --archive <file>" >&2
	echo "       scripts/ci-image-history.sh --tree [dir]" >&2
	exit 2
}

if [ $# -eq 0 ]; then
	usage
fi

names='DEVCACHE_[A-Za-z0-9_]+|GO_BUILD_PROXY|HTTPS?_PROXY|https?_proxy|ALL_PROXY|all_proxy'

# names_in <text>: prints each runner variable assigned (NAME=) in text,
# once, where NAME starts the text or follows a space or a double quote.
names_in() {
	grep -oE "(^|[[:space:]\"])($names)=" <<<"$1" | grep -oE "($names)" | sort -u || :
}

# tree <dir>: the offline check of the build files in a git work tree.
tree() {
	local dir=$1 status=0 file lineno content name
	local files=(':(glob)**/*Dockerfile*' ':(glob)**/Makefile' ':(glob)**/*.mk'
		'scripts/*.sh' ':(glob)**/*compose*.yml' ':(glob)**/*compose*.yaml' '.github/'
		':(exclude)scripts/ci-image-history.sh' ':(exclude)scripts/ci-image-history_test.sh')
	local compose=(':(glob)**/*compose*.yml' ':(glob)**/*compose*.yaml')
	local argenv="^[[:space:]]*(ARG|ENV)[[:space:]]+($names)([=[:space:]]|\$)"
	local buildarg="^[^#]*--build-arg[[:space:]=]+[\"']?($names)"
	local composearg="^[[:space:]]*-?[[:space:]]*\"?($names)\"?[[:space:]]*[:=]"
	local hits
	hits=$(tree_grep "$dir" -e "$argenv" -e "$buildarg" -- "${files[@]}")
	while IFS=: read -r file lineno content; do
		[ -n "$file" ] || continue
		if [[ $content =~ $argenv ]]; then
			name=${BASH_REMATCH[2]}
		elif [[ $content =~ $buildarg ]]; then
			name=${BASH_REMATCH[1]}
		else
			continue
		fi
		echo "ci-image-history: $file:$lineno passes $name as a build arg or ENV" >&2
		status=1
	done <<<"$hits"
	hits=$(tree_grep "$dir" -e "$composearg" -- "${compose[@]}")
	while IFS=: read -r file lineno content; do
		[ -n "$file" ] || continue
		[[ $content =~ $composearg ]] || continue
		name=${BASH_REMATCH[1]}
		if in_build_args "$dir/$file" "$lineno"; then
			echo "ci-image-history: $file:$lineno passes $name as a compose build arg" >&2
			status=1
		fi
	done <<<"$hits"
	return "$status"
}

# tree_grep <dir> <git grep args>...: git grep -n -E in dir; no match is no
# output, and any other failure (not a work tree) stops the check.
tree_grep() {
	local dir=$1 rc=0
	shift
	git -C "$dir" grep -n -E "$@" || rc=$?
	if [ "$rc" -gt 1 ]; then
		echo "ci-image-history: cannot search $dir" >&2
		exit 2
	fi
}

# in_build_args <file> <line>: whether the YAML line sits directly under an
# `args:` key (a map entry or a list item).
in_build_args() {
	local -a text
	mapfile -t text <"$1"
	local i=$(($2 - 1)) hit indent l lindent
	hit=${text[$i]}
	indent=$(indent_of "$hit")
	for ((i = i - 1; i >= 0; i--)); do
		l=${text[$i]}
		[[ $l =~ ^[[:space:]]*(#|$) ]] && continue
		lindent=$(indent_of "$l")
		if ((lindent > indent)); then
			continue
		fi
		if ((lindent == indent)); then
			if [[ $hit =~ ^[[:space:]]*- && $l =~ ^[[:space:]]*args:[[:space:]]*(#.*)?$ ]]; then
				return 0
			fi
			continue
		fi
		[[ $l =~ ^[[:space:]]*args:[[:space:]]*(#.*)?$ ]]
		return
	done
	return 1
}

indent_of() {
	local s=$1
	s=${s%%[! ]*}
	echo "${#s}"
}

if [ "$1" = --tree ]; then
	[ $# -le 2 ] || usage
	tree "${2:-.}"
	exit
fi

octet='(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])'
private="(^|[^0-9.])(10\\.$octet|172\\.(1[6-9]|2[0-9]|3[01])|192\\.168)\\.$octet\\.$octet([^0-9]|\$)"
credential='(gh[pousr]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{22,}|AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----|[a-zA-Z][a-zA-Z0-9+.-]*://[^/@[:space:]:]+:[^/@[:space:]]+@)'
# The internal values of this job's environment, one per line, from the
# masking script's ::add-mask:: lines.
mask_lan=$(dirname "$0")/ci-mask-lan.sh
[ -x "$mask_lan" ] || { echo "ci-image-history: no executable $mask_lan beside it" >&2; exit 1; }
internal=$("$mask_lan" | sed -n 's/^::add-mask:://p' | sort -u)

# The line numbers of $1 that carry a runner-provided internal value.
runner_lines() {
	[ -n "$internal" ] || return 0
	{ grep -Fiwn -f <(printf '%s\n' "$internal") <<<"$1" || :; } | cut -d: -f1
}

status=0

# check_image <name> <history> <config>: sets status to 1 for each finding in
# an image's history (one entry a line, the newest first) and config (JSON).
check_image() {
	local image=$1 history=$2 config=$3 entry line name env n
	while IFS=: read -r entry _; do
		echo "ci-image-history: $image: history entry $entry carries a private address" >&2
		status=1
	done < <(grep -En "$private" <<<"$history" || :)
	while read -r entry; do
		echo "ci-image-history: $image: history entry $entry carries a runner-provided address" >&2
		status=1
	done < <(runner_lines "$history")
	while IFS=: read -r entry _; do
		echo "ci-image-history: $image: history entry $entry carries a credential" >&2
		status=1
	done < <(grep -En "$credential" <<<"$history" || :)
	if grep -Eq "$private" <<<"$config"; then
		echo "ci-image-history: $image: its config (env, labels, command) carries a private address" >&2
		status=1
	fi
	if [ -n "$(runner_lines "$config")" ]; then
		echo "ci-image-history: $image: its config (env, labels, command) carries a runner-provided address" >&2
		status=1
	fi
	if grep -Eq "$credential" <<<"$config"; then
		echo "ci-image-history: $image: its config (env, labels, command) carries a credential" >&2
		status=1
	fi
	n=0
	while IFS= read -r line; do
		n=$((n + 1))
		line=${line#"${line%%[![:space:]]*}"}
		if [[ $line =~ ^(RUN[[:space:]]+)?\|[0-9]+[[:space:]](.*)$ ]]; then
			for name in $(names_in "${BASH_REMATCH[2]%%/bin/sh*}"); do
				echo "ci-image-history: $image: history entry $n passes $name as a build arg" >&2
				status=1
			done
		fi
		env=
		if [[ $line == "ENV "* ]]; then
			env=${line#ENV }
		elif [[ $line == *"#(nop)  ENV "* ]]; then
			env=${line#*"#(nop)  ENV "}
		fi
		if [ -n "$env" ]; then
			for name in $(names_in "$env"); do
				echo "ci-image-history: $image: history entry $n sets $name as ENV" >&2
				status=1
			done
		fi
	done <<<"$history"
	if [[ $config =~ \"Env\":\[([^]]*)\] ]]; then
		for name in $(names_in "${BASH_REMATCH[1]}"); do
			echo "ci-image-history: $image: its config Env sets $name" >&2
			status=1
		done
	fi
}

# archive_config <file>: prints the config of the one image in a docker
# archive, which its manifest.json names.
archive_config() {
	local manifest name
	manifest=$(tar -xOf "$1" manifest.json) || return 1
	name=$(jq -ers 'if length == 1 and (.[0] | type == "array" and length == 1)
		then .[0][0].Config else error("the manifest does not name exactly one image") end' <<<"$manifest") || return 1
	tar -xOf "$1" -- "$name"
}

if [ "$1" = --archive ]; then
	[ $# -eq 2 ] || usage
	# docker history prints the newest entry first; the config holds it last.
	if ! image_json=$(archive_config "$2") ||
		! history=$(jq -er 'if (.history | type == "array" and length > 0)
			then .history | reverse[] | "\(.created_by // "") \(.comment // "")"
			else error("the image has no history") end' <<<"$image_json") ||
		! config=$(jq -ec '.config | objects' <<<"$image_json"); then
		echo "ci-image-history: cannot read $2" >&2
		exit 1
	fi
	check_image "$2" "$history" "$config"
	exit "$status"
fi

for image in "$@"; do
	if ! history=$(docker history --no-trunc --format '{{.CreatedBy}} {{.Comment}}' "$image") ||
		! config=$(docker image inspect --format '{{json .Config}}' "$image"); then
		echo "ci-image-history: cannot read $image" >&2
		exit 1
	fi
	check_image "$image" "$history" "$config"
done
exit "$status"
