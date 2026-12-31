### Fixed

- A state write refused because its request context ended now deletes the blob it wrote, instead of leaving it orphaned, since blob cleanup runs on its own short-lived context (#3766)
