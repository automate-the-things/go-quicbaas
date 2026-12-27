### Added

- `pkg/transparency`: the seam to a transparency log. It has one fixed record for each event (admission, deployment, slot switch, policy change, cluster manifest), and a log that writes each record, its digest and its receipt to the audit trail and refuses the append when either fails (#1675)

### Changed

- The service plane's rollout appends its deployment and slot-switch records through `transparency.Log`. `ServicePlaneRuntime.TransparencyLog` has that type, and `rollout.TransparencyLog`, `rollout.Record`, `rollout.RecordKind`, `rollout.Receipt` and `rollout.ErrNoReceipt` are gone. The switch event is `slot-switch`, and the deployment record also holds the digest of the signed release (#1675)
