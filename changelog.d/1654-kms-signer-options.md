### Fixed

- The `crypto.Signer` of a KMS key refuses signer options it cannot honour:
  RSA-PSS, Ed25519ph, Ed25519ctx, a hash other than the one the key signs
  with, and a digest of another length. The refusal is an invalid-input
  error that names what was asked and what the key supports; before, the
  options were ignored and the signature did not verify (#1654).
