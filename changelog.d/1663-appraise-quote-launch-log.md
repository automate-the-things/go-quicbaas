### Added

- **`quicbaas attestation appraise-quote` sends a launch log.** `--launch-log`
  takes the node measurement log of a measured launch as a JSON array, and
  `--pcr-bank` names the bank its PCRs were quoted in. A file with no entries is
  refused. The Go SDK gains the `image-signer` and `manifest-signer`
  endorsement-kind constants (#1663)
