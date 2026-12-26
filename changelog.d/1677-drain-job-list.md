### Fixed

- A shutdown whose drain times out now names exactly the jobs that still run:
  a finished job is no longer listed, and a cancelled job that has not
  returned is. A subscription to the events of a job that is already over is
  now closed at once instead of staying open until the client leaves. A job
  event published while a client's subscription closes no longer panics
  (#1677).
