### Fixed

- **A retention period in days now ends.** The period was compared in the wrong unit and was never reached. The first retention scan after the upgrade deletes every object whose period has already ended, and this cannot be undone. Before upgrading, raise the period of any object you want to keep. (#4196)
