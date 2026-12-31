### Fixed

- The per-tenant barrier documentation and the passphrase lifecycle test
  now state the barrier's state after `init`: a passphrase barrier is
  initialized and unsealed. The test then seals it and checks that a wrong
  passphrase and an empty key are both refused and leave it sealed (#4634).
