### Fixed

- The console's Backup, Nodes and Projects screens show a family the connection does not carry as not available (on Projects, the SDLC module as absent) when the SDK refuses it with its typed transport error. Before, they tested for a family the SDK no longer leaves unset (#1693).
- Dates and times the server never set (Go's zero time, 0001-01-01T00:00:00Z) show as an em-dash, not as 12/31/1 (#1693).
- Decompose on the Tasks screen sends the task's subject and description, scoped to its project, and reports the number of work items returned. Before, every Decompose was refused as missing its description (#1693).
