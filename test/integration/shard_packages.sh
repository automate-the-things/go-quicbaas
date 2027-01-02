#!/bin/sh
# shard_packages.sh selects the integration packages, and the tests of a
# package split by file, that one CI shard runs.
#
#   shard_packages.sh SHARD        read package import paths on stdin, one per
#                                  line (the last line may lack its newline),
#                                  and print the ones shard SHARD runs
#   shard_packages.sh --list       print the shard names, in order
#   shard_packages.sh --run SHARD  print the go test -run pattern of SHARD:
#                                  for a file-split shard (cli-N, iam-N,
#                                  core-N) one line ^(TestA|TestB|...)$ of
#                                  the Test funcs in that shard's files; for
#                                  every other shard nothing
#   shard_packages.sh --files SHARD
#                                  print the test files of its package that
#                                  file-split shard SHARD runs, one per line;
#                                  for every other shard nothing
#   shard_packages.sh --excluded [PKG]
#                                  print the test files of
#                                  test/integration/PKG, cli (the default) or
#                                  cluster, that no shard runs (cli_excluded,
#                                  cluster_excluded), one per line; any other
#                                  PKG exits 2
#   shard_packages.sh --select     read repository-relative file paths on
#                                  stdin and print, in --list order, the
#                                  shards that run them: a test file of
#                                  test/integration/cli selects the one cli
#                                  shard whose cli_files lists it when no
#                                  other file of the package can reach what
#                                  it declares, now or in the base revision
#                                  SHARD_SELECT_BASE names (cli_owners;
#                                  without a readable base, every cli
#                                  shard); every other file
#                                  of test/integration/cli selects every cli
#                                  shard, because the seven share one package,
#                                  its TestMain and its helpers; a file in any
#                                  other test/integration/ package directory
#                                  selects that package's shard, or all the
#                                  shards of its split. A path outside
#                                  test/integration/<dir>/ selects nothing
#                                  here; scripts/ci-integration-shards.py
#                                  decides it
#
# The shards split the suite so each fits its own job limit (#3002), and are
# balanced by measured test time (#3054, #3482):
#   cli-1 .. cli-7     the package ending /test/integration/cli, each running
#                      only the Test funcs of its own test files (cli_files)
#   iam-1, iam-2       the package ending /test/integration/iam, split by test
#                      file the same way (iam_files)
#   core-1 .. core-3   the package ending /test/integration/cluster, split by
#                      test file (cluster_files)
#   rest2-1 .. rest2-3 the packages named in in_shard's rest2-N lists
#   rest1-1, rest1-3   the packages named in in_shard's lists of those names
#   rest1-2            every other package: the catch-all, where a new
#                      package lands
#
# An empty SHARD prints every package unchanged (the whole suite). An unknown
# shard and a missing argument exit 2. A shard that selects no package exits 1:
# a renamed package must not leave a green shard that ran nothing. Likewise
# --run exits 1 when a listed file is missing or a file-split shard's files
# hold no Test func. test/buildgates/cli_shards_test.go checks, for each
# file-split package, that every Test func falls in exactly one of its shards,
# and that every test FILE is listed in exactly one of its shards (or, for
# cli and cluster, named in cli_excluded or cluster_excluded).
#
# Run by the integration-test service (docker-compose.integration.yml) and by
# run_packages.sh with QUICBAAS_TEST_SHARD; tested by shard_packages_test.sh and
# test/buildgates/ci_integration_partition_test.go.
set -eu

# Measured test seconds per shard (#3482): the sum of its packages', or its
# files', test times, as the mean of four green merge-queue runs. A job adds a
# fixed part of about 400 s (setup, image downloads, cluster start, building,
# teardown) that no list can move:
#   cli-1 152  cli-2 151  cli-3 153  cli-4 152  cli-5 153  cli-6 151
#   cli-7 154  iam-1 98  iam-2 104  core-1 132  core-2 130  core-3 132
#   rest1-1 124  rest1-2 159  rest1-3 144  rest2-1 136  rest2-2 140  rest2-3 157
# Added after the measurement, so not in these times: kms_tenant_test.go
# (cli-1), user_uniqueness_test.go (iam-1) and the package kubernetes-cri
# (rest1-2, the catch-all).
SHARDS='cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7 iam-1 iam-2 core-1 core-2 core-3 rest1-1 rest1-2 rest1-3 rest2-1 rest2-2 rest2-3'

