### Changed

- Creating or updating a storage backend refuses a plaintext credential (`accessKey`, `secretKey`, `accountKey`), an unknown setting and an `endpoint` that carries user information or a query; send the credential as `accessKey_secret_ref`, `secretKey_secret_ref` or `accountKey_secret_ref`, the name of a secret in your tenant (#3549).
- Creating a storage backend that names a secret, and updating the settings of one that does, needs the `secrets:read` permission and is refused with 403 without it. An empty `_secret_ref` on update removes the reference, and a backend with several plaintext credentials must have all of them replaced in the same update (#3549).
- A storage backend keeps its open store when an update cannot open the new one, and can be disabled or moved to another tier when its secret cannot be read (#3549).
