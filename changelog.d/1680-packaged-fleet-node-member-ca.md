### Fixed

- The packaged fleet node systemd unit and container image pass `--member-ca`, without which `quicbaas fleet serve` refused to start. The unit reads `QUICBAAS_MEMBER_CA` (default `/var/lib/quicbaas-agent/member-ca.crt`), the image reads `member-ca.crt` from `QUICBAAS_CREDENTIALS_DIR`, and a command line without `--config` that omits the flag is now refused before the daemon enrolls. (#1680)
