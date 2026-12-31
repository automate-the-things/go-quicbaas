### Fixed

- **A project write refused by its writer class answers a conflict
  (go-quicbaas#3525).** A project update, delete, or fleet-node role grant or
  revoke that another writer class refuses now answers HTTP 409 and gRPC
  `AlreadyExists`, not 500 and `Internal`.
