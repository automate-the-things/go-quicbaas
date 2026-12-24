### Security

- A hardware login (PIV, passkey and the hosted XKMS login exchanges) issues no tokens to an account that cannot authenticate, such as a pending or disabled account. Instead the login answers `401`. Token issuance also refuses a login that names no authentication method (`amr`) and an `acr` other than the hardware-attested one, which is set only when the attestation proves hardware. The hosted PIV exchange records its tokens as software-attested (#1665).
