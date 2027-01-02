### Changed

- The merge gate no longer waits for a review nobody requests. On a pull request without the `code-review` label, the required review context is not missing when it has no run on the head: the gate names it, so the merge pass can publish it green as "no review required" before it arms. A pending, red or skipped run of that context still refuses, as does any other red, pending or missing required check. On a `code-review` pull request the gate lists each standing REQUEST_CHANGES and each errored review on the head, and an approval by the author counts for nothing (#2364).
