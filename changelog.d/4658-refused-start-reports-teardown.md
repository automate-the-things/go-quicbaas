### Fixed

- A start refused because the store records a profile the server was not composed with returns that refusal itself when the teardown succeeds, so a caller can switch on its type; a failed teardown is still reported next to it (#4658)
- Closing the service facade returns the error of a job scheduler that did not stop in time, instead of only logging it; the other components are still closed (#4658)
