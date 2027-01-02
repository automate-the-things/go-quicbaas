### Fixed

- A watch that is slow to send no longer loses a change and reports a later
  one in its place while another watch matches the same key. Every watch is
  now given an event of its own (#3438)
