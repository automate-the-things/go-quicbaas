# #3433 open questions

Questions 1 to 24 are decided. This file holds question 25, which the
implementation of question 24 raised.

## Q24: the node in the production posture (`security.require_authz: true`)

**Status: decided, option (a), with three grants. Done.**

Main's login tests boot the node with `security.require_authz: true`, and
the pinned go-qrdb authorizes every call through the embedded client. Three
in-process flows reached it with no caller and were refused. The owner's
decision: these flows run on the node's own services, as first boot does,
and the node's service principal carries only what each needs.

1. Tenant provisioning's role writes. A new tenant's built-in roles (the
   tenant manager's seeder, `nodeTenantRoleSeeder`), the tenant-admin role
   (go-qrdb's `ProvisionTenant`, given the node's Role service) and the
   check of the admin's roles when the admin is created
   (`nodeRoleCheckStorage`, answering only inside the target tenant) run on
   the node's Role service, as first boot does. No grant: the principal is
   refused role writes. Without a node Role service the IAM adapters serve,
   as before.
2. The WebAuthn store. A ceremony no caller is behind (a passkey invite
   activation, a login) runs on a relying-party instance over the node's own
   stores: the User and user auth-factor services, and the data services
   resolved through the registry the qrdb.v1 data RPCs use, pinned to the
   ceremony's tenant's default database. A ceremony a caller drives runs on
   the embedded client as that caller. No grant. The login factor verifier
   runs the ceremony in the login tenant.
3. The go-xkms module's own host storage. It binds the service principal
   (`WithServiceModuleServiceContext`), which gains `databases:create`,
   `index:create`, `index:query` and `index:scan`: the module's databases
   and the indexes of its DAOs. Its KV calls use the grant the principal
   already held.

Tests: the principal is refused a user read and a role write; it may create
the module's database while an outside caller may not; an outside caller is
refused a role write and a credential record write; the provisioning role
check answers only inside its tenant; a ceremony with a caller never reaches
the node's stores.

## Q25: what remains under `require_authz` after Q24

**Status: open. Provisional choice (c), marked below; no further change.**

Of the thirteen tests named under Q24, three pass. Ten still fail, for the
two causes below: one of the four `TestTenantProvisioner_*Passkey*` tests,
and the nine tests built on `newOperatorTLSIntegrationNode`.

1. The go-xkms module's PIV login (`/api/v1/auth/login/piv`). The module's
   host composition resolves the certificate's user through
   `auth.NewQRDBUserStore(hc.QRDBClient.Users())`
   (go-xkms `pkg/api/rest/host.go`), the host's embedded client, on a public
   route with no caller, so go-qrdb refuses the lookup and the login answers
   401. go-xkms's own daemon resolves the same lookup on the node's own User
   service (`auth.NewQRDBServiceUserStore`, `pkg/server/server.go`), but the
   module offers the host no option for it, and the service principal, a
   system-tenant identity, cannot read another tenant's users. Every test on
   `newOperatorTLSIntegrationNode` fails here, at the fixture's probe login:
   `TestPIVLogin_CertProvisionedTenantAdminLogsIn`,
   `TestPIVLogin_CertProvisionedTenantAdminTokenCarriesTenant`,
   `TestOperatorTLS_ProvisionedTenantAdminCertReachesLogin`,
   `TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS`,
   `TestOperatorTLS_UnknownCACertIsNotAccepted`,
   `TestInitializeCA_OperatorCert_ClientCAsTrustOperatorAndPlatform`,
   `TestTenantSAN_ForeignCACertNamingTenantIsRefused`,
   `TestTenantSAN_ForeignCACertNamingNoTenantPasses`,
   `TestTenantSAN_ClusterCACertNamingTenantPasses`.
2. The passkey login after an invite activation.
   `TestTenantProvisioner_InvitedAdminActivatesWithPasskey` activates the
   admin and begins the login; `POST /api/v1/auth/login/finish` answers 401
   because the node's login finish reports `factor not found` before the
   factor verifier is called. The fido2 factor is written at activation
   through the server's attestation recorder, in the tenant. Not traced
   further.

### Options

- **(a)** go-xkms gives the module host a seam for its certificate user
  store (or resolves it on the node's own User service, as its daemon does),
  and this server wires it. Item 2 is traced separately.
- **(b)** The host hands the module a qrdb client whose user reads with no
  caller run on the node's own User service. go-qrdb's client exposes no
  transport to wrap, so this needs a second embedded transport built here.
- **(c)** No further change until this is decided. The ten tests above fail.

**Provisional: (c)**, the option that adds no public name and changes no
behaviour. Nothing in this list is skipped or weakened.
