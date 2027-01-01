### Fixed

- In standalone and embedded modes a guarded write of several keys commits as
  one go-qrdb batch. A write that failed part-way used to leave the earlier
  keys stored. The service, grants and route stores now also share one arbiter
  per store, so two of them cannot both win the same contested key. (#3533)
