### Fixed

- `GET /api/v1/iam/audit` answers 400 naming the parameter when `start_time`
  or `end_time` is not an RFC 3339 timestamp. The value was dropped before,
  so the answer covered more time than was asked (#1659).
- The same query answers 400 when `limit` is not a number from 1 to 1000 or
  `offset` is not a number of 0 or more. The default page was returned
  before (#1659).
