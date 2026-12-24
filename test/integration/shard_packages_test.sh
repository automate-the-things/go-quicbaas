#!/bin/sh
# shard_packages_test.sh runs shard_packages.sh against a fixed package list:
# each shard prints exactly its packages, the non-cli shards and any one cli
# shard together partition the list (the cli package runs in each of cli-1,
# cli-2 and cli-3, every other package in exactly one shard), --run prints each
# cli shard's -run pattern, an empty shard prints every package, an unknown
# shard and a missing argument exit 2, a shard that selects no package exits 1,
# and input whose last line has no newline selects the same packages.
#
# Run by `make check-workspace-script`.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
script="$here/shard_packages.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
	echo "shard_packages_test: FAIL: $*" >&2
	exit 1
}

m=github.com/jeremyhahn/go-quicbaas
it=$m/test/integration
printf '%s\n' \
	"$it/api/grpc" \
	"$it/api/rest" \
	"$it/auth" \
	"$it/cli" \
	"$it/cluster" \
	"$it/iam" \
	"$it/iamx" \
	"$it/kms" \
	"$it/scheduler" \
	"$it/multiprotocol" \
	"$it/secrets" \
	"$it/secrets-resolver" \
	"$it/state-backend" \
	"$it/storage/object" \
	"$it/vector/grpcauthz" \
	"$m/cmd/quicbaasd" >"$work/pkgs"

# expect SHARD WANT...: the shard prints exactly WANT, in input order.
expect() {
	shard=$1
	shift
	if [ $# -gt 0 ]; then
		printf '%s\n' "$@" >"$work/want"
	else
		: >"$work/want"
	fi
	sh "$script" "$shard" <"$work/pkgs" >"$work/got.$shard" ||
		fail "shard '$shard' exited $?"
	cmp -s "$work/want" "$work/got.$shard" ||
		fail "shard '$shard' printed:
$(cat "$work/got.$shard")
want:
$(cat "$work/want")"
}

# (i) Each shard's exact output. vector/grpcauthz is in rest2 by its own
# exact pattern; secrets-resolver is not in secrets.
expect cli-1 "$it/cli"
expect cli-2 "$it/cli"
expect cli-3 "$it/cli"
expect iam "$it/iam"
expect core "$it/api/grpc" "$it/auth" "$it/cluster" "$it/scheduler"
expect secrets "$it/secrets"
expect rest1 "$it/iamx" "$it/secrets-resolver" "$m/cmd/quicbaasd"
expect rest2 "$it/api/rest" "$it/kms" "$it/multiprotocol" "$it/state-backend" "$it/storage/object" \
	"$it/vector/grpcauthz"

# (ii) --list names the shards, and together they partition the list.
[ "$(sh "$script" --list)" = 'cli-1 cli-2 cli-3 iam core secrets rest1 rest2' ] ||
	fail "--list printed '$(sh "$script" --list)'"
: >"$work/all"
# The cli-N shards all select the cli package and split it by test, so the
# non-cli shards plus any one cli shard partition the list.
for s in cli-1 iam core secrets rest1 rest2; do
	cat "$work/got.$s" >>"$work/all"
done
sort "$work/all" >"$work/all.sorted"
sort "$work/pkgs" >"$work/pkgs.sorted"
cmp -s "$work/all.sorted" "$work/pkgs.sorted" ||
	fail "the shards do not partition the package list"

# (iii) An empty shard prints every package unchanged.
sh "$script" '' <"$work/pkgs" >"$work/got.empty" || fail "empty shard exited $?"
cmp -s "$work/pkgs" "$work/got.empty" || fail "empty shard changed the list"

# (iv) An unknown shard exits 2 and names the valid shards.
rc=0
sh "$script" nosuch <"$work/pkgs" >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 2 ] || fail "unknown shard exited $rc, want 2"
case "$(cat "$work/err")" in
*'cli-1 cli-2 cli-3 iam core secrets rest1 rest2'*) ;;
*) fail "unknown shard message does not name the shards: $(cat "$work/err")" ;;
esac

# (v) A shard that selects no package exits 1.
rc=0
printf '%s\n' "$it/api/rest" | sh "$script" cli-1 >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 1 ] || fail "empty selection exited $rc, want 1"

