### Fixed

- **The reserved-route check reads mixed route segments (go-quicbaas#3555).**
  A built-in or host-module route whose pattern mixes text and a parameter in
  one segment, such as `/api/v1/e{rest}/x`, and can serve a path under
  `/api/v1/ext/` is now refused with `ReservedNameError`. Before, only a
  segment that was a parameter as a whole was seen. A pattern with percent
  escapes is read decoded as well, empty and dot segments are resolved, and
  a pattern with an unclosed `{` is refused.
