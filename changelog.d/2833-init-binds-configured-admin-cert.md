### Fixed

- `quicbaasd init` binds the administrator certificate named by `auth.bootstrap_admin_piv_cert_path` instead of issuing an administrator of its own (#2833)
- `quicbaasd init` refuses `--admin-factor` beside a configured `auth.bootstrap_admin_piv_cert_path`, before it writes to the data directory, instead of dropping the flag in silence (#2833)
