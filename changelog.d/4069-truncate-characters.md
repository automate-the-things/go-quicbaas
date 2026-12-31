### Fixed

- **IAM tables cut a long value between characters (go-quicbaas#4069).**
  The IAM tables of the command line cut a long name between characters, so a
  name with non-ASCII characters no longer ends in a broken one.