usage() {
	echo "usage: shard_packages.sh SHARD < packages | shard_packages.sh --list | shard_packages.sh --run SHARD | shard_packages.sh --files SHARD | shard_packages.sh --excluded [cli|cluster] | shard_packages.sh --select < files" >&2
	echo "shards: $SHARDS (empty: every package)" >&2
}

unknown() {
	echo "shard_packages.sh: unknown shard '$1'; valid shards: $SHARDS" >&2
	exit 2
}

# The seven lists are balanced by the times above (#3482).
# cli_files prints the test files of test/integration/cli that cli shard $1
# runs. A file with exactly the integration build tag is in one list; every
# other cli test file is in cli_excluded.
cli_files() {
	case "$1" in
	cli-1)
		echo backup_test.go agent_catalog_test.go cache_test.go \
			cli_e2e_test.go dek_tenant_test.go fleet_test.go iam_policy_test.go \
			iam_user_role_bindings_test.go kms_tenant_test.go kms_test.go \
			orchestrator_test.go policy_documents_test.go \
			runner_tenant_admin_test.go secrets_test.go
		;;
	cli-2)
		echo account_test.go data_crosstransport_test.go iam_admin_test.go \
			iam_invite_test.go iam_tenant_test.go
		;;
	cli-3)
		echo dek_path_retired_test.go fleet_placement_consent_test.go \
			iam_audit_test.go iam_mfa_test.go iam_pep_test.go \
			iam_user_ids_test.go main_test.go orchestrator_inference_test.go \
			plaintext_credentials_test.go xkms_login_exchange_test.go
		;;
	cli-4)
		echo attestation_verifier_test.go barrier_seal_test.go \
			call_deadline_test.go iam_federation_test.go timeseries_test.go
		;;
	cli-5)
		echo attestation_measured_launch_test.go barrier_ports_test.go \
			barrier_start_config_test.go cluster_ops_test.go \
			command_output_test.go credential_probe_test.go crypto_test.go \
			iam_app_test.go iam_gdpr_test.go iam_session_test.go \
			messaging_test.go objectstorage_test.go runner_admin_cert_test.go \
			runner_trust_paths_test.go scheduler_test.go \
			session_token_write_test.go transaction_test.go vector_test.go
		;;
	cli-6)
		echo barrier_test.go ca_test.go ceremony_test.go \
			dynamic_secrets_test.go registry_test.go secrets_seal_test.go
		;;
	cli-7)
		echo credential_test.go data_test.go rag_test.go
		;;
	esac
}

# iam_files prints the test files of test/integration/iam that iam shard $1
# runs. Every iam test file is in exactly one list; none is excluded.
iam_files() {
	case "$1" in
	iam-1)
		echo admin_assignment_retry_test.go audit_test.go cli_test.go \
			dpop_test.go fixture_roles_test.go gdpr_by_id_tenant_test.go \
			iam_register_self_test.go identity_test.go mfa_test.go \
			multiprotocol_test.go oauth2_client_certificate_test.go \
			pep_batch_mixed_test.go pep_test.go piv_invite_test.go \
			policy_test.go session_refresh_test.go session_test.go \
			user_suspend_test.go user_uniqueness_test.go
		;;
	iam-2)
		echo admin_test.go app_test.go auth_cluster_test.go \
			auth_views_a_test.go auth_views_d_test.go auth_views_e_test.go \
			auth_views_r_test.go auth_views_s_test.go authorization_test.go \
			daemon_rest_guard_test.go \
			gdpr_test.go grpc_unmapped_test.go iam_test.go oidc_test.go \
			session_guard_test.go shared_tenant_test.go tenant_provision_test.go \
			tenant_test.go
		;;
	esac
}

