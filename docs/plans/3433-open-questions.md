# #3433 open questions

Questions 1 to 23 are decided and done. This file holds the questions the
merge of main raised.

## Q24: the node in the production posture (`security.require_authz: true`)

**Status: open. Provisional choice (c), marked below; no behaviour change.**

### What main brought

Main's #3683 boots the login tests' nodes the way the daemon boots them:
`security.require_authz: true`, the node serving REST on its own listener
(`startLoginNode` in `pkg/server/login_node_handler_test.go`, and the
operator-TLS fixture `newOperatorTLSIntegrationNode` in
`pkg/server/piv_login_tls_test.go`). Before the merge, this branch's tests
of the same flows booted with authorization off.

### What fails

With `require_authz` on, the pinned go-qrdb authorizes every call through
the embedded client. It refuses a call with no identity. It gives a
self-scope permission no system-tenant lift (an operator in the system
tenant cannot act in another tenant). It lets a role's creator grant only
permissions it holds. Several in-process calls on this branch run through
the embedded client with no caller, so the node refuses them:

1. Tenant provisioning's role writes. `pkg/server/iam_init.go:358` seeds a
   new tenant's built-in roles through `qrdbadapter.WrapRole(identityStore)`.
   `pkg/server/iam_tenant_provision.go:272` creates the tenant-admin role
   through `WrapRole(p.identity)`, and `:100` checks the admin user's roles
   through `WrapUser(p.identity)`. All three reach the embedded role client.
   No caller can pass: an operator has no lift into the new tenant, and the
   new tenant has no role for an identity of its own to hold. go-qrdb's
   tenant package documents the way (`go doc github.com/jeremyhahn/go-qrdb/pkg/tenant`,
   EffectiveTenant): "A platform-internal flow that legitimately provisions
   another tenant's records (e.g. seeding a new tenant's built-in roles at
   creation) must act on a store already scoped to that tenant directly,
   never through this function with an elevated identity."
   Error: `iam.role.qrdb.create: ... qrdb/auth: unauthenticated` (no caller),
   or `... self-scope permission: identity not in target tenant` (an operator).
2. The WebAuthn credential store. `pkg/iam/webauthn_xkms_factory.go:496`
   builds it over `qrdbsdk.NewClientDAOFactory(f.params.QRDB)`. Invite
   activation is a public route with no caller, so the host REST surface
   logs `WebAuthn service construction failed ... build credential store:
   dao: failed to build the "webauthn_credentials" DAO: qrdb/auth:
   unauthenticated`, and the passkey ceremony answers 500.
3. The go-xkms module's host storage. The node logs `module host storage
   unavailable module=xkms error="datastore: failed to ensure database
   \"keyversion\": qrdb/auth: unauthenticated"`.
4. The provisioned tenant admin's certificate login on the xkms route
   (`/api/v1/auth/login/piv`) then answers 401 `authentication failed`. Its
   cause was not traced past items 1 to 3.

Failing tests (all `pkg/server`, unit and race): the four
`TestTenantProvisioner_*Passkey*` tests (items 1 and 2), and every test
built on `newOperatorTLSIntegrationNode` (items 1, 3 and 4):
`TestPIVLogin_CertProvisionedTenantAdminLogsIn`,
`TestPIVLogin_CertProvisionedTenantAdminTokenCarriesTenant`,
`TestOperatorTLS_ProvisionedTenantAdminCertReachesLogin`,
`TestOperatorTLS_ProvisionedTenantAdminLogsInOverTLS`,
`TestOperatorTLS_UnknownCACertIsNotAccepted`,
`TestInitializeCA_OperatorCert_ClientCAsTrustOperatorAndPlatform`,
`TestTenantSAN_ForeignCACertNamingTenantIsRefused`,
`TestTenantSAN_ForeignCACertNamingNoTenantPasses` and
`TestTenantSAN_ClusterCACertNamingTenantPasses`.

### Options

- **(a)** Platform flows act on the node's own services, as first boot
  does: tenant provisioning's role writes (built-in roles, the admin role
  and the admin's role checks) go to the node's Role service. The WebAuthn
  credential store and the xkms module's host storage get a caller of
  their own (the server's service principal with exactly the grants they
  call, or the node's own stores). No public name. It changes behaviour:
  these flows work under `require_authz` where they are refused today. A
  trial of the role half (an unexported role client over the node's Role
  service, used by the tenant manager's seeder and the provisioner's
  bootstrap) made provisioning pass under `require_authz`. Items 2 to 4
  remained.
- **(b)** As (a) for provisioning only. The WebAuthn store and the xkms
  module storage wait for go-qrdb or go-xkms to offer a host-authority seam.
- **(c)** No production change until this is decided. Main's authz-on
  fixtures stay, unweakened, and the tests above fail.

**Provisional: (c)**, the option that adds no public name and changes no
behaviour. Nothing in this list is skipped or weakened.
