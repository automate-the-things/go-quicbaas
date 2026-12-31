### Fixed

- Each use of a KMS key is recorded in the node's audit log. Encrypt, decrypt,
  sign, verify, rewrap, data key and MAC operations write a `key_use` event with
  the actor, the tenant, the key ID and version, the operation and the outcome;
  a refused use has the outcome `denied`. Before, no key use was recorded. The
  event holds no key material, plaintext or ciphertext (#1654).
