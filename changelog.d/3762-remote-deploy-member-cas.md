### Added

- `GET /api/v1/xkms/ca/node-link-trust` (`ca:read`) serves the CA of every
  control-plane member that may dial a fleet node, read at the request; it
  answers 503 naming the missing members while the set is incomplete
  (#3762).

### Changed

- `quicbaas fleet deploy` run from a workstation reads the member CAs from
  the control plane at `--address`, over the same `--tls*` credentials as
  its certificate issuance, instead of refusing. A set the control plane
  reports incomplete is read again; a read that cannot be made, is refused
  or returns an empty set still stops the deploy before anything is issued
  or written (#3762).
