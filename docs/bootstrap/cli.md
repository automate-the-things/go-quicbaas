# Bootstrap — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

| Command | Runs on | Purpose |
|---|---|---|
| `quicbaasd init` | The server host | Prepare an empty data directory |
| `quicbaas init`, `quicbaas ceremony` | An operator's machine | Drive the ceremony on a running server |
| `quicbaas bootstrap` | A new client | Fetch a server's CA bundle |

## Prerequisite: `iam.spiffe_trust_domain` (required)

`quicbaasd init` refuses to run unless this key is set in the configuration file.
It is not a flag, because the daemon needs the same value at every start.

```yaml
iam:
  spiffe_trust_domain: quicbaas.example.test
```

The CA writes `spiffe://<trust-domain>/tenant/system/user/admin` into the
administrator's certificate, and login finds the tenant from it. Without it login
fails with `login tenant could not be resolved`. Init stops before it creates
anything:

```
init: iam.spiffe_trust_domain is required and is not set.
```

Choose the value with care: certificates issued under one trust domain do not
authenticate under another.

## quicbaasd init

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--barrier-strategy` | `QUICBAAS_BARRIER_STRATEGY` | `passphrase` | `none`, `disabled`, `passphrase` or `shamir` |
| `--passphrase` | — | — | Required for `passphrase`; the root key derives from it |
| `--so-pin` | `QUICBAAS_SO_PIN` | — | Security Officer PIN |
| `--user-pin` | `QUICBAAS_USER_PIN` | — | User PIN |
| `--shares` | `QUICBAAS_SHARES` | — | Total shares, for `shamir` only |
| `--threshold` | `QUICBAAS_THRESHOLD` | — | Shares needed to unseal, for `shamir` only |
| `--hostname` | `QUICBAAS_HOSTNAME` | — | Server host name for this run, also recorded in the marker |
| `--sans` | `QUICBAAS_SANS` | — | Accepted, but has no effect |
| `--credential-strategy` | — | `barrier` | `manual` or `barrier` |
| `--admin-factor` | — | `auth.admin_factors` | Extra administrator factor: `mtls`, `fido2` or `piv`; repeatable. Given, it replaces the configured list. `mtls` is always enrolled |
| `--passkey-device` | — | `auth.passkey_device` | FIDO2 device for the administrator |
| `--init-data-dir` | — | — | Data directory for this run |

The data directory is `--init-data-dir`, else the global `--data-dir` when it is
given, else `storage.data_dir`, else `./data`.

Init also reads `auth.bootstrap_admin_csr_path` and
`auth.bootstrap_admin_piv_cert_path` from the configuration file; with the
second, its first boot binds the certificate of the administrator's PIV key. See
[Enrollment paths](engineering.md#enrollment-paths). With `shamir` init runs no
first boot: the daemon runs it after the unseal and takes these settings from its
configuration file, and `--admin-factor` and `--passkey-device` have no effect.

### Barrier strategies

| Strategy | PINs | What init does |
|---|---|---|
| `none`, `disabled` | Refused | Runs first boot. There is no barrier. For tests only |
| `passphrase` | Both required | Creates the barrier, runs first boot, enrols the PINs |
| `shamir` | Both required, but not stored | Writes the marker only; no barrier exists yet. See [the Shamir flow](#shamir-flow) |

For `shamir`, `--shares` is at least 2 and `--threshold` is from 2 to `--shares`.
`pkcs11`, `tpm2`, `awskms`, `gcpkms`, `azurekv` and `vault` are refused with
`UnsupportedBarrierStrategyError`. `auto` is not valid here. For run-time seal
settings see [the barrier](../barrier/engineering.md#seal-strategy-sealstrategy)
and [crypto backend selection](../composition/engineering.md#crypto-backend-selection-crypto).

### The init marker

Init writes `.quicbaasd_init_done` (mode `0600`) to the data directory. It holds
`barrier_strategy`, `credential_strategy`, `hostname`, `shares`, `threshold` and
`completed_at`. A second init in that directory fails with `InitAlreadyDoneError`.

`quicbaasd start` picks its barrier strategy in this order:

1. a strategy set explicitly in the configuration or environment;
2. the marker, with its share counts. This also turns the seal on, except for
   `none` and `disabled`;
3. the default, `passphrase`, with the seal on only when `seal.enabled` is true.

Start does not require a marker.

### Examples

```bash
quicbaasd init --config /etc/quicbaas/config.yaml \
  --data-dir /var/lib/quicbaas \
  --barrier-strategy passphrase --passphrase "$PASSPHRASE" \
  --so-pin "$SO_PIN" --user-pin "$USER_PIN" \
  --hostname quicbaas.example.com
