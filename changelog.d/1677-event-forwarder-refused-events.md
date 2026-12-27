### Fixed

- **A refused session event no longer stops a session's event log
  (go-quicbaas#4198).** A fleet node now sends an event again when the control
  plane refuses it or the connection breaks before the answer. An event refused
  six times is given up with a warning in the node's log, and the events after
  it are still stored. Events dropped from a full queue no longer leave a hole
  in the numbers.
