### Changed

- Breaking: backup object stores written before this release (the go-objstore layout) cannot be opened; go-qrdb's object-storage engine refuses a store without its format marker and there is no migration. Take a fresh full backup after upgrading.
- Breaking: backup object-store credentials are referenced by file (owner-only, mode 0600) through the backup configuration's credential files; inline `access_key`, `secret_key`, `account_key` and `session_token` settings are refused (#3428, #3429).
