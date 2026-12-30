### Fixed

- **Publishing a delta accepts a nested value that changes its type
  (go-quicbaas#4199).** When a nested value changes from an object to a
  string, number, boolean or array, or back, the delta has one `set` change
  with the whole new value.
