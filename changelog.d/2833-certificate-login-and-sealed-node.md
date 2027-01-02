### Changed

- A node's own barrier is initialised by `quicbaasd init` only, on the data
  directory of the stopped node. A running node refuses `quicbaas barrier
  init` on every transport. (#2833)
- **Breaking:** the subject of a login response (`identity.subject`) is the
  account's user ID in decimal, no longer the username, so it stays the same
  when the account is renamed. The session token carries the same ID in its
  `uid` claim. A client that needs the username reads the token's `sub` claim,
  which is unchanged. (#2833)

### Fixed

- `quicbaasd init` follows `server.mode`. With `cluster` it initialises the data
  directory of a single-member cluster, which it refused before. (#2833)
- A caller that authenticates with a client certificate is recognised as the
  user account the certificate names, and a certificate that names no account
  is refused as unauthenticated. (#2833)
- The first administrator can log in on a new server, when no other user is
  signed in. (#2833)
- A sealed node reports the state of its barrier. (#2833)
- The status of a sealed barrier says that it is sealed and whether it is
  initialised, on every transport and in the command line output. The strategy
  and the time of the initialisation are shown once the barrier is unsealed.
  (#2833)
