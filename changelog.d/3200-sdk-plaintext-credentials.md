### Changed

- The Go SDK REST and MCP transports refuse a credentialed request over plaintext http unless the caller sets WithInsecurePlaintextCredentials (#3200).
