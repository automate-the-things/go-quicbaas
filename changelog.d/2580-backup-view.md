### Added

- Web UI: the Backup view under Cluster creates a full backup of the node's live data, lists every backup by ID and type, verifies and deletes them, and restores one into the live data after a confirm dialog (go-quicbaas#2580).
- TypeScript SDK: `client.backups` (`BackupsClient`, `RestBackupsClient`) covers create, list, delete, restore, status and verify over `/api/v1/backups` (go-quicbaas#2580).
