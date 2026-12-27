### Changed

- Breaking: file stores written by an earlier version are refused by the go-qrdb this release uses, which opens only stores that carry its format marker. There is no migration for them (#2833).
- The certificate store has its own directory under `certs` (#2833).
- Passkeys registered with an earlier version are carried over into their tenant's credential store when that store is first opened. A passkey that cannot be moved stays where it is and is logged (#2833).
- Acting on another account's sign-in asks `tenants:delete` in place of `tenants:create`, so a role that holds only `tenants:create` no longer opens these calls. On REST they are beginning and completing an MFA enrollment and beginning and verifying an MFA challenge for another account, and changing another user's email, username or sign-in methods. On gRPC (`IAMService/UpdateUser`) and MCP (`quicbaas_iam_user_update`) it is every change of a user's email, username or sign-in methods. On REST a user still does all of this for their own account without the grant (#2833).

### Fixed

- A tenant's administrator can enrol MFA for an account of its tenant and change that account's email, username or sign-in methods. Those calls asked `tenants:create`, which only the system tenant can use (#2833).
- A user is created in the tenant its record names (#2833).
- A certificate login finds the certificate's holder before anyone is signed in (#2833).
- Passkey registration and login calls that no signed-in user is behind run in the relying party's tenant, no longer as the platform's service principal, which go-qrdb refuses outside the system tenant. A call made by a signed-in user is still checked as that user (#2833).
- A signed-in user without a role lists their own passkeys. Adding and deleting a passkey need calls that go-qrdb refuses such a user (#2833).
- The login factor of a passkey is written in the tenant the relying party belongs to. A self registration, which nobody is signed in for, wrote it in whatever tenant the call carried, or in none (#2833).
