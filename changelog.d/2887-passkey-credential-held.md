### Fixed

- Passkey registration refuses a credential ID another account already holds (#2887). Before, a fido2 factor that was already enrolled counted as success whichever account it belonged to. Now:
  - If the factor belongs to another account, the registration is refused (`iam.WebAuthnCredentialHeldError`) and the credential it wrote is rolled back.
  - If the relying party already stores the credential under another account, the registration is refused before anything is written.
  - If the factor's owner cannot be read, the registration fails closed.
  - Re-registering a credential the same account already holds still succeeds.
