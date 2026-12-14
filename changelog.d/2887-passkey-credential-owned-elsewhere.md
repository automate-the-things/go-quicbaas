### Fixed

- IAM: a passkey registration whose credential ID is already enrolled on another account is refused, and the credential it wrote is rolled back. Re-registering the same credential on the same account still succeeds, and a registration whose ownership check cannot complete is refused (go-quicbaas#2887).
