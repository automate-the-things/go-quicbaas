# Bootstrap — Engineering

> **Status: NORMATIVE** · Last verified: 2026-12-23

## Where the code is

| Path | Contents |
|---|---|
| `cmd/quicbaasd/init.go` | `quicbaasd init`: flags, validation, first boot without listeners |
| `pkg/initmarker` | The `.quicbaasd_init_done` marker |
| `pkg/server/init_marker.go` | Barrier strategy precedence at start |
| `pkg/server/iam_init.go` | First boot and the administrator's credential |
| `pkg/api/sealedwindow` | Operations a sealed server answers |
| `internal/seedguard` | Refusal of `bootstrap.seed` |
| `cmd/quicbaas/init.go`, `init_ceremony.go` | The operator's ceremony verbs |
| `sdk/go/xkms/trust/bootstrap` | Re-export of go-xkms's trust-bootstrap library |

## First boot

At start the daemon looks for a usable administrator. If there is none it takes a
cluster-wide claim, so that one node does the work, and then:

1. creates the `system` tenant, the built-in roles and the `admin` user with
   the `Admin@system` grant, through go-qrdb;
2. issues the administrator's certificate and binds its SPKI thumbprint to the
   user;
3. enrols the certificate as an `mtls` factor, and any factor named in
   `auth.admin_factors`;
4. writes the bundle to `<data-dir>/admin/` and prints a banner to standard error;
5. writes the `super_admin` assignment.

The assignment is last because the next start reads it as "first boot is done". A
first boot that stops early leaves no assignment, and the next start resumes it.

A usable administrator has a `super_admin` assignment without tenant ids, and its
user exists and may authenticate. A lookup that fails is an error, not an absence.

First boot runs whatever the values of `auth.allow_password_auth` and
`auth.insecure_dev_mode`. The administrator needs no invite.

## Failure rules

A failed first boot stops the daemon with `NoAdministratorError`, which names the
cause.

| Error | Cause | Remedy |
|---|---|---|
| `ErrNoSPIFFETrustDomain` | A CA exists but `iam.spiffe_trust_domain` is empty | Set it and restart |
| `ErrNoDataDirForAdminBundle` | No `storage.data_dir` to write the bundle to | Set it and restart |
| `ErrEmptyAdminCSR` | The CSR file is empty | Fix the file and restart |
| `BootstrapAdminUnusableError` | A resumed first boot found an administrator that cannot authenticate | Reactivate the account, or delete it, and start again |
| `CertLoginFactorEnumerationError` | A resumed first boot could not read every login factor of the administrator | Restart once the factor store lists strictly (see below) |
| `AdminBundleNotDeliveredError` | A reissue still delivered no bundle | Wipe the data directory and bootstrap again |

A resumed first boot issues a new certificate, binds it in place of the
undelivered one and writes the bundle before the assignment. Do not wipe the data
directory for any other error in this table.

### Superseded login factors

Before the assignment, a resumed first boot revokes each login factor that an
earlier first boot enrolled for a superseded certificate. A factor it cannot read
would stay active and could log in later, so it lists the factors strictly, through
`iam.StrictUserAuthFactorLister`.

- **With a CA**, the listing runs under the first-boot claim, before any credential
  changes. If it fails, first boot stops, and the certificate already bound can
  still log in.
- **Without a CA**, first boot issues and revokes nothing. It refuses the assignment
  unless it can account for every credential of the administrator. A start with the
  CA reissues the certificate and finishes the recovery.

Without a CA, a resumed first boot refuses the assignment when:

- the administrator has an active first-boot certificate factor that is not the bound
  one, or the strict listing fails;
- the administrator has no certificate binding but has an active first-boot
  certificate factor, or the store cannot say whether any factor is active. An
  administrator with no binding and no active factor never had a certificate and is
  not affected;
- the bound certificate has no delivery record.

First boot writes the delivery record, `quicbaas/first-boot/admin-credential-delivered`,
after the bundle is on disk and before the banner and the assignment. It holds the
user ID and the SPKI thumbprint, and no key material. If the write fails, first boot
stops. A certificate that the operator supplied needs no record. An administrator
whose credential was delivered before this record existed needs one start with the CA.

The first boot that creates the administrator skips this step, because a new user has
no earlier factor.

