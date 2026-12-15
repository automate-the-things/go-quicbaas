### Security

- SDLC forge adapters refuse a webhook secret shorter than 14 bytes (112 bits, the FIPS 140-3 HMAC key floor, `sdlc.MinWebhookSecretBytes`) in every mode, not only under `GODEBUG=fips140=only`. Configuring such a webhook returns an `InvalidInputError` on `secret`, and the Gitea and GitHub `VerifyWebhook` refuse such a key with a `WebhookUnverifiedError` instead of panicking in FIPS mode. The webhook test fixtures sign with keys at or above the floor, so `pkg/sdlc` passes under `fips140=only` (#527).
