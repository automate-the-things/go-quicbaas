### Fixed

- **A job's execution history can be paged from the Go SDK and the CLI.** The
  server already returned a `next_cursor`, but the SDK dropped it.
  `scheduler.HistoryOptions` has a `Cursor`, `scheduler.JobHistoryResponse` a
  `NextCursor`, and `quicbaas scheduler job history` a `--cursor` flag. Its
  output prints the next cursor instead of advice to raise `--limit` (#1676).
