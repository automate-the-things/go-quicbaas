#!/bin/sh
set -eu

GOCMD=${GOCMD:-go}
MAKE=${MAKE:-make}
root=$(git rev-parse --show-toplevel)
vettool=${1:?usage: secure-analyzer_test.sh <vettool>}

# SECURE_ANALYZER_SELFTEST_PHASE picks the proofs this run makes:
#   planted   a planted package fails with every expected diagnostic, then the
#             clean root module passes;
#   hardware  a planted violation in a pkcs11-tagged file fails
#             make secure-analyzer-hardware, a pass make secure-analyzer runs;
#   all       both (the default).
# CI runs planted and hardware as two matrix legs in parallel.
phase=${SECURE_ANALYZER_SELFTEST_PHASE:-all}
case "$phase" in
	planted|hardware|all) ;;
	*)
		printf 'secure-analyzer self-test: SECURE_ANALYZER_SELFTEST_PHASE is %s, want planted, hardware or all\n' "$phase" >&2
		exit 2
		;;
esac

tmp_dir=$(mktemp -d)

# Every planted source lives in tmp_dir, outside the clone, and reaches the
# analyzer through go's -overlay, so a run killed at any point leaves no
# tracked file changed. selftest_dir is created empty because the vettool
# runs inside the package directory; git never shows an empty directory.
selftest_dir="$root/.secure-analyzer-selftest"
selftest_src="$tmp_dir/selftest.go"
selftest_overlay="$tmp_dir/selftest-overlay.json"
hardware_selftest_file="$root/cmd/quicbaas/piv_local_pkcs11.go"
hardware_probe="$tmp_dir/piv_local_pkcs11.go"
hardware_overlay="$tmp_dir/hardware-overlay.json"

cleanup() {
	rm -rf "$tmp_dir" "$selftest_dir"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

# write_overlay <overlay-json> <path-go-sees> <planted-copy>
write_overlay() {
	printf '{"Replace":{"%s":"%s"}}\n' "$2" "$3" > "$1"
}

# overlay_goflags <overlay-json> prints GOFLAGS with -overlay appended.
overlay_goflags() {
	printf '%s' "${GOFLAGS:+$GOFLAGS }-overlay=$1"
}

assert_diagnostic() {
	name=$1
	needle=$2
	case "$output" in
		*"$needle"*) ;;
		*)
			printf 'secure-analyzer self-test: missing %s diagnostic containing: %s\n' "$name" "$needle" >&2
			exit 1
			;;
	esac
}

# planted_proof: the planted package fails with every expected diagnostic.
planted_proof() {
	rm -rf "$selftest_dir"
	mkdir "$selftest_dir"
	write_overlay "$selftest_overlay" "$selftest_dir/selftest.go" "$selftest_src"
	{
		printf 'package secureanalyzerselftest\n\n'
		printf 'import (\n'
		printf '\t_ "github.com/awnumar/memguard"\n'
		printf '\t"github.com/jeremyhahn/go-quicbaas/sdk/go/xkms/secure"\n'
		printf '\t"golang.org/x/crypto/ssh"\n'
		printf ')\n\n'
		printf 'type rawHolder struct {\n'
		printf '\tSecret []byte\n'
		printf '}\n'
		printf '\n'
		printf 'func parsePrivateKey(raw []byte) {\n'
		printf '\t_, _ = ssh.ParsePrivateKey(raw)\n'
		printf '}\n'
		printf '\n'
		printf 'func borrowBuffer() error {\n'
		printf '\tbuf, err := secure.NewBufferFromBytes([]byte("probe"))\n'
		printf '\tif err != nil {\n'
		printf '\t\treturn err\n'
		printf '\t}\n'
		printf '\tdefer buf.Destroy()\n'
		printf '\t_ = buf.Bytes()\n'
		printf '\treturn nil\n'
		printf '}\n'
		printf '\n'
		printf 'func copyOut() error {\n'
		printf '\tbuf, err := secure.NewBufferFromBytes([]byte("probe"))\n'
		printf '\tif err != nil {\n'
		printf '\t\treturn err\n'
		printf '\t}\n'
		printf '\tdefer buf.Destroy()\n'
		printf '\tout := make([]byte, len(buf.Bytes()))\n'
		printf '\tcopy(out, buf.Bytes())\n'
		printf '\t_ = out\n'
		printf '\treturn nil\n'
		printf '}\n'
	} > "$selftest_src"

	set +e
	output=$(GOFLAGS=$(overlay_goflags "$selftest_overlay") \
		SECURE_ANALYZER_MODULES=go.mod \
		SECURE_ANALYZER_PACKAGES=./.secure-analyzer-selftest \
		GOCMD="$GOCMD" \
		"$root/scripts/secure-analyzer.sh" self-test "${SECURE_ANALYZER_SELFTEST_TAGS:-}" "$vettool" 2>&1)
	rc=$?
	set -e
	printf '%s\n' "$output"

	if [ "$rc" -eq 0 ]; then
		printf 'secure-analyzer self-test: expected planted violations to fail, got rc=0\n' >&2
		exit 1
	fi

	assert_diagnostic memguard 'import of "github.com/awnumar/memguard" is forbidden'
	assert_diagnostic parse-private-key 'ssh.ParsePrivateKey'
	assert_diagnostic sensitive-field 'field "Secret" holds sensitive material'
	assert_diagnostic buffer-bytes 'secure.Buffer.Bytes holds no borrow'
	assert_diagnostic secure-copy 'copies protected bytes into ordinary memory'

	rm -rf "$selftest_dir"
}

