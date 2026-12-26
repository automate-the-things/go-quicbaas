### Changed

- The Go SDK REST and MCP transports refuse a call that carries a secret in its body or URL over plaintext http unless the caller sets WithInsecurePlaintextCredentials, and refuse its redirect to http or to another host. The rule covers raw MCP calls and the secret, parameter, provider account, key import, dynamic role and storage backend writes, and an error of such a call names only the scheme and host of its URL. IntrospectionLivenessChecker requires https (#3153).
