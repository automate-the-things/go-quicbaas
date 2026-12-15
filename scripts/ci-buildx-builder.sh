#!/usr/bin/env bash
# ci-buildx-builder.sh: a per-job docker-container buildx builder for the
# image builds of a CI job on a self-hosted runner.
#
#   ci-buildx-builder.sh create <job-index>   create and select the builder
#   ci-buildx-builder.sh rm                   remove the builder create made
#
# Under the default docker driver an image build runs inside dockerd, so its
# RUN steps sit in dockerd's cgroup, outside the runner host's ci.slice that
# bounds every CI container (scripts/in-toolchain-image.sh passes the same
# slice to `docker run`). A docker-container builder runs BuildKit in its own
# container, created under that slice, so the builds share the CI bound.
#
# create names the builder from the repository (the reaper's
# <repo>-ci- prefix, so scripts/reap-stale-ci-stacks.sh sweeps only this
# repository's orphaned builders), the run, its attempt, the job id and the
# matrix leg (<job-index>, strategy.job-index), so concurrent jobs on one
# Docker host never share a builder, and writes BUILDX_BUILDER to
# $GITHUB_ENV: docker compose build (bake), docker buildx build and the
# buildx-backed docker build of every later step select it. The driver opts:
#   cgroup-parent  CI_CGROUP_PARENT, default ci.slice, as in-toolchain-image.sh
#   default-load   every build result is loaded into the daemon, which runs
#                  the images, with no --load on any build line
#   network=host   the build reaches what the host reaches (a module proxy on
#                  the host's loopback, DEVCACHE_GOPROXY), as a dockerd build
#   image          BUILDKIT_IMAGE, the BuildKit image pinned by tag and digest,
#                  so no job runs an unreviewed BuildKit from a moving tag
#
# The name is unique to the job (run, attempt, job id and matrix leg).
# create writes it to $GITHUB_ENV before it creates the builder, so the
# job's always() rm step removes it even when create fails part way.
#
# The builder starts with an empty cache: every layer a job builds is built
# from scratch, where dockerd's layer cache could skip it. The toolchain image
# still skips its build when the daemon holds its tag.
#
# Every FROM in the images built this way names a registry image or an
# earlier stage: a docker-container builder cannot read an image that exists
# only in the local daemon. A build whose FROM names a locally built tag must
# stay on the default builder.
#
# rm removes the builder and its state volume. It is a no-op when create did
# not run (a GitHub-hosted runner) and never fails the job.
set -euo pipefail

name_re='^[A-Za-z0-9_-]+$'
# BuildKit v0.35.1, pinned by digest. A bump changes both parts together and
# scripts/ci-buildx-builder_test.sh with them.
BUILDKIT_IMAGE='moby/buildkit:v0.35.1@sha256:baf6138eb8c37644800c7c913fba051e840ebb9ba13eaf92d92ef9a1712d0b4c'

case ${1:-} in
create)
	index=${2:-0}
	repo=${GITHUB_REPOSITORY:?}
	name="${repo##*/}-ci-buildx-${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:-1}-${GITHUB_JOB:?}-${index}"
	name=${name//[^A-Za-z0-9_-]/-}
	cgroup_parent=${CI_CGROUP_PARENT-ci.slice}
	cgroup_parent_re='^/?[A-Za-z0-9_][A-Za-z0-9_.@:-]*(/[A-Za-z0-9_][A-Za-z0-9_.@:-]*)*$'
	opts=(--driver-opt "image=$BUILDKIT_IMAGE" --driver-opt default-load=true --driver-opt network=host)
	if [ -n "$cgroup_parent" ]; then
		if ! [[ $cgroup_parent =~ $cgroup_parent_re ]]; then
			echo "CI_CGROUP_PARENT must be a cgroup name or path such as ci.slice or /ci/builds, or empty: $cgroup_parent" >&2
			exit 2
		fi
		opts+=(--driver-opt "cgroup-parent=$cgroup_parent")
	else
		echo "::notice::CI_CGROUP_PARENT is empty; the builder runs with no cgroup parent"
	fi
	echo "BUILDX_BUILDER=$name" >>"${GITHUB_ENV:?}"
	docker buildx create --name "$name" --driver docker-container "${opts[@]}" --bootstrap
	echo "image builds use the docker-container builder $name"
	;;
rm)
	name=${BUILDX_BUILDER:-}
	if [ -z "$name" ]; then
		echo "no builder was created; nothing to remove"
		exit 0
	fi
	if ! [[ $name =~ $name_re ]]; then
		echo "BUILDX_BUILDER is not a builder name: $name" >&2
		exit 0
	fi
	docker buildx rm --force "$name" || echo "::warning::docker buildx rm $name failed"
	# buildx rm leaves the state volume when the builder's container is
	# already gone; remove it here so it never outlives the job.
	vol="buildx_buildkit_${name}0_state"
	if docker volume inspect "$vol" >/dev/null 2>&1; then
		docker volume rm "$vol" >/dev/null || echo "::warning::docker volume rm $vol failed"
	fi
	;;
*)
	echo "usage: $0 create <job-index> | rm" >&2
	exit 2
	;;
esac
