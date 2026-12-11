### Security

- Measured container launch (#1685): an attested or measured launch now
  starts only after a verified host appraisal; the Verifier rebuilds each
  measurement log entry from its recorded image, configuration and policy
  digests; an attestation reports the measurement the node logged at launch;
  the stored attestation result includes the launch-log verdict; DSSE
  provenance and cluster manifests are verified with the algorithm they were
  signed with; and cluster manifest updates are compare-and-swap, so
  concurrent writers cannot roll a manifest back.
- Measured container launch (#1685): a launch log that records a launch
  register in a PCR bank other than the quoted one is refused as forged.
- Measured container launch (#1685): after a manifest-signer rotation, a
  higher-version cluster manifest from the newly endorsed signer replaces the
  stored one; the stored version still orders writes against rollback.
- Measured container launch (#1685): when the signed reference values name a
  launch register, every launch logged on it must be one they list; a launch
  they do not list fails the baseline check.