```

For a test without a barrier:

```bash
quicbaasd init --config test.yaml --init-data-dir ./test-data \
  --barrier-strategy none --credential-strategy manual
```

### Errors

| Error | Cause |
|---|---|
| `SPIFFETrustDomainRequiredError` | `iam.spiffe_trust_domain` is not set |
| `ErrSecretRequiredForSoftware` | `passphrase` without `--passphrase` |
| `PINsNotAllowedError` | PINs given with `none` or `disabled` |
| `UnsupportedBarrierStrategyError` | A hardware or cloud strategy |
| `ErrInvalidCredentialStrategy` | `--credential-strategy` is not `manual` or `barrier` |
| `InvalidAdminFactorError` | Unknown factor in `--admin-factor` or `auth.admin_factors` |
| `InitAlreadyDoneError` | The directory already has a marker |
| `ErrSeedBlank` | `bootstrap.seed` is present but blank |
| `ErrSeedWithoutTrust` | `bootstrap.seed` is set without `bootstrap.seed_trust` |
| `ErrSeedTrustNotPublicKey` | `bootstrap.seed_trust` is not a public key |
| `ErrSeedNotApplied` | Both seed keys are valid; this build does not apply a seed |

## Shamir flow

```bash
# 1. On the server host: record the choice, then start. The server is sealed.
quicbaasd init --config /etc/quicbaas/config.yaml --data-dir /var/lib/quicbaas \
  --barrier-strategy shamir --shares 5 --threshold 3 \
  --so-pin "$SO_PIN" --user-pin "$USER_PIN"
quicbaasd start --config /etc/quicbaas/config.yaml --data-dir /var/lib/quicbaas
```

Init ends by printing the next steps, each a command the CLI accepts:
`quicbaasd start`, `quicbaas init officer register`, `quicbaas init initialize`,
`quicbaas init claim-cert`, `quicbaas init claim-share` and
`quicbaas barrier unseal-shares --shares-file`.

The `barrier init-shamir` verb, which then split the key between the registered
officers, was removed (#1830), and a sealed server refuses
`quicbaas init initialize`. So no verb seals shares to officers on a server that
is started this way. `quicbaas barrier init --barrier-strategy shamir` creates
the barrier from one passphrase and opens it, without officers' shares.

On a server whose shares are already sealed to officers:

```bash
# 1. Each officer claims their share over mutual TLS. It is released once.
quicbaas init claim-share --transport grpc \
  --address quicbaas.example.com:<grpc-port> --tls-ca ca.pem \
  --username alice --tls-cert alice.crt --tls-key alice.key \
  --output alice.share.json

