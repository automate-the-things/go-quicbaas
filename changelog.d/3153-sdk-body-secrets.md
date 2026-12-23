### Changed

- The Go SDK REST and MCP transports refuse a call that carries a secret in its body or URL over plaintext http unless the caller sets WithInsecurePlaintextCredentials, and refuse its redirect to http or to another host; IntrospectionLivenessChecker requires https (#3153).
