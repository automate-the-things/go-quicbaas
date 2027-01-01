### Changed

- **The catalog-versioned-update row of the SPEC is shipped (go-quicbaas#3157).**
  An update of an object-storage catalog entry commits only if the stored
  entry is still the one the update read. On a conflict it runs again on the
  new entry, and it ends in an error after a bounded number of attempts.
