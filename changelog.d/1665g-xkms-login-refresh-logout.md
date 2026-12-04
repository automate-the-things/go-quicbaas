### Fixed

- A client that logged in through the hosted xkms PIV or passkey routes renews its platform tokens at `/api/v1/auth/refresh` and logs out at `/api/v1/auth/logout`, as before the exchange; `/api/v1/iam/refresh` and `/api/v1/iam/logout` also accept them. A refresh token or bearer the xkms module issued is still renewed and logged out by the module (#1665).
