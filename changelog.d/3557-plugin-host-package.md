### Added

- **Plugin host package (go-quicbaas#3557).** `quicbaasd` and the node agent
  link the sandboxed-plugin host when built with
  `GO_BUILD_TAGS=quicbaas_plugin_host`. It is off by default;
  `plugin_host.enabled` (`QUICBAAS_PLUGIN_HOST_ENABLED`, or `--plugin-host` on
  `quicbaas fleet serve`) turns it on, and a build without the tag refuses to
  start with it on. The host opens no plugin channel yet.
