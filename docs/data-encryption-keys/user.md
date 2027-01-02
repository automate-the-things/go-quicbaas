# Data Encryption Keys — User Guide

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Task-oriented guide to the tenant DEK keyring. Feature folder:
> `docs/data-encryption-keys/`.

Each tenant has its own versioned keyring of data encryption keys. You seal
data under its current version and open it again later; the keys themselves
never leave the server. Retiring a version destroys its key, and data still
sealed under it can no longer be opened.

The path-addressed keys (`quicbaas dek create`, `set-safety`, `reencrypt` and
the other verbs directly under `dek`) are retired. Use the tenant keyring.

## Prerequisites

- A running, **unsealed** server ([`../barrier/`](../barrier/user.md)). Every
  keyring command fails while the server is sealed.
- A principal in the tenant with the keyring permissions. They are per verb:
  `dek:status`, `dek:rotate`, `dek:retire`, `dek:encrypt`, `dek:decrypt` and
  `dek:rewrap`. The tenant Admin role rotates and retires but cannot encrypt,
  decrypt or rewrap; the tenant Operator role can.
- For REST and MCP, an `https` server address (see
  [Troubleshooting](#troubleshooting)).

## First run

```bash
# The first rotate creates the keyring with version 1.
quicbaas dek tenant rotate

# Show the keyring: algorithm, current version and the versions held.
quicbaas dek tenant status

# Seal data under the current version; the output is a base64 ciphertext.
printf 'card 4242' | quicbaas dek tenant encrypt --plaintext-stdin --aad order-17

# Open it again with the same --aad.
quicbaas dek tenant decrypt --ciphertext <base64> --aad order-17
```

## Common tasks

### Rotate

```bash
quicbaas dek tenant rotate
```

Rotation adds a version and makes it current. Data already sealed stays on
the version it was sealed with, and still opens.

### Move data to the current version

```bash
quicbaas dek tenant rewrap --ciphertext <base64> --aad order-17
quicbaas dek tenant rewrap --ciphertext-file ./card.ct --aad order-17
```

Rewrap prints a new ciphertext under the current version and stores nothing:
replace the stored ciphertext with it. It opens with the same `--aad`. A
ciphertext already under the current version is printed unchanged.

### Retire an old version

The keyring does not know where your ciphertexts are stored, so you rewrap
each one yourself. The work needs two roles: the tenant Admin rotates and
retires, and the tenant Operator rewraps and reads the ciphertexts. Neither
role can do the other's step.

**1. The Admin rotates**, and notes the version the command returns as
`current_version`; the Operator needs it. The older numbers under `versions`
are the ones to retire in step 3.

```bash
quicbaas dek tenant rotate --output json
```

**2. The Operator rewraps, checks and replaces each stored ciphertext.** Save
this script, set the three values at the top, and run it with `bash` once for
each ciphertext, while nothing else writes to the file. It needs `jq`.

```bash
#!/usr/bin/env bash
# Stop at the first command that fails.
set -euo pipefail

ct=./card.ct   # the stored ciphertext
aad=order-17   # the --aad it was sealed with
version=2      # current_version, as the Admin's rotate returned it

fail() {
  echo "$1" >&2
  exit 1
}

# Open a ciphertext. The JSON result has the fields plaintext, encoding (set
# for binary data only) and version. It stays in memory, never on the disk.
open_ct() {
  quicbaas dek tenant decrypt --ciphertext-file "$1" --aad "$aad" --output json
}

# Stop unless the file opens to the old data under the new version.
check() {
  local result data sealed
  result=$(open_ct "$1")
  data=$(printf '%s' "$result" | jq -ce '[.plaintext, .encoding]')
  sealed=$(printf '%s' "$result" | jq -er '.version')
  [ "$data" = "$old" ] || fail "$1 does not open to the same data"
  [ "$sealed" = "$version" ] || fail "$1 is under version $sealed, not $version"
}

# Read what the stored ciphertext holds now.
old=$(open_ct "$ct" | jq -ce '[.plaintext, .encoding]')

# Rewrap into a temporary file beside the original, with the same file mode.
new=$(mktemp "$ct.new.XXXXXX")
trap 'rm -f -- "${new:?}"' EXIT
cp -p -- "$ct" "$new"
quicbaas dek tenant rewrap --ciphertext-file "$ct" --aad "$aad" > "$new"

# Check the new file, and only then replace the original with it.
[ -s "$new" ] || fail "rewrap wrote no ciphertext"
check "$new"
mv -f -- "$new" "$ct"

# Read the replacement back from where it is stored.
check "$ct"
echo "$ct is replaced and opens under version $version"
```

The last line is printed only when every check passed. If the script stops
before it replaces the file, the stored ciphertext is as it was: correct the
cause and run the script again. A file that is already replaced can go through
it again without harm. If it reports a higher version than the one you set,
someone rotated again: ask the Admin for the current version.

**3. The Admin retires the old version.** Run `retire` only after every stored
replacement passed step 2, because it destroys the old key:

```bash
quicbaas dek tenant retire --version 1
```

**There is no undo**: a ciphertext still under a retired version can never be
opened. The current version cannot be retired; rotate first.

### Work with files and binary data

- `--plaintext-file` and `--plaintext-stdin` keep data out of shell history;
  prefer them to `--plaintext`.
- `--ciphertext-file` and `--ciphertext-stdin` take a ciphertext too long for
  the command line, for `decrypt` and `rewrap`.
- `decrypt` prints the plaintext bytes exactly, with no newline added, so
  redirecting stdout to a file preserves them. With `--output json` or
  `--output yaml`, plaintext that is not valid UTF-8 is base64-encoded and
  marked `encoding: base64`.

Every verb acts only on your own tenant; there is no flag to name another
tenant's keyring.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Every keyring command fails | The server is sealed. Check with `quicbaas barrier status`. |
| `encrypt` or `rewrap` refused on the embedded transport | Expected: by default the CLI's embedded node discards its keyring when the command exits, so the ciphertext could never be opened. The refusal holds also with `--data-dir`. Use a server transport. |
| A verb refused over REST because of its address or a redirect | `encrypt`, `decrypt`, `rewrap`, `rotate` and `retire` need an `https` address and follow no redirect. `status` with a login token is refused on an address that is not `https`. |
| Every verb refused over MCP before anything is sent | The MCP address is not `https`: the session sends your credentials from its first request. |
| `decrypt` refused | The `--aad` differs from the one used to encrypt, or the ciphertext's version was retired. |
| `retire` refused | The version is the current one. Rotate first. |
| Permission denied | Your role lacks the verb's `dek:` permission. A tenant admin is refused `encrypt`, `decrypt` and `rewrap`: use a principal with the Operator role. |
| Rotating did not protect old data | Expected: rotation affects new writes only. Rewrap the old ciphertexts. |

## What this feature does not do

- **It does not manage master keys.** That is [`../kms/`](../kms/user.md).
- **It does not cap how much data one version seals.** An AEAD key is only safe
  for a bounded number of encryptions, and the keyring does not count them.
  Rotate on your own schedule.
- **It does not find your ciphertexts.** Rewrap them yourself before retiring
  a version.
- **It does not protect against a lost barrier.** The keyring lives under the
  barrier; see [`../barrier/user.md`](../barrier/user.md).
- **It has no key escrow.** Retiring a version is final.
