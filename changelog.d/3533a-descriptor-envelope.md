### Added

- `sdk/go/descriptor`: the native descriptor's envelope and kind registry. A
  JSON or YAML document of `apiVersion: quicbaas/v1` is parsed against the
  kinds registered. An unknown field, a wrong type and a field given twice are
  refused with the JSON path of the field, and an unregistered kind with an
  error that names it. No transport serves descriptors yet. (#3533)