# (vi) Input whose last line has no newline: every shard still selects its
# packages, including the last one, and the empty shard keeps it.
printf '%s\n' "$it/api/grpc" "$it/api/rest" "$it/iam" >"$work/pkgs.nonl"
printf '%s' "$it/cli" >>"$work/pkgs.nonl"
nonl() {
	shard=$1
	want=$2
	got=$(sh "$script" "$shard" <"$work/pkgs.nonl") ||
		fail "no-trailing-newline: shard '$shard' exited $?"
	[ "$got" = "$want" ] ||
		fail "no-trailing-newline: shard '$shard' printed '$got', want '$want'"
}
nonl cli-1 "$it/cli"
nonl cli-3 "$it/cli"
nonl iam "$it/iam"
nonl core "$it/api/grpc"
nonl rest2 "$it/api/rest"
nonl '' "$it/api/grpc
$it/api/rest
$it/iam
$it/cli"
for s in $(sh "$script" --list); do
	printf '%s' "$(sh "$script" '' <"$work/pkgs")" | sh "$script" "$s" >"$work/got.nonl.$s" ||
		fail "no-trailing-newline full list: shard '$s' exited $?"
	cmp -s "$work/got.$s" "$work/got.nonl.$s" ||
		fail "no-trailing-newline full list: shard '$s' printed a different selection"
done

# (vii) No argument prints usage and exits 2.
rc=0
sh "$script" </dev/null >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 2 ] || fail "no argument exited $rc, want 2"
case "$(cat "$work/err")" in
*usage*) ;;
*) fail "no argument printed no usage: $(cat "$work/err")" ;;
esac

# (viii) The old single cli shard is gone: it is unknown and exits 2.
rc=0
sh "$script" cli <"$work/pkgs" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "shard 'cli' exited $rc, want 2"

# (ix) --run: the non-cli shards and the empty shard print nothing, each cli
# shard prints one ^(Test...|...)$ line, and an unknown shard exits 2.
for s in iam core secrets rest1 rest2 ''; do
	got=$(sh "$script" --run "$s") || fail "--run '$s' exited $?"
	[ -z "$got" ] || fail "--run '$s' printed '$got', want nothing"
done
for s in cli-1 cli-2 cli-3; do
	sh "$script" --run "$s" >"$work/run.$s" || fail "--run $s exited $?"
	[ "$(wc -l <"$work/run.$s")" -eq 1 ] || fail "--run $s printed more than one line"
	case "$(cat "$work/run.$s")" in
	'^(Test'*')$') ;;
	*) fail "--run $s printed '$(cat "$work/run.$s")', want ^(Test...)\$" ;;
	esac
done
rc=0
sh "$script" --run nope >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "--run nope exited $rc, want 2"

# (x) --run reads the files next to the script: a listed file that is missing
# exits 1, and a cli shard whose files hold no Test func exits 1.
mkdir "$work/fx" "$work/fx/cli"
cp "$script" "$work/fx/shard_packages.sh"
rc=0
sh "$work/fx/shard_packages.sh" --run cli-2 >/dev/null 2>"$work/err" || rc=$?
[ "$rc" -eq 1 ] || fail "--run with a missing cli file exited $rc, want 1"
case "$(cat "$work/err")" in
*backup_test.go*) ;;
*) fail "--run with a missing cli file does not name it: $(cat "$work/err")" ;;
esac
for f in backup_test.go cache_test.go credential_test.go data_crosstransport_test.go data_test.go \
	dek_path_retired_test.go dek_tenant_test.go iam_admin_test.go \
	iam_app_test.go iam_gdpr_test.go iam_invite_test.go iam_user_ids_test.go iam_user_role_bindings_test.go \
	kms_tenant_test.go kms_test.go plaintext_credentials_test.go rag_test.go registry_test.go; do
	printf 'package cli\n\nfunc helper() {}\n' >"$work/fx/cli/$f"
done
rc=0
sh "$work/fx/shard_packages.sh" --run cli-2 >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 1 ] || fail "--run with no Test func exited $rc, want 1"
printf 'package cli\n\nfunc TestFixture(t *testing.T) {\n}\n' >>"$work/fx/cli/kms_test.go"
[ "$(sh "$work/fx/shard_packages.sh" --run cli-2)" = '^(TestFixture)$' ] ||
	fail "--run fixture printed '$(sh "$work/fx/shard_packages.sh" --run cli-2)'"

# (xi) --files prints a cli shard's files one per line and nothing for the
# other shards, an unknown shard exits 2, and --excluded prints exactly the
# cli files no shard runs.
[ "$(sh "$script" --files cli-1 | sed -n 1p)" = account_test.go ] ||
	fail "--files cli-1 printed '$(sh "$script" --files cli-1 | sed -n 1p)' first, want account_test.go"
