### Fixed

- **`AttestContainer` keeps the kind of a container runtime's error
  (go-quicbaas#1663).** The standalone runtime attestor answered every
  failure as an internal error. A container that is not found, an operation
  the runtime does not support, a host with no attestation to offer and an
  invalid request now each answer with their own code on every transport.
  Other failures, evidence the Verifier did not accept included, stay
  internal.
