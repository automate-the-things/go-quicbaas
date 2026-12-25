### Changed

- Upgrade note: every session ends once on upgrade. `/api/v1/iam/refresh` (and the hosted xkms `/api/v1/auth/refresh`) now redeem only refresh credentials a session login minted, recorded with the session origin. Refresh credentials stored before the upgrade carry no origin and are refused, so each signed-in user logs in once more after the upgrade; no compatibility path accepts them (#1665).
- `/api/v1/iam/refresh` no longer accepts an OAuth 2.0 refresh token issued at `/oauth2/token`: that route authenticates no client, so such a token is refused with 401 there. OAuth clients renew at `/oauth2/token` with `grant_type=refresh_token` (#1665).
- Session refresh spends the refresh credential with a compare-and-swap on the identity store, so a credential is redeemed once even under concurrent refreshes. A store without compare-and-swap cannot spend it, and every refresh is then refused (503 at `/api/v1/auth/refresh`, 401 at `/api/v1/iam/refresh`). The node's embedded qrdb key-value store provides it (#1665).

### Fixed

- A passkey login through the hosted xkms routes `/api/v1/webauthn/login/finish` and `/api/v1/webauthn/sdk/authentication/finish` is refused with 401 when the asserted credential's fido2 login factor was revoked, even if the credential is still readable (503 when the factor store cannot be read). The answer that carries the platform tokens is sent with `Cache-Control: no-store` (#1665).