got=$(sh "$script" --files iam) || fail "--files iam exited $?"
[ -z "$got" ] || fail "--files iam printed '$got', want nothing"
rc=0
sh "$script" --files nope >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] || fail "--files nope exited $rc, want 2"
[ "$(sh "$script" --excluded)" = 'embedding_test.go
ollama_test.go
orchestrator_inference_ollama_test.go' ] ||
	fail "--excluded printed '$(sh "$script" --excluded)'"

# (xii) --select (#3518): a file of test/integration/cli that is not a test
# file cli_owners can narrow selects every cli shard (the three share one
# package, its TestMain and its helpers; (xiii) narrows), a file
# of another integration package
# (or its testdata) that package's shard, and a path outside
# test/integration/<dir>/ nothing. The output is in --list order, once each.
files() {
	printf '%s\n' "$@" | sh "$script" --select | tr '\n' ' '
}
[ "$(files test/integration/cli/main_test.go)" = 'cli-1 cli-2 cli-3 ' ] ||
	fail "--select cli/main_test.go printed '$(files test/integration/cli/main_test.go)', want every cli shard"
[ "$(files test/integration/cli/runner.go)" = 'cli-1 cli-2 cli-3 ' ] ||
	fail "--select cli/runner.go printed '$(files test/integration/cli/runner.go)', want every cli shard"
[ "$(files test/integration/cluster/rebalance_test.go)" = 'core ' ] ||
	fail "--select cluster/ printed '$(files test/integration/cluster/rebalance_test.go)', want core"
[ "$(files test/integration/raft/x_test.go)" = 'rest1 ' ] ||
	fail "--select raft/ printed '$(files test/integration/raft/x_test.go)', want rest1"
[ "$(files test/integration/helpers/testdata/a/b.json)" = 'rest2 ' ] ||
	fail "--select helpers/testdata printed '$(files test/integration/helpers/testdata/a/b.json)', want rest2"
[ "$(files test/integration/state-backend/state_backend_test.go)" = 'rest2 ' ] ||
	fail "--select state-backend/ printed '$(files test/integration/state-backend/state_backend_test.go)', want rest2"
[ -z "$(files cmd/quicbaas/rebalance.go test/integration/Dockerfile)" ] ||
	fail "--select outside test/integration/<dir>/ printed '$(files cmd/quicbaas/rebalance.go test/integration/Dockerfile)', want nothing"
got=$(files test/integration/raft/a_test.go test/integration/cluster/b_test.go test/integration/cli/runner.go test/integration/raft/c.go)
[ "$got" = 'cli-1 cli-2 cli-3 core rest1 ' ] || fail "--select mixed printed '$got', want 'cli-1 cli-2 cli-3 core rest1 '"

# (xiii) --select (#3499): a changed cli test file selects only the cli shard
# whose cli_files lists it when no other file of the package names what it
# declares; otherwise, and for a file no list names, a deleted file, or one
# that declares a method, TestMain, init, a var, a const or a type block,
# every cli shard. The fixture's file names are real cli_files entries.
mkdir "$work/fy" "$work/fy/cli"
cp "$script" "$work/fy/shard_packages.sh"
fy() {
	printf 'test/integration/cli/%s\n' "$@" | SHARD_SELECT_BASE=$fybase sh "$work/fy/shard_packages.sh" --select | tr '\n' ' '
}
fygit() {
	git -C "$work/fy" -c user.name=fixture -c user.email=fixture@example.invalid -c commit.gpgsign=false "$@"
}
fyw() { # <file> <content>
	printf 'package cli\n\nimport "testing"\n\n%s\n' "$2" >"$work/fy/cli/$1"
}
fyw backup_test.go 'func TestBackupFixture(t *testing.T) { backupLocal() }

func backupLocal() {}

type backupRow struct{}'
fyw cache_test.go 'func TestCacheFixture(t *testing.T) {}

func cacheShared() {}'
fyw data_test.go 'func TestDataFixture(t *testing.T) { cacheShared() }'
fyw registry_test.go 'func TestRegistryFixture(t *testing.T) {}

func registryNamed() {}'
fyw rag_test.go '// registryNamed is named here, in a comment only.
func TestRagFixture(t *testing.T) {}'
fyw credential_test.go 'var credentialMarker = 1

func TestCredentialFixture(t *testing.T) {}'
fyw kms_test.go 'func (k *kmsFixture) run() {}

type kmsFixture struct{}

func TestKMSFixture(t *testing.T) {}'
fyw main_test.go 'func TestMain(m *testing.M) {}'
fyw cluster_ops_test.go 'func init() {}

func TestClusterOpsFixture(t *testing.T) {}'
fyw iam_mfa_test.go 'const mfaDigits = 6

func TestMFAFixture(t *testing.T) {}'
fyw secrets_test.go 'type (
	secretsA struct{}
)

