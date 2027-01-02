### Fixed

- IAM: a cluster node that held another platform-token signing key than the replicated store refused every token its peers issued (401, `signing key "..." not found in issuer JWKS`) until it restarted. It now reads the stored key again when a token names a key it does not hold, and at most every 10 seconds otherwise, and uses the stored key. Tokens it signed with its earlier key still verify on that node. Each node logs the ID of the signing key it loaded at start, and logs a warning when it replaces a differing key or cannot refresh its key (#4809).
