### Added

- **The SDK root package builds the secrets client and names every type it
  uses (go-quicbaas#2609).** `quicbaas.NewSecretsClient(t)` builds the secrets
  client over a consumer's own `quicbaas.Transport`, and the root package now
  aliases every secrets request and response type it did not before
  (`EnsureSecretRequest`, `EnsureSecretResponse`, `GetSecretDataResponse` and
  `SecretStatus` with its three values). A consumer reaches every secrets
  operation through `sdk/go` alone, without generated `api/proto` types.
  Before, it had to import `sdk/go/client/secrets` or the generated
  `api/proto` clients.
