### Fixed

- Self-registration now adopts an existing account only for the credential ID the verified WebAuthn ceremony reports, never one named in the request body. A finish that fails after it provisioned the registrant removes the tenant it created, so a retry gets the same name, while a refused or failed adoption leaves the tenant and the existing account untouched (#2942).
