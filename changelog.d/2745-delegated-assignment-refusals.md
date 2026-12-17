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
