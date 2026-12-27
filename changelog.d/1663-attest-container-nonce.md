### Changed

- **`AttestContainer` refuses a nonce the container runtime cannot use
  (go-quicbaas#1663).** The standalone runtime attestor makes its own nonce
  and used to drop the one of the request without saying so. A request that
  names a nonce is now answered with `ErrAttestationNonceUnsupported`
  (unimplemented). Requests without one are answered as before, and an
  attestor registered with `quicbaas.WithContainerAttestor` still receives
  the nonce.
