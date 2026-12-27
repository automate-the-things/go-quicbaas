### Fixed — SDK: IAM user, role and tenant lists page on every transport

- sdk/go: over REST, HTTP/3 and MCP the user, role and tenant lists now honour
  `PageSize` and `PageToken` and return `NextPageToken` and `HasMore`. Before
  this the first 100 entries came back whatever was asked, and nothing said
  that more followed. A malformed page token is refused with an invalid input
  error, and the page size is capped at 999 (#2335).
