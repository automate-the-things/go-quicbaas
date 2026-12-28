### Fixed

- `GET /api/v1/iam/audit` answers 400 naming the parameter when `start_time`
  or `end_time` is not an RFC 3339 timestamp. The value was dropped before,
  so the answer covered more time than was asked (#1659).
