### Added

- **The plugin host package and its switch are in place (go-quicbaas#3557).**
  The new `pkg/pluginhost` package is compiled only with the build tag
  `quicbaas_plugin_host`. The new key `plugin_host.enabled` switches it on in
  the daemon (`QUICBAAS_PLUGIN_HOST_ENABLED`) and in the node agent's config
  file. It is false by default. A build without the tag refuses to start with
  the key set, and the error says how to build the plugin host in. A build with
  the tag starts, but it opens no plugin channel yet and logs a warning that
  says so. No shipped binary carries the tag.
