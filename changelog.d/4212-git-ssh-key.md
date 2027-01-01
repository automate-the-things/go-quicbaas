### Fixed

- **A project clone over SSH offers its stored key to the git server
  (go-quicbaas#4212).** ssh was limited to configured identities but none was
  configured, so the server refused the login. The clone now names the key's
  public half, and the private key stays in the key store.
