### Changed

- `quicbaas fleet deploy` reads the CA of every control-plane member before it
  issues or writes anything, retries a bounded number of times while a
  member's CA is missing, and then fails with an error naming the missing
  members, so server-ca.crt is written only with the complete set (#1677).
- A trust change for one fleet node host retires only that host's pooled
  node-link connections; other hosts keep theirs (#1677).
- A local deploy (`quicbaas fleet deploy --local`) checks the node
  certificate's names with the CA's fleet-node profile and refuses a name the
  profile refuses before anything is written (#1677).
- The server's CA getters and the code paths that read the platform CA after
  start read it through the same snapshot `UpdateCA` replaces it under (#1677).
