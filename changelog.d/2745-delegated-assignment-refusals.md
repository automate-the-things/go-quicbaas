### Security

- A tenant caller's update of an admin assignment is checked as the
  assignment will stand after the merge: a partial update is refused when
  the stored role or permissions are ones only super_admin may grant, so
  it can no longer keep or bring back such a grant (#2745).
- A tenant caller's update of an admin assignment is refused when the
  assignment's user is not a user of the caller's tenant (#2745).
- The embedded transport's create, get, update and delete assignment
  handlers apply the same delegated-grant checks as REST, gRPC and MCP:
  an embedded tenant caller is refused a grant over another tenant, the
  super_admin role and super_admin-only permissions (#2745).
- An admin permission check by a tenant caller no longer returns the id,
  role or reason of a granting assignment that is not wholly in the
  caller's tenant; the allowed/denied answer is unchanged (#2745).
- A tenant caller's denied admin permission check reflects only
  assignments wholly in the caller's tenant: another tenant's expired
  assignment is not noted, and a denial from a shared assignment is
  reported as not granted (#2745).
- A tenant caller's assignment create or update is refused unless the
  resolved user belongs to the caller's tenant (#2745).
- The embedded admin permission check gives a tenant caller the same
  tenant-confined answer as REST and gRPC (#2745).
- A tenant caller's assignment update is written only if the stored
  assignment is still the version that was checked; a concurrent change
  causes the update to be re-read and re-checked (#2745).
- A tenant caller's assignment create or update requires the resolved
  user's id to equal the requested user id (#2745).
- An admin permission check confirms the caller's tenant scope before
  reading the requested tenant's assignments (#2745).
- An admin permission check counts a shared assignment only by its system
  record, so a revoked or expired shared assignment grants nothing (#2745).
- A granted admin permission check is explained from a grant the caller
  may see whenever one exists (#2745).
- The REST role-assignment test binds the caller's tenant from its
  identity and covers a cross-tenant caller and a system caller (#2745).
- Deleting an admin assignment leaves a revocation marker in the system
  store, so no tenant's leftover copy grants again, one in a tenant the
  assignment was moved from included. A delete whose cleanup or audit
  outcome failed still revokes, and can be made again to finish (#2745).
- An admin assignment update or delete is recorded in the audit log before
  it takes effect, then with its outcome; one that cannot be recorded is
  not made (#2745).
- An admin assignment list applies its filters and pages to the
  authoritative record of each assignment, so a revoked assignment is not
  listed as active from a tenant's old copy (#2745).
- The admin manager refuses to start on an assignment store without
  conditional writes, which could keep a grant but not revoke it (#2745).
- Changing the assignment an update returned no longer changes the grant
  held by the in-memory assignment store (#2745).
