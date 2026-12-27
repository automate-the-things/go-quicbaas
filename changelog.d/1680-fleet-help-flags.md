### Fixed

- The help of `quicbaas fleet serve --allowed-mount-root` says what the mount
  policy admits without the flag: the requesting tenant's own workspaces under
  the projects root and the signing sockets the agent relays (#1680).
