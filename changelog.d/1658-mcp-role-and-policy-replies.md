### Fixed

- The MCP policy simulation hands the attributes of its subject on to the
  decision. It left them out, so a policy that reads an attribute was
  answered for a different subject. An attribute that is not a string is
  refused (#1658).
- The Go SDK reads the role replies of the MCP transport with exact numbers,
  so the nanosecond times of `CreateRole` and `ListRoles` are no longer
  rounded. A reply whose ID, time, count or permissions have the wrong type
  is an error (#1658).
- A role list without a limit returns every role of the tenant and their
  number. It returned the first 100 (#1658).
