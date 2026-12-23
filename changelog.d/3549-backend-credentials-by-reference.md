### Changed

- Creating or updating a storage backend refuses a plaintext credential (`accessKey`, `secretKey`, `accountKey`), an unknown setting and an `endpoint` that carries user information or a query; send the credential as `accessKey_secret_ref`, `secretKey_secret_ref` or `accountKey_secret_ref`, the name of a secret in your tenant (#3549).
