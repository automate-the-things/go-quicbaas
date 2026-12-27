- cli: `quicbaas barrier recovery status` says whether recovery keys exist, and
  `quicbaas barrier recovery delete` removes them after a confirmation (`-y`
  skips it). The transports already served both (#1650).
- cli: the hint `quicbaas init initialize` prints for `claim-share` names the
  flags that exist, `--tls-cert` and `--tls-key` (#1650).
