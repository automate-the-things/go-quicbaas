#!/bin/sh
# Integration node entrypoint: initialise the barrier of an empty data directory
# when the harness gives QUICBAAS_TEST_SEAL_PASSPHRASE, derive
# QUICBAAS_RAFT_MEMBER_IDENTITIES, then exec.
set -eu

CERT_DIR="${QUICBAAS_CERT_DIR:-/etc/quicbaas/certs}"

member_identity() {
	digest=$(openssl x509 -in "$1" -noout -pubkey | openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1)
	printf 'spki:%s' "$digest"
}

if [ -z "${QUICBAAS_RAFT_MEMBER_IDENTITIES:-}" ] && [ -n "${QUICBAAS_RAFT_JOIN_ADDRESSES:-}" ]; then
	identities=""
	for peer in $(printf '%s' "$QUICBAAS_RAFT_JOIN_ADDRESSES" | tr ',' ' '); do
		id="${peer%%=*}"
		if [ "$id" = "$peer" ] || [ "$id" = "${QUICBAAS_RAFT_NODE_ID:-}" ]; then
			continue
		fi
		cert="$CERT_DIR/node$id.crt"
		if [ ! -f "$cert" ]; then
			echo "node-entrypoint: no certificate for replica $id at $cert; its identity is not set" >&2
			continue
		fi
		identities="${identities:+$identities,}$id=$(member_identity "$cert")"
	done
	if [ -n "$identities" ]; then
		export QUICBAAS_RAFT_MEMBER_IDENTITIES="$identities"
	fi
fi

# config_flag [ARGS...] prints the value of --config, or nothing.
config_flag() {
	while [ $# -gt 1 ]; do
		if [ "$1" = --config ]; then
			printf '%s' "$2"
			return
		fi
		shift
	done
}

# init_barrier DAEMON PASSPHRASE CONFIG runs "quicbaasd init" on the data
# directory. Where init runs the first boot, it binds the administrator
# certificate the configuration names (auth.bootstrap_admin_piv_cert_path), and
# with none named it issues an administrator of its own, whose certificate and
# key it writes under the data directory. A cluster member's init runs no first
# boot: it is given one identity for all its peers, so it initialises the barrier,
# refuses that member list and exits 1 before it writes any Raft state. That
# exit counts only with both texts below: the log line of the initialised
# barrier and the refusal. A failure names the text that is missing, because a
# daemon that words it another way fails here with its barrier in place. The
# output can hold credentials, so it goes to a private file and only its error
# is printed.
init_barrier() {
	barrier_text='barrier initialized strategy=passphrase'
	refusal_text='one keypair cannot be two members of a shard'
	nobody=spki:0000000000000000000000000000000000000000000000000000000000000000
	peers=""
	for peer in $(printf '%s' "${QUICBAAS_RAFT_JOIN_ADDRESSES:-}" | tr ',' ' '); do
		id="${peer%%=*}"
		[ "$id" = "${QUICBAAS_RAFT_NODE_ID:-}" ] || peers="${peers:+$peers,}$id=$nobody"
	done
	out=$(mktemp)
	rc=0
	(
		[ -z "$peers" ] || export QUICBAAS_RAFT_MEMBER_IDENTITIES="$peers"
		exec "$1" init ${3:+--config "$3"} --barrier-strategy passphrase \
			--so-pin 12345678 --user-pin 87654321 --passphrase "$2"
	) >"$out" 2>&1 </dev/null || rc=$?
	ok=no
	missing=""
	grep -q "$barrier_text" "$out" || missing="'$barrier_text'"
	if [ "$rc" -eq 0 ]; then
		[ -n "$missing" ] || ok=yes
	elif [ "$rc" -eq 1 ] && [ -n "$peers" ]; then
		grep -q "^Error: .*$refusal_text" "$out" || missing="${missing:+$missing and }'$refusal_text'"
		[ -n "$missing" ] || ok=yes
	fi
	error=$(grep '^Error: ' "$out" | tail -n 1) || error=
	rm -f "${out:?}"
	if [ "$ok" != yes ]; then
		echo "node-entrypoint: quicbaasd init did not initialise the barrier in $DATA_DIR (exit $rc): ${error:-no error line}${missing:+; its output lacks $missing}" >&2
		exit 1
	fi
	echo "node-entrypoint: initialised the barrier in $DATA_DIR" >&2
}

# The daemon must not receive the passphrase: a node reads no seal credential.
DATA_DIR="${QUICBAAS_STORAGE_DATA_DIR:-/data}"
passphrase="${QUICBAAS_TEST_SEAL_PASSPHRASE:-}"
unset QUICBAAS_TEST_SEAL_PASSPHRASE
case "${2:-}" in
node | start)
	# A restarted container keeps its data, and its barrier with it.
	if [ -n "$passphrase" ] && [ -z "$(ls -A "$DATA_DIR/seal" 2>/dev/null)" ]; then
		init_barrier "$1" "$passphrase" "$(config_flag "$@")"
	fi
	;;
esac
unset passphrase

exec "$@"
