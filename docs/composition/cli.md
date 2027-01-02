# Composition — CLI

> **Status: NORMATIVE** · Last verified: 2026-12-23

There is no command for composition. The server joins its parts once, at start,
from the config file. To change a backend, change the config and restart.

| Setting | What it decides |
|---|---|
| `quicbaasd --fips` (`security.fips_mode`) | FIPS mode |
| `quicbaasd --data-dir` (`storage.data_dir`) | Where data is stored, `./data` by default |
| `crypto:` block | Which backend holds the keys of each part, see [engineering.md](engineering.md#crypto-backend-selection-crypto) |
| `kms:` block | Settings of each key backend, see [KMS](../kms/engineering.md) |
| `seal:` block | How the barrier's root key is protected, see [Barrier](../barrier/engineering.md) |

`quicbaas --transport embedded` starts a server inside the CLI process. See
[user.md](user.md#try-commands-without-a-server).

The server's own flags are in
[Multi-protocol API — CLI](../multiprotocol-api/cli.md).