# cluster_files prints the test files of test/integration/cluster that core
# shard $1 runs. a_qrdb_cluster_test.go must meet a fresh cluster, so it is
# first in core-1. cross_node_token_test.go and multiprotocol_test.go also need
# the grpc build tag: they are listed so that they run if the suite's tags ever
# include it. Every other cluster test file is in cluster_excluded.
cluster_files() {
	case "$1" in
	core-1)
		echo a_qrdb_cluster_test.go cluster_consistency_test.go \
			create_if_absent_cluster_test.go e2e_cluster_test.go poll_test.go \
			scheduler_proof_tag_test.go
		;;
	core-2)
		echo cluster_management_test.go cluster_principals_more_test.go \
			cluster_shard_operations_test.go cluster_test.go \
			deployment_proof_tag_test.go leader_election_test.go main_test.go \
			multiprotocol_test.go transaction_create_if_absent_cluster_test.go
		;;
	core-3)
		echo cluster_failure_test.go cluster_lifecycle_test.go \
			cluster_principals_test.go cluster_tls_helpers_test.go \
			cross_node_token_test.go failover_integration_test.go \
			failover_test.go rebalancing_e2e_test.go sigkill_durability_test.go
		;;
	esac
}

# split_package prints the directory, under test/integration, of the package
# file-split shard $1 splits, and nothing for a package shard.
split_package() {
	case "$1" in
	cli-*) echo cli ;;
	iam-*) echo iam ;;
	core-*) echo cluster ;;
	esac
}

# split_files prints the test files file-split shard $1 runs.
split_files() {
	case "$1" in
	cli-*) cli_files "$1" ;;
	iam-*) iam_files "$1" ;;
	core-*) cluster_files "$1" ;;
	esac
}

# known exits 0 when $1 is a shard name in SHARDS.
known() {
	for s in $SHARDS; do
		[ "$s" = "$1" ] && return 0
	done
	return 1
}

# cli_excluded prints the test files of test/integration/cli that no cli shard
# runs. No CI job runs them, and none is added; each needs an Ollama model
# backend:
#   embedding_test.go, ollama_test.go  build tag `integration && ollama`;
#       `ollama` is in no Makefile tag set, so they compile only on demand:
#       go test -tags 'integration ollama' ./test/integration/cli/
#   orchestrator_inference_ollama_test.go  build tag `integration && rag`;
#       it compiles in every cli shard (rag is an integration build tag) but
#       no -run pattern selects it; run on demand by
#       make integration-test-orchestrator
cli_excluded() {
	echo embedding_test.go ollama_test.go orchestrator_inference_ollama_test.go
}

# cluster_excluded prints the test files of test/integration/cluster that no
# core shard runs. Each has a build tag of its own, in no Makefile tag set of
# the suite, and its own make target against its own stack:
#   deployment_proof_test.go  build tag `integration && deployment_proof`
#   scheduler_leader_test.go  build tag `integration && scheduler_proof`
cluster_excluded() {
	echo deployment_proof_test.go scheduler_leader_test.go
}

if [ $# -lt 1 ]; then
	usage
	exit 2
fi

shard=$1

if [ "$shard" = --list ]; then
	echo "$SHARDS"
	exit 0
fi

if [ "$shard" = --excluded ]; then
	case "${2-cli}" in
	cli) excluded=$(cli_excluded) ;;
	cluster) excluded=$(cluster_excluded) ;;
	*)
		usage
		exit 2
		;;
	esac
	for f in $excluded; do
		echo "$f"
	done
	exit 0
fi

