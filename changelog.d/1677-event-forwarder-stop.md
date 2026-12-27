### Fixed

- A fleet agent that is stopped now sends its queued session events to the
  server before it exits, for at most 5 seconds. Before, the events still in
  the queue were lost (#1677).
