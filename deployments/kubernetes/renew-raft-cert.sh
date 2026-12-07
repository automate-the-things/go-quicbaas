#!/bin/sh
# Renews replica n's Raft certificate on its existing key.
#
# Usage: sh renew-raft-cert.sh <0|1|2>
#
# Run it from the directory that holds the renewed quicbaas-<n>.crt and
# old/quicbaas-<n>.crt (the certificate it replaces). go-quicraft admits a
# member only by the SPKI identity committed at formation, so the script
# stops, before it touches the cluster, when the renewed certificate presents
# a different key. It then reads quicbaas-<n>.crt from Secret
# quicbaas-raft-keys and stops unless that deployed certificate presents the
# same key, patches only that one entry (no key and no other replica's
# certificate is rewritten, so a stale local copy cannot undo a peer's
# renewal), evicts quicbaas-<n> through the Eviction API, so the
# PodDisruptionBudget decides whether the pod may go, and returns once the
# replacement pod is Ready. See docs/deployment/kubernetes.md.
set -eu

n="${1:-}"
case "$n" in
  0 | 1 | 2) ;;
  *)
    echo "usage: sh renew-raft-cert.sh <0|1|2>" >&2
    exit 2
    ;;
esac

for f in "quicbaas-$n.crt" "old/quicbaas-$n.crt"; do
  if [ ! -f "$f" ] || [ ! -s "$f" ]; then
    echo "renew-raft-cert: $f is missing or empty" >&2
    exit 1
  fi
done

spki() { openssl x509 -in "$1" -noout -pubkey |
  openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1; }

# The SHA-256 of no input: what spki prints when openssl read nothing.
empty_sha256=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
new_id="$(spki "quicbaas-$n.crt")"
old_id="$(spki "old/quicbaas-$n.crt")"
if [ "${#new_id}" -ne 64 ] || [ "${#old_id}" -ne 64 ] ||
  [ "$new_id" = "$empty_sha256" ] || [ "$old_id" = "$empty_sha256" ]; then
  echo "renew-raft-cert: cannot read the SPKI identity" >&2
  exit 1
fi
if [ "$new_id" != "$old_id" ]; then
  echo "renew-raft-cert: quicbaas-$n.crt presents a different key than old/quicbaas-$n.crt; a new key is a membership change, not a renewal" >&2
  exit 1
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# No pipes: sh has no pipefail, so each kubectl, base64 and openssl failure
# must stop the script on its own line.
deployed_b64="$(kubectl -n quicbaas get secret quicbaas-raft-keys -o "jsonpath={.data.quicbaas-$n\.crt}")"
printf '%s' "$deployed_b64" > "$tmp/deployed.b64"
base64 -d "$tmp/deployed.b64" > "$tmp/deployed.crt"
deployed_id="$(spki "$tmp/deployed.crt")"
if [ "$deployed_id" != "$new_id" ]; then
  echo "renew-raft-cert: the quicbaas-$n.crt deployed in Secret quicbaas-raft-keys presents a different key than the renewed quicbaas-$n.crt; refusing to patch" >&2
  exit 1
fi

renewed_b64="$(base64 -w0 "quicbaas-$n.crt")"
kubectl -n quicbaas patch secret quicbaas-raft-keys --type=json \
  -p "[{\"op\":\"replace\",\"path\":\"/data/quicbaas-$n.crt\",\"value\":\"$renewed_b64\"}]"

old_uid="$(kubectl -n quicbaas get pod "quicbaas-$n" -o 'jsonpath={.metadata.uid}')"

# The Eviction API refuses (HTTP 429) an eviction that would break the
# PodDisruptionBudget's minAvailable; kubectl then exits non-zero and set -e
# stops the script with the pod still running.
printf '{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"quicbaas-%s","namespace":"quicbaas"}}\n' "$n" \
  > "$tmp/eviction.json"
kubectl create --raw "/api/v1/namespaces/quicbaas/pods/quicbaas-$n/eviction" -f "$tmp/eviction.json"

tries=0
while :; do
  uid="$(kubectl -n quicbaas get pod "quicbaas-$n" -o 'jsonpath={.metadata.uid}' 2>/dev/null || true)"
  if [ -n "$uid" ] && [ "$uid" != "$old_uid" ]; then
    break
  fi
  tries=$((tries + 1))
  if [ "$tries" -ge 150 ]; then
    echo "renew-raft-cert: quicbaas-$n was not replaced within 5 minutes" >&2
    exit 1
  fi
  sleep 2
done

kubectl -n quicbaas wait --for=condition=Ready "pod/quicbaas-$n" --timeout=5m
echo "quicbaas-$n renewed and ready"
