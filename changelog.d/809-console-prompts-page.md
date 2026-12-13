### Added

- Web UI: a Prompts page under Software factory lists a set's prompts at a scope, shows a prompt's effective text, resolution chain, history and diff against its parent, and edits, rolls back and resets it, each write guarded by the version the page read (go-quicbaas#809).
- Web UI: the job page lists the prompt versions the job ran with, each linking to the Prompts page at that version (go-quicbaas#809).
- TypeScript SDK: `JobStatus.prompts` carries the prompt versions a job ran with, as the server's job status sends them (go-quicbaas#809).
