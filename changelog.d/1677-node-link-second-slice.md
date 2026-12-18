### Changed

- `quicbaas fleet deploy` reads the CA of every control-plane member before it
  issues or writes anything, retries a bounded number of times while a
  member's CA is missing, and then fails with an error naming the missing
  members, so server-ca.crt is written only with the complete set. A
  published CA must hold a CA certificate; a member whose bundle holds none
  is named. A build with no source of the member CAs refuses the deploy
  (#1677).
- After `UpdateCA` the member republishes its CA, retrying until it is
  written, so a deploy from a peer reads the current CA (#1677).
- Every node-link handshake, a reconnect of a retained connection
  included, verifies the node under the CAs trusted at that moment. The CA a
  connection verified under is recorded per connection after the node's
  identity and key check, and a trust change retires only the connections
  whose CA is no longer trusted (#1677).
- A local deploy (`quicbaas fleet deploy --local`) checks the node
  certificate's names with the CA's fleet-node profile and refuses a name the
  profile refuses before anything is written. In the desktop build, a CA that
  gives no fleet-node template check refuses the local deploy (#1677).
- The server's CA getters, the lazily built REST and MCP servers, and the
  code paths that read the platform CA after start read it through the same
  snapshot `UpdateCA` replaces it under (#1677).
