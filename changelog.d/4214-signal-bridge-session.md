### Fixed

- **The Signal bridge delivers a new session from its first event (go-quicbaas#4214).**
  The delivery position was kept per conversation, so the first events of the
  next attached session were skipped. It is now kept for each session, so
  attaching an earlier session again repeats none of its events.