The `UserAuthFactor` service of go-qrdb has no strict listing yet: its `List` skips a
factor it cannot read. Until go-qrdb has one, on the embedded node a resumed first
boot stops here with a CA, and without a CA it refuses an administrator that has a
certificate binding or any active factor (go-quicbaas#2992).

| Test in `pkg/server` | What it proves |
|---|---|
| `TestFirstBoot_CALessRetryWithEmptyBindingRefusesActiveFirstBootFactor` | An empty binding does not hide an active first-boot factor or a store that cannot answer |
| `TestFirstBoot_CALessRetryWithEmptyBindingAcceptsOperatorFactor` | A certificate the operator supplied is not a first-boot factor |
| `TestFirstBoot_CALessRetryWithoutIssuedCertificateCompletes` | An administrator that never had a certificate is not affected |
| `TestFirstBoot_CALessRetryAfterFailedSweepRefusesGrant` | An active superseded factor refuses the assignment |
| `TestFirstBoot_CALessRetryAfterFailedDeliveryRefusesGrant` | A certificate whose key was not delivered refuses the assignment until a start with the CA |
| `TestFirstBoot_CALessRetryWithBoundCertWithoutFactorRefuses` | A bound certificate with no factor and no record refuses the assignment |
| `TestFirstBoot_CALessRetryWithOperatorCertCompletes` | A bound certificate the operator supplied needs no record |
| `TestFirstBoot_CALessRetryWithUnreadableDeliveryRecordRefuses` | A record that cannot be read is not a delivery |
| `TestFirstBoot_StopsWhenTheDeliveryCannotBeRecorded` | No banner and no assignment without the record |
| `TestFirstBootDeliveryRecord` | The record is written and replaced by guarded writes only |

## Enrollment paths

| Path | Setting | Written to `<data-dir>/admin/` |
|---|---|---|
| Generate (default) | — | `admin.crt` and `admin.key` |
| Sign a CSR | `auth.bootstrap_admin_csr_path` | `admin.crt` |
| Existing certificate | `auth.bootstrap_admin_piv_cert_path` | — |

Prefer the CSR path in production: the private key never reaches the server. An
unreadable or empty CSR fails first boot; it does not fall back to a generated key.
The existing-certificate path binds the SPKI thumbprint and the SHA-256 of the
certificate, and makes the user active. It does not enrol `auth.admin_factors` and
prints no banner. `quicbaasd init` reads this key too, and binds the certificate
in its own first boot. It takes the extra factors and the passkey device from its
flags when they are given, else from `auth.admin_factors` and
`auth.passkey_device`.

The directory has mode `0700` and its files `0600`. The SPKI binding survives a
renewal that keeps the same key pair.

## Certificate Authority Requirement

A certificate needs a CA, and the CA is created only when `security.tls_enabled`
is true. Without it first boot creates the administrator with no certificate and
logs a warning. `quicbaasd init` turns TLS on for its own run, so that the CA
exists in the data directory for the next start.

## SPIFFE Trust Domain Is Required for Headless Login

`iam.spiffe_trust_domain` puts
`spiffe://<trust-domain>/tenant/system/user/admin` into the certificate. Login
finds and pins the tenant from that name. Without it a new server cannot resolve
the tenant, so first boot fails with `ErrNoSPIFFETrustDomain` when a CA exists.
The value is never invented, because a later change would invalidate every
certificate already issued.

### Setting It from an SDK Consumer

```go
cfg := sdk.EmbeddedServerConfig()
cfg.IAM.SPIFFETrustDomain = "quicbaas.example.test"
srv, err := sdk.NewServer(cfg)
```

`cfg` is an `sdk.ServerFullConfig`. The embedded go-qrdb node receives the same
trust domain. An embedded server whose barrier is sealed does not start; it returns
`EmbeddedSealedBootError`. Give it `server.WithSealPassphrase` or an auto-unseal
strategy.

## Separation of duties

In FIPS mode the administrator has only the `Admin@system` grant, and the
all-permission `Owner` role is not created.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `iam.spiffe_trust_domain` | empty | Trust domain of issued certificates |
| `auth.bootstrap_admin_csr_path` | empty | The administrator's CSR |
| `auth.bootstrap_admin_piv_cert_path` | empty | An existing administrator certificate |
| `auth.admin_factors` | empty | Extra administrator factors |
| `auth.passkey_device` | empty | FIDO2 device for the administrator |
| `server.sealed_bind_host` | `127.0.0.1` | Bind address before unseal |
| `bootstrap.seed` | empty | Not applied. When set, init and start fail: `ErrSeedNotApplied`, or `ErrSeedWithoutTrust` without a `seed_trust` |
| `bootstrap.seed_trust` | empty | One PEM public key; required with `bootstrap.seed` |

## See also

- [Architecture](architecture.md) · [API](api.md) · [CLI](cli.md)
- [Sealed-window boot](../barrier/engineering.md#sealed-window-boot)
- [go-qrdb ceremony engineering](https://github.com/automate-the-things/go-qrdb/blob/main/docs/ceremony/engineering.md)
