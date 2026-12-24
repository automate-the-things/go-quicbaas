#!/bin/sh
# shard_packages.sh selects the integration packages, and the cli tests, one CI
# shard runs.
#
#   shard_packages.sh SHARD        read package import paths on stdin, one per
#                                  line (the last line may lack its newline),
#                                  and print the ones shard SHARD runs
#   shard_packages.sh --list       print the shard names, in order
#   shard_packages.sh --run SHARD  print the go test -run pattern of SHARD:
#                                  for cli-N one line ^(TestA|TestB|...)$ of
#                                  the Test funcs in that shard's cli files;
#                                  for every other shard nothing
#   shard_packages.sh --files SHARD
#                                  print the test files of test/integration/cli
#                                  that cli shard SHARD runs, one per line; for
#                                  every other shard nothing
#   shard_packages.sh --excluded   print the test files of test/integration/cli
#                                  that no cli shard runs (cli_excluded), one
#                                  per line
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
#                                  shard, because the three share one package,
#                                  its TestMain and its helpers; a file in any
#                                  other test/integration/ package directory
#                                  selects that package's shard. A path outside
#                                  test/integration/<dir>/ selects nothing
#                                  here; scripts/ci-integration-shards.py
#                                  decides it
#
# The shards split the suite so each fits its own job limit (#3002):
#   cli-1, cli-2, cli-3  the package ending /test/integration/cli, each running
#                        only the Test funcs of its own test files (cli_files)
#   iam      the package ending /test/integration/iam
#   core     the packages ending /test/integration/cluster, /api/grpc, /auth
#            and /scheduler
#   secrets  the package ending /test/integration/secrets
#   rest2    the packages named in in_shard's rest2 list (about half of the
#            remaining time, measured in queue run 46901807716)
#   rest1    every other package: the catch-all, where a new package lands
#
# An empty SHARD prints every package unchanged (the whole suite). An unknown
# shard and a missing argument exit 2. A shard that selects no package exits 1:
# a renamed package must not leave a green shard that ran nothing. Likewise
# --run exits 1 when a listed cli file is missing or a cli shard's files hold
# no Test func. test/buildgates/cli_shards_test.go checks that every cli Test
# func falls in exactly one cli shard, and that every cli test FILE is listed
# in exactly one cli shard's cli_files or named in cli_excluded.
#
# Run by the integration-test service (docker-compose.integration.yml) and by
# run_packages.sh with QUICBAAS_TEST_SHARD; tested by shard_packages_test.sh and
# test/buildgates/ci_integration_partition_test.go.
set -eu

SHARDS='cli-1 cli-2 cli-3 iam core secrets rest1 rest2'

usage() {
	echo "usage: shard_packages.sh SHARD < packages | shard_packages.sh --list | shard_packages.sh --run SHARD | shard_packages.sh --files SHARD | shard_packages.sh --excluded | shard_packages.sh --select < files" >&2
	echo "shards: $SHARDS (empty: every package)" >&2
}

unknown() {
	echo "shard_packages.sh: unknown shard '$1'; valid shards: $SHARDS" >&2
	exit 2
}

# The three lists are balanced by measured test time (queue run 49513226400:
# cli-1 165 s, cli-2 287 s, cli-3 911 s before; about 490, 290 and 590 s now;
# messaging stays in cli-3: in cli-2 that shard ran 28 minutes).
# cli_files prints the test files of test/integration/cli that cli shard $1
# runs. A file with exactly the integration build tag is in one list; every
# other cli test file is in cli_excluded.
cli_files() {
	case "$1" in
	cli-1)
		echo account_test.go agent_catalog_test.go attestation_measured_launch_test.go attestation_verifier_test.go \
			barrier_start_config_test.go ca_test.go call_deadline_test.go \
			ceremony_test.go cli_e2e_test.go command_output_test.go \
			credential_probe_test.go \
			crypto_test.go fleet_placement_consent_test.go fleet_test.go \
			iam_audit_test.go \
			iam_federation_test.go iam_policy_test.go iam_session_test.go iam_tenant_test.go \
			orchestrator_inference_test.go orchestrator_test.go \
			runner_admin_cert_test.go runner_tenant_admin_test.go runner_trust_paths_test.go \
			scheduler_test.go session_token_write_test.go trust_test.go \
			trusted_ca_test.go vector_test.go xkms_login_exchange_test.go
		;;
	cli-2)
		echo backup_test.go cache_test.go credential_test.go data_crosstransport_test.go data_test.go \
			dek_path_retired_test.go dek_tenant_test.go iam_admin_test.go \
			iam_app_test.go iam_gdpr_test.go \
			iam_invite_test.go iam_user_ids_test.go iam_user_role_bindings_test.go \
			kms_test.go plaintext_credentials_test.go rag_test.go registry_test.go
		;;
	cli-3)
		echo barrier_ports_test.go barrier_test.go cluster_ops_test.go iam_mfa_test.go \
			iam_pep_test.go messaging_test.go objectstorage_test.go \
			dynamic_secrets_test.go policy_documents_test.go secrets_test.go \
			timeseries_test.go transaction_test.go main_test.go
		;;
	esac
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
	for f in $(cli_excluded); do
		echo "$f"
	done
	exit 0
fi

if [ "$shard" = --files ]; then
	if [ $# -lt 2 ]; then
		usage
		exit 2
	fi
	case "$2" in
	'' | iam | core | secrets | rest1 | rest2) exit 0 ;;
	cli-1 | cli-2 | cli-3) ;;
	*) unknown "$2" ;;
	esac
	for f in $(cli_files "$2"); do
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
	case "$run" in
	'' | iam | core | secrets | rest1 | rest2) exit 0 ;;
	cli-1 | cli-2 | cli-3) ;;
	*) unknown "$run" ;;
	esac
	dir=$(dirname "$0")/cli
	names=''
	for f in $(cli_files "$run"); do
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
	*/test/integration/cli) owners='cli-1 cli-2 cli-3' ;;
	*/test/integration/cluster | */test/integration/api/grpc | \
		*/test/integration/auth | */test/integration/scheduler) owners=core ;;
	*/test/integration/iam) owners=iam ;;
	*/test/integration/secrets) owners=secrets ;;
	*/test/integration/api/rest | */test/integration/batch | \
		*/test/integration/certfixture/cmd | \
		*/test/integration/durability | */test/integration/embedded | \
		*/test/integration/helpers | */test/integration/kms | \
		*/test/integration/lifecycle | */test/integration/placement | \
		*/test/integration/routing | */test/integration/server | \
		*/test/integration/multiprotocol | \
		*/test/integration/session_attach | */test/integration/state-backend | \
		*/test/integration/storage/object | \
		*/test/integration/transactions | */test/integration/vector | \
		*/test/integration/vector/grpcauthz | */test/integration/workerimage) owners=rest2 ;;
	*) owners=rest1 ;;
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
	every='cli-1 cli-2 cli-3'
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

case "$shard" in
'')
	while IFS= read -r pkg || [ -n "$pkg" ]; do
		[ -n "$pkg" ] || continue
		echo "$pkg"
	done
	exit 0
	;;
cli-1 | cli-2 | cli-3 | iam | core | secrets | rest1 | rest2) ;;
*) unknown "$shard" ;;
esac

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