if [ "$shard" = --files ]; then
	if [ $# -lt 2 ]; then
		usage
		exit 2
	fi
	[ -z "$2" ] && exit 0
	known "$2" || unknown "$2"
	for f in $(split_files "$2"); do
		echo "$f"
	done
	exit 0
fi

if [ "$shard" = --run ]; then
	if [ $# -lt 2 ]; then
		usage
		exit 2
	fi
	run=$2
	[ -z "$run" ] && exit 0
	known "$run" || unknown "$run"
	pkg=$(split_package "$run")
	[ -z "$pkg" ] && exit 0
	dir=$(dirname "$0")/$pkg
	names=''
	for f in $(split_files "$run"); do
		if [ ! -f "$dir/$f" ]; then
			echo "shard_packages.sh: shard '$run' lists $f, which is not in $dir" >&2
			exit 1
		fi
		found=$(sed -n 's/^func \(Test[A-Za-z0-9_]*\)(t \*testing\.T) {$/\1/p' "$dir/$f")
		names="$names $found"
	done
	pattern=''
	# shellcheck disable=SC2086 # one Test func name per word.
	for n in $(printf '%s\n' $names | LC_ALL=C sort); do
		pattern="${pattern:+$pattern|}$n"
	done
	if [ -z "$pattern" ]; then
		echo "shard_packages.sh: shard '$run' files hold no Test func; a shard must not run nothing" >&2
		exit 1
	fi
	echo "^($pattern)\$"
	exit 0
fi

# in_shard PKG SHARD exits 0 when shard SHARD runs package PKG.
in_shard() {
	case "$1" in
	*/test/integration/cli) owners='cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7' ;;
	*/test/integration/iam) owners='iam-1 iam-2' ;;
	*/test/integration/cluster) owners='core-1 core-2 core-3' ;;
	*/test/integration/api/grpc | */test/integration/auth | \
		*/test/integration/cache | */test/integration/certfixture | \
		*/test/integration/containerruntime | \
		*/test/integration/dataplane | \
		*/test/integration/fleet_enrollment | \
		*/test/integration/iam/bootstrap | \
		*/test/integration/observability | \
		*/test/integration/orchestration | \
		*/test/integration/orchestration_gpu | \
		*/test/integration/orchestrator | \
		*/test/integration/orchestrator/embeddedspawn | \
		*/test/integration/raft | */test/integration/seal | \
		*/test/integration/standalone | \
		*/test/integration/tenantbarrier | \
		*/test/integration/transport) owners=rest1-1 ;;
	*/test/integration/iac-contract | */test/integration/login | \
		*/test/integration/messaging | */test/integration/node-package | \
		*/test/integration/project | */test/integration/scheduler | \
		*/test/integration/vector | \
		*/test/integration/workerimage) owners=rest1-3 ;;
	*/test/integration/api/rest | */test/integration/backup | \
		*/test/integration/helpers | */test/integration/mcp | \
		*/test/integration/multiprotocol | \
		*/test/integration/openapi-generated | \
		*/test/integration/parameter_store | \
		*/test/integration/plugin_ingress | */test/integration/routing | \
		*/test/integration/services | \
		*/test/integration/state-backend) owners=rest2-1 ;;
	*/test/integration/durability | */test/integration/init | \
		*/test/integration/kms | \
		*/test/integration/kubernetes_build_tag | \
		*/test/integration/secrets | */test/integration/server | \
		*/test/integration/session_attach | \
		*/test/integration/storage/object | \
		*/test/integration/timeseries | \
		*/test/integration/transactions) owners=rest2-2 ;;
	*/test/integration/batch | */test/integration/certfixture/cmd | \
		*/test/integration/embedded | */test/integration/lifecycle | \
		*/test/integration/plugin_namespace | \
		*/test/integration/vector/grpcauthz) owners=rest2-3 ;;
	*) owners=rest1-2 ;;
	esac
	for o in $owners; do
		[ "$o" = "$2" ] && return 0
	done
	return 1
}

