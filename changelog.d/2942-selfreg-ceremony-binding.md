### Fixed

- Self-registration now adopts an existing account only for the credential ID the verified WebAuthn ceremony reports, never one named in the request body. A refused adoption (409) leaves the tenant and the existing account untouched; any other failure after the finish created its tenant removes that tenant on a detached context, so no orphan tenant is left and a retry gets the same name; a tenant that existed before the request is never removed (#2942).
