### Added

- **The fleet node's configuration names a static set of units
  (go-quicbaas#3529).** `static_units.path`, `static_units.id` and
  `static_units.trust` name the signed package of units a node starts before
  it can reach the store, and the public key, or hybrid pair of keys, its
  publisher signs with. The settings are checked at start-up. This build does
  not start the units yet: `fleet serve` refuses a configured set.
