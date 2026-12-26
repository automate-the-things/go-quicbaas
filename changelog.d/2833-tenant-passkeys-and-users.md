### Changed

- Breaking: file stores written by an earlier version are refused by the go-qrdb this release uses, which opens only stores that carry its format marker. There is no migration for them (#2833).
- The certificate store has its own directory under `certs` (#2833).
- Passkeys registered with an earlier version are carried over into their tenant's credential store when that store is first opened. A passkey that cannot be moved stays where it is and is logged (#2833).

### Fixed

- A user is created in the tenant its record names (#2833).
- A certificate login finds the certificate's holder before anyone is signed in (#2833).
- Passkey registration and login calls that no signed-in user is behind run in the relying party's tenant, no longer as the platform's service principal, which go-qrdb refuses outside the system tenant. A call made by a signed-in user is still checked as that user (#2833).
- A signed-in user without a role lists their own passkeys. Adding and deleting a passkey need calls that go-qrdb refuses such a user (#2833).
