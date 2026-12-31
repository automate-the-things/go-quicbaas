### Fixed

- The tenant barrier integration harness now waits until its node has booted
  in full before the suite starts, sends the barrier passphrase as the
  base64-encoded bytes the node decodes, and a failed run of its make target
  prints the node's state and the last lines of its log before the node is
  removed (#4634).
