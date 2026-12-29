### Added

- The OpenTofu node module renders cloud-init user data that installs a container engine and starts the released image with the systemd unit `deployments/node/quicbaasd.service`, which names no seal variable and holds no private key; the user data is null when `tls_private_key_pem` is set, so no host starts with a certificate and no key (#3522)
