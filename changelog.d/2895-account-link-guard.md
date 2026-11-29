### Fixed

- Federated account linking now requires the provider's allowed email domain list to contain the verified email's domain, and never links an administrative account or an account with a second factor (TOTP or WebAuthn); both the explicit link and the link by email at login enforce this (#2895).
