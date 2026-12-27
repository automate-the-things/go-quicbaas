### Fixed

- The worker image installs Serena's TypeScript installation where Serena pins tsserver, so a session whose languages include TypeScript reads code by symbol again; the build fails when Serena cannot start the TypeScript server from that path (#3434).