# hardware_proof: a memguard import planted in a pkcs11-tagged file fails
# make secure-analyzer-hardware in its hardware-unit pass, and
# make secure-analyzer runs that pass, so the plant fails make
# secure-analyzer too. The other passes of make secure-analyzer never compile
# the pkcs11-tagged file; CI runs each of them as its own leg.
hardware_proof() {
	set +e
	plan=$("$MAKE" -n -C "$root" secure-analyzer 2>&1)
	plan_rc=$?
	set -e
	if [ "$plan_rc" -ne 0 ]; then
		printf 'secure-analyzer self-test: make -n secure-analyzer failed with rc=%s\n' "$plan_rc" >&2
		printf '%s\n' "$plan" >&2
		exit 1
	fi
	case "$plan" in
		*"secure-analyzer[hardware-unit]"*) ;;
		*)
			printf 'secure-analyzer self-test: make secure-analyzer no longer runs the hardware-unit pass\n' >&2
			exit 1
			;;
	esac

	while IFS= read -r line; do
		printf '%s\n' "$line"
		if [ "$line" = "import (" ]; then
			printf '\t_ "github.com/awnumar/memguard"\n'
		fi
	done < "$hardware_selftest_file" > "$hardware_probe"
	write_overlay "$hardware_overlay" "$hardware_selftest_file" "$hardware_probe"

	set +e
	hardware_output=$(GOFLAGS=$(overlay_goflags "$hardware_overlay") GOCMD="$GOCMD" "$MAKE" -C "$root" secure-analyzer-hardware 2>&1)
	hardware_rc=$?
	set -e

	if [ "$hardware_rc" -eq 0 ]; then
		printf 'secure-analyzer self-test: expected hardware-unit planted violation to fail make secure-analyzer-hardware, got rc=0\n' >&2
		printf '%s\n' "$hardware_output" >&2
		exit 1
	fi

	case "$hardware_output" in
		*"secure-analyzer[hardware-unit]"*) ;;
		*)
			printf 'secure-analyzer self-test: hardware-unit proof did not exercise the hardware-unit pass\n' >&2
			printf '%s\n' "$hardware_output" >&2
			exit 1
			;;
	esac

	case "$hardware_output" in
		*"import of \"github.com/awnumar/memguard\" is forbidden"*) ;;
		*)
			printf 'secure-analyzer self-test: hardware-unit proof did not report the planted memguard diagnostic\n' >&2
			printf '%s\n' "$hardware_output" >&2
			exit 1
			;;
	esac

	printf 'secure-analyzer self-test: hardware-unit planted violation failed make secure-analyzer-hardware with rc=%s\n' "$hardware_rc"
}

# clean_proof: with nothing planted, the root module passes.
clean_proof() {
	SECURE_ANALYZER_MODULES=go.mod \
	SECURE_ANALYZER_PACKAGES=./... \
	GOCMD="$GOCMD" \
		"$root/scripts/secure-analyzer.sh" self-test-clean "${SECURE_ANALYZER_SELFTEST_TAGS:-}" "$vettool" >/dev/null

	printf 'secure-analyzer self-test: planted violations failed with rc=%s and clean run passed\n' "$rc"
}

if [ "$phase" != hardware ]; then
	planted_proof
fi
if [ "$phase" != planted ]; then
	hardware_proof
fi
if [ "$phase" != hardware ]; then
	clean_proof
fi
