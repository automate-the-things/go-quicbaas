### Security

- Passkey registration refuses a credential ID that is already registered to another account (#2887). Before this fix, the login factor store's "already enrolled" answer counted as success, whichever account held the factor. Now the registration fails with `WebAuthnCredentialHeldError` and the credential it wrote is rolled back. The other account's credential and login factor are left untouched. If the registrant's own factors cannot be read, the registration is refused the same way. Registering the same credential again for the same account still succeeds.