# 2. A quorum unseals. First boot then runs.
quicbaas barrier unseal-shares --share "$SHARE_1" --share "$SHARE_2" --share "$SHARE_3"
```

A claim does not work over the Unix socket, because the server identifies the
officer by the TLS client certificate. The share for step 2 is the `value` field
of the claimed JSON file. Give at least the threshold number of shares in one
call; fewer are refused.

`quicbaas init initialize`, `sign-csr` and `enroll-external-officer` do not work
before the unseal: a sealed server refuses them. The
[API page](api.md#the-sealed-window) lists what a sealed server answers.

## quicbaas init

`quicbaas ceremony` has `status`, `claim-cert`, `claim-share`, `sign-csr` and
`enroll-external-officer` with the same flags. `--output table|json|yaml` sets the
format. `yaml` does not print YAML: for `status` it prints the text of `table`
without the heading, for the other verbs the same text as `table`. On
`claim-cert`, `claim-share` and `officer register`, `--output` is a file path.

| Verb | Flags | While sealed |
|---|---|---|
| `status` | — | Yes |
| `officer register` | `--username`, `--csr` (required), `--output`, `--auth-factor mtls\|webauthn\|piv`, `--auth-ref` | Yes |
| `officer status` | — | Yes |
| `officer list` | — | No |
| `claim-cert` | `--username`, `--csr-key`, `--output` (required), `--spki-pin` (has no effect) | Yes |
| `claim-share` | `--username`, `--tls-cert`, `--tls-key`, `--output` (required) | Yes |
| `initialize` | `--so-pin`, `--user-pin`, `--threshold`, `--so user:/path.csr` (repeatable), `--hostname`, `--sans`, `--credential-seal-strategy manual\|barrier` | No |
| `sign-csr` | `--username`, `--csr`, `--role`, `--so-pin`; writes the certificate to standard output | No |
| `enroll-external-officer` | `--username`, one of `--cert` or `--pubkey`, `--share-index` (from 0), `--auth-factor` | No |

Use the global `--address` and `--transport` to choose the server. Most verbs
also accept `--server`, which has no effect; `sign-csr` does not accept it.

PINs can also come from `--so-pin-file` and `--user-pin-file`, or from
`QUICBAAS_SO_PIN` (then `QUICBAAS_BARRIER_SO_PIN`) and `QUICBAAS_USER_PIN`. The
file wins over the environment, and the environment over `--so-pin` and
`--user-pin`. An `initialize` threshold below 2 means a single
administrator.

The states are `awaiting_init`, `enrolling` and `operational`. The server keeps the
state in memory, so it is `awaiting_init` again after each start.

## quicbaas bootstrap

Each verb fetches the server's CA bundle from this machine. It needs no login and
makes no QuicBaaS API call.

| Verb | Method |
|---|---|
| `auto` | DANE, then Noise, then SPKI, then direct; the first success wins |
| `dane` | TLSA records, verified with DNSSEC |
| `noise` | A Noise channel to a known static key |
| `spki` | TLS with a pinned public key |
| `direct` | Plain HTTPS with no extra verification |

| Flag | Method | Meaning |
|---|---|---|
| `--server-url` | all | HTTPS URL of the server (required) |
| `--bundle-output` | all | File for the CA bundle; standard output when empty |
| `--hostname` | DANE | Zone that holds the TLSA records |
| `--dns-server` | DANE | Resolver for the lookup |
| `--noise-addr` | Noise | Bootstrap `host:port`; derived from `--server-url` when empty |
| `--noise-static-key` | Noise | Curve25519 public key, hex, for Noise_NK |
| `--noise-p256-static-key` | Noise | Uncompressed P-256 point, 130 hex characters |
| `--noise-suite` | Noise | `noise_nk` or `p256_aesgcm`; empty selects by policy |
| `--spki-pin` | SPKI | SHA-256 pin of the server's public key, hex |
| `--method` | `auto` only | Use one method: `auto`, `dane`, `noise`, `spki` or `direct` |
| `--output` | all | `json` or `table` (default); `yaml` prints the text of `table` without the heading |

A pinned suite needs its own key. A FIPS client needs the P-256 key. The global
`--timeout` limits each method, and the whole command.

```bash
quicbaas bootstrap dane --server-url https://quicbaas.example.com:8443 \
  --hostname quicbaas.example.com

quicbaas bootstrap noise --server-url https://quicbaas.example.com:8443 \
  --noise-p256-static-key <130-hex-point> --noise-suite p256_aesgcm

quicbaas bootstrap spki --server-url https://quicbaas.example.com:8443 \
  --spki-pin <sha256-hex> --bundle-output ca.pem
```

JSON output has `ca_bundle_pem`, `method` and, for the SPKI method, `spki_pin`.
When `auto` chooses the method itself, the method is not reported; with
`auto --method spki`, for example, it is.

| Error | Cause |
|---|---|
| `BootstrapServerURLRequiredError` | No `--server-url` |
| `BootstrapInvalidMethodError` | Unknown `--method` |
| `BootstrapInvalidNoiseSuiteError` | Unknown `--noise-suite` |
| `BootstrapEmptyBundleError` | The server returned no certificates |

The methods are described in the
[go-xkms trust bootstrap guide](https://github.com/automate-the-things/go-xkms/blob/main/docs/trust-bootstrap/user.md).

## See also

- [Barrier CLI](../barrier/cli.md)
- [go-qrdb ceremony CLI](https://github.com/automate-the-things/go-qrdb/blob/main/docs/ceremony/cli.md)
