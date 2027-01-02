# Cloud / Hardware Barrier Seal Integration Tests

End-to-end integration tests for the cloud- and hardware-backed barrier
sealing strategies that go-xkms supplies and quicbaas composes through the
seal factories (`pkg/server/seal_factory_<backend>.go`; for tpm2
`pkg/server/seal_factories.go`).

Each test boots a fresh `quicbaasd` configured with one strategy pointed at an
emulator, then drives the barrier lifecycle through the CLI over gRPC:

```
barrier init  ->  barrier status  ->  barrier seal  ->  barrier unseal
```

and asserts that the barrier comes back unsealed. The daemon binary under test
must be built with the seal build tag of the backend, so that the factory is
compiled in; the make targets below do this. Only the tpm2 factory is in every
build.

## How a strategy is selected at runtime

The CLI flag `barrier init --barrier-strategy` accepts only
`none`, `passphrase` or `shamir`. Cloud and hardware strategies are selected
in the **daemon's** configuration (`seal.strategy`), not in the CLI. The
harness (`harness_test.go`):

1. runs `quicbaasd init --barrier-strategy none --data-dir <dir>`, which
   writes a `.quicbaasd_init_done` marker that records the strategy, then
2. runs `quicbaasd start --config <dir>/seal.yaml` with the strategy in the
   seal YAML and `QUICBAAS_SEAL_STRATEGY=<id>` in the environment. The
   explicit setting wins over the strategy in the init marker.

The system barrier has no separate initialize verb (go-qrdb brings it up only
through the init ceremony): the daemon brings the data-plane `StorageBarrier`
up at start with the strategy it was built with (`bestStrategy()` picks the
single registered cloud strategy). The `CloudKMSStrategy` seals/unseals the
root key autonomously via the KMS — no passphrase.

`quicbaasd init` refuses to run without `iam.spiffe_trust_domain`. The harness
gives the init step no configuration file and only `PATH` and `HOME` in its
environment, so that setting is not there.

The CLI calls `barrier init` with `--barrier-strategy passphrase`. The server
passes on only the secret of that request, not its strategy, and answers
success when the barrier is already initialised.

## Backends

| Backend  | Tag       | Runs against               | Test |
|----------|-----------|----------------------------|------|
| awskms   | `awskms`  | Floci KMS                  | `awskms_test.go` |
| vault    | `vault`   | HashiCorp Vault dev server | `vault_test.go` |
| pkcs11   | `pkcs11`  | SoftHSM2 (CGO)             | `pkcs11_test.go` |
| tpm2     | `tpm2`    | swtpm                      | `tpm2_test.go` |
| gcpkms   | `gcpkms`  | real Google Cloud only     | none |
| azurekv  | `azurekv` | real Azure only            | none |

### awskms: Floci KMS

`awskms_test.go` creates a symmetric AES-256 key in Floci via the AWS SDK,
then points `seal.awskms.endpoint` at Floci. It needs no real credentials.
Compose service: `floci`.

### vault: HashiCorp Vault dev server

`vault_test.go` enables the Transit engine and creates an `aes256-gcm96`
Transit key on a `vault server -dev` instance, then points `seal.vault.address`
at it. The root token is fixed. Compose service: `vault`.

### pkcs11: SoftHSM2

`Dockerfile.seal-hardware` builds SoftHSM2 and sets `SOFTHSM2_LIB` to its
library. `pkcs11_test.go` initialises its own token with `softhsm2-util` and
sets `seal.pkcs11.{library, token_label, pin, key_label}`.

### tpm2: swtpm software TPM

The daemon's tpm2 factory has no build tag; the test file needs `tpm2`.
`tpm2_test.go` provisions the software TPM at `SWTPM_HOST`:`SWTPM_PORT` and
sets `seal.tpm2.{use_simulator, simulator_host, simulator_port, key_dir}`.
Compose service: `swtpm1`, built from
[`test/integration/docker/swtpm/Dockerfile`](../docker/swtpm/Dockerfile).

### gcpkms: needs real Google Cloud

`fake-gcs-server` emulates **Cloud Storage object** operations only, not the
**Cloud KMS** `Encrypt`/`Decrypt` operations the gcpkms seal backend invokes.
To try the backend against Google Cloud:

1. Create a key ring and a symmetric crypto key in Cloud KMS. The daemon looks
   the key up when it starts and creates it if it is not there.
2. Provide credentials (`GOOGLE_APPLICATION_CREDENTIALS` or
   `seal.gcpkms.credentials_file` names a service account JSON file) that may
   read the key, and encrypt and decrypt with it.
3. Set `seal.gcpkms.{project_id, location_id, key_ring_id, key_id}` and use a
   daemon built with `-tags gcpkms`.

### azurekv: needs real Azure

Azurite emulates Azure **Blob/Queue/Table storage** only, not **Key Vault**.
The backend keeps its AES-256 wrapping key as a Key Vault **secret**, not as a
Key Vault key. To try the backend against Azure Key Vault:

1. Create a Key Vault. The daemon looks the secret for `key_name` up when it
   starts and creates it if it is not there.
2. Provide a service principal (`AZURE_TENANT_ID`/`AZURE_CLIENT_ID`/
   `AZURE_CLIENT_SECRET`, or `seal.azurekv.{tenant_id, client_id,
   client_secret}`) or a managed identity that may read and set secrets.
3. Set `seal.azurekv.{vault_url, key_name}` and use a daemon built with
   `-tags azurekv`.

## Running

```sh
# awskms and vault
make integration-test-seal

# pkcs11 and tpm2
make integration-test-seal-hardware
```

`make integration-test-seal` builds the daemon and the CLI with the tags
`awskms vault` into the `seal-test` image, starts `floci` and `vault`
([`docker-compose.seal.yml`](../docker-compose.seal.yml)) and runs the suite
against them.

`make integration-test-seal-hardware` builds them with `tpm2 pkcs11`
([`Dockerfile.seal-hardware`](../Dockerfile.seal-hardware)), starts `swtpm1`
([`docker-compose.seal-hardware.yml`](../docker-compose.seal-hardware.yml)) and
runs the suite against it and SoftHSM2.

To run the cloud tests directly, with both emulators up:

```sh
go test -v -tags 'integration awskms vault' ./test/integration/seal/...
```

The tests read the binaries from `QUICBAASD_BINARY` and `QUICBAAS_BINARY`, and
the emulators from `AWS_ENDPOINT_URL`, `VAULT_ADDR` and `VAULT_TOKEN`.