func TestSecretsFixture(t *testing.T) {}'
fyw unlisted_test.go 'func TestUnlistedFixture(t *testing.T) {}'
fyw runner.go 'func cliRunnerFixture() {}'
fyw barrier_ports_test.go 'func TestBarrierPortsFixture(t *testing.T) {}'
every='cli-1 cli-2 cli-3 '
# The base revision: every fixture file as it is, plus a TestMain and an init
# that the change below removes.
git init -q "$work/fy" || fail "git init of the --select fixture failed"
fyw ceremony_test.go 'func TestMain(m *testing.M) {}

func TestCeremonyFixture(t *testing.T) {}'
fyw config_test.go 'func init() {}

func TestConfigFixture(t *testing.T) {}'
fygit add -A >/dev/null && fygit commit -q -m base || fail "the --select fixture's base commit failed"
fybase=$(fygit rev-parse HEAD) || fail "the --select fixture has no base commit"
fyw ceremony_test.go 'func TestCeremonyFixture(t *testing.T) {}'
fyw config_test.go 'func TestConfigFixture(t *testing.T) {}'
# A file the base lacks is new: it removed nothing.
fyw ca_test.go 'func TestCAFixture(t *testing.T) {}'
for c in 'backup_test.go:cli-2 ' 'data_test.go:cli-2 ' 'rag_test.go:cli-2 ' \
	"cache_test.go:$every" "registry_test.go:$every" "credential_test.go:$every" \
	"kms_test.go:$every" "main_test.go:$every" "cluster_ops_test.go:$every" \
	"iam_mfa_test.go:$every" "secrets_test.go:$every" "unlisted_test.go:$every" \
	"account_test.go:$every" "runner.go:$every" "testdata/x.json:$every" \
	"ceremony_test.go:$every" "config_test.go:$every" 'ca_test.go:cli-1 '; do
	f=${c%%:*} want=${c#*:}
	got=$(fy "$f")
	[ "$got" = "$want" ] || fail "--select cli/$f printed '$got', want '$want'"
done
got=$(fy backup_test.go barrier_ports_test.go)
[ "$got" = 'cli-2 cli-3 ' ] || fail "--select two narrowed cli files printed '$got', want 'cli-2 cli-3 '"
got=$(printf '%s\n' test/integration/cli/backup_test.go test/integration/raft/a_test.go | SHARD_SELECT_BASE=$fybase sh "$work/fy/shard_packages.sh" --select | tr '\n' ' ')
[ "$got" = 'cli-2 rest1 ' ] || fail "--select cli/backup_test.go and raft/ printed '$got', want 'cli-2 rest1 '"
# Without a base revision to read, a narrowable file selects every cli shard.
for b in '' 0000000000000000000000000000000000000000; do
	got=$(printf 'test/integration/cli/backup_test.go\n' | SHARD_SELECT_BASE=$b sh "$work/fy/shard_packages.sh" --select | tr '\n' ' ')
	[ "$got" = "$every" ] || fail "--select cli/backup_test.go with base '$b' printed '$got', want '$every'"
done
# A base whose tree lists the file but whose content cannot be read (a
# partial clone, a missing object) is no new file: the TestMain the base
# revision of ceremony_test.go declared may be the one the change removed.
blob=$(fygit rev-parse "$fybase:cli/ceremony_test.go") || fail "the --select fixture has no base ceremony_test.go"
rm -f "$work/fy/.git/objects/$(printf '%s' "$blob" | cut -c1-2)/$(printf '%s' "$blob" | cut -c3-)" ||
	fail "the base ceremony_test.go blob could not be removed"
! fygit cat-file -e "$blob" 2>/dev/null || fail "the base ceremony_test.go blob is still readable"
got=$(fy ceremony_test.go)
[ "$got" = "$every" ] || fail "--select cli/ceremony_test.go with an unreadable base printed '$got', want '$every'"

echo "shard_packages_test: ok"
