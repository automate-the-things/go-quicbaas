### Changed

- **Breaking:** a tenant's data-encryption keyring (`quicbaas dek tenant` and
  its REST, gRPC, QUIC and MCP forms) wraps its keys with a key file in the
  directory `storage.dek_key_dir`. It is empty by default, and then every
  keyring verb that needs a key is refused. At the upgrade an operator creates
  the directory, sets `storage.dek_key_dir` in the configuration file of every
  node, adds one file for each tenant that uses the keyring, and restarts the
  daemon. The file is named by the tenant ID, holds exactly 32 random bytes and
  is the same on every node. A tenant created later has no file until an
  operator adds one; that needs no restart. Keep a copy of each file: data
  sealed under a keyring cannot be opened without it. (#2833)
