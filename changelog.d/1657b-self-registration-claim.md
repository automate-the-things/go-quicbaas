### Fixed

- Self-registration finish and cleanup now take a durable conditional claim on the tenant record, so cleanup on any node cannot delete an account whose registration completed concurrently (#1657).
- Self-registration begin holds at most 256 pending registrations per node, across every source, and answers `429` with `Retry-After` over that cap before it provisions anything. `iam.self_service_registration.allowed_isolation_modes` now refuses `volume` and `raft` at boot, because begin is anonymous and provisions the tenant before the ceremony (#1657).
- IAM storage reads a missing key as not found, so the first create on an empty store no longer answers already exists (#1938).