# narrowable PATH exits 0 when every name PATH declares at top level is a
# `func Name(` or a `type Name` that no .go file of $cdir other than
# $cdir/$base names (a comment naming it counts). It exits 1 when PATH
# declares a method, TestMain, init, a var, a const or a type block, a name
# another file names, or cannot be read.
narrowable() {
	decl=$(sed -n -e '/^func (/p' -e '/^func init(/p' -e '/^func TestMain(/p' \
		-e '/^var/p' -e '/^const/p' -e '/^type (/p' "$1") || return 1
	[ -z "$decl" ] || return 1
	names=$(sed -n -e 's/^func \([A-Za-z_][A-Za-z0-9_]*\)[[(].*/\1/p' \
		-e 's/^type \([A-Za-z_][A-Za-z0-9_]*\).*/\1/p' "$1") || return 1
	alt=''
	for x in $names; do
		alt="${alt:+$alt|}$x"
	done
	[ -n "$alt" ] || return 0
	set --
	for o in "$cdir"/*.go; do
		[ "$o" = "$cdir/$base" ] || set -- "$@" "$o"
	done
	[ $# -gt 0 ] || return 0
	used=$(sed -En "/(^|[^A-Za-z0-9_])($alt)([^A-Za-z0-9_]|\$)/{p;q;}" "$@") || return 1
	[ -z "$used" ]
}

# cli_owners FILE prints the cli shards a change to test/integration/cli/FILE
# needs (#3499). It prints the one cli shard whose cli_files lists FILE when
# FILE is there, is narrowable (above) as it is now, and was narrowable in
# the base revision SHARD_SELECT_BASE names (a git commit; a FILE the base
# lacks is new and has nothing to remove; one its tree lists but whose
# content cannot be read is not new): then only that shard's tests can
# reach the change, and the change removed no TestMain, init, var or method
# the other shards ran with. A change that breaks the package's build still
# fails in that shard, which compiles every file. It prints every cli shard
# when FILE is in no list or in more than one, is missing (deleted), either
# revision of it is not narrowable, or the base revision cannot be read
# (SHARD_SELECT_BASE unset or not a commit of the repository holding FILE,
# or FILE listed there but its content unreadable).
cli_owners() {
	every='cli-1 cli-2 cli-3 cli-4 cli-5 cli-6 cli-7'
	base=$1
	home=''
	n=0
	for c in $every; do
		for x in $(cli_files "$c"); do
			if [ "$x" = "$base" ]; then
				home=$c
				n=$((n + 1))
			fi
		done
	done
	cdir=$(dirname "$0")/cli
	if [ "$n" -ne 1 ] || [ ! -f "$cdir/$base" ] || ! narrowable "$cdir/$base"; then
		echo "$every"
		return 0
	fi
	rev=${SHARD_SELECT_BASE:-}
	if [ -z "$rev" ] || ! git -C "$cdir" cat-file -e "$rev^{commit}" 2>/dev/null; then
		echo "$every"
		return 0
	fi
	# The base tree says whether FILE was there: a FILE it lists must be read
	# and narrowable, and a blob that cannot be read (a partial clone, a
	# missing object) is no new file.
	if ! listed=$(git -C "$cdir" ls-tree --name-only "$rev" -- "./$base" 2>/dev/null); then
		echo "$every"
		return 0
	fi
	if [ -n "$listed" ]; then
		old=$(mktemp) || {
			echo "$every"
			return 0
		}
		if ! git -C "$cdir" show "$rev:./$base" >"$old" 2>/dev/null || ! narrowable "$old"; then
			rm -f "$old"
			echo "$every"
			return 0
		fi
		rm -f "$old"
	fi
	echo "$home"
}

# --select: the shards that run each changed file
# (scripts/ci-integration-shards.py, #3518). A testdata directory belongs to
# the package above it.
if [ "$shard" = --select ]; then
	picked=' '
	while IFS= read -r f || [ -n "$f" ]; do
		case "$f" in
		test/integration/*/*) ;;
		*) continue ;;
		esac
		dir=${f%/*}
		case "$dir" in
		*/testdata/* | */testdata) dir=${dir%%/testdata*} ;;
		esac
		if [ "$dir" = test/integration/cli ]; then
			owners=$(cli_owners "${f##*/}")
		else
			owners=''
			for c in $SHARDS; do
				in_shard "x/$dir" "$c" && owners="$owners $c"
			done
		fi
		for o in $owners; do
			case "$picked" in
			*" $o "*) ;;
			*) picked="$picked$o " ;;
			esac
		done
	done
	for c in $SHARDS; do
		case "$picked" in
		*" $c "*) echo "$c" ;;
		esac
	done
	exit 0
fi

if [ -z "$shard" ]; then
	while IFS= read -r pkg || [ -n "$pkg" ]; do
		[ -n "$pkg" ] || continue
		echo "$pkg"
	done
	exit 0
fi
known "$shard" || unknown "$shard"

selected=0
while IFS= read -r pkg || [ -n "$pkg" ]; do
	[ -n "$pkg" ] || continue
	if in_shard "$pkg" "$shard"; then
		echo "$pkg"
		selected=$((selected + 1))
	fi
done

if [ "$selected" -eq 0 ]; then
	echo "shard_packages.sh: shard '$shard' selects no package; a renamed package must not leave a shard that runs nothing" >&2
	exit 1
fi
