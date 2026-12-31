### Added

- `quicbaas iam user suspend <user-id>` and `quicbaas iam user unsuspend <user-id>` CLI verbs (#1657). User suspension is go-qrdb IAM state not yet served (go-qrdb#801), so both verbs currently report the client's typed refusal (`UserSuspensionUnsupportedError`), exit non-zero and change nothing.
