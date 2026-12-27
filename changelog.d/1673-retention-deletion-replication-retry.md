### Fixed

- **Retention deletion is complete and keeps an overwritten object (go-quicbaas#4196).**
  An object that is replaced or given a longer period while the retention scan
  runs is kept, together with its data. Data that could not be deleted, because
  its backend failed or was not available, is tried again on each scan. A scan
  now reads the whole catalog and not only the first 1000 objects.
- **A failed replica copy is retried (go-quicbaas#4197).** A replication task
  with a failed target was counted as a success and never tried again. It now
  uses the configured retries, and is counted as failed after the last one.
