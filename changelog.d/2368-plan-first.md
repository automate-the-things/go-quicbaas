### Changed

- Under the `ai-native` profile, an epic's branch is now sent back to the
  worker until its first commit carries the plan, `docs/plans/<epic>.md`
  (#2368). A branch is an epic's when the issue its name carries is labelled
  `epic`. It reaches no reviewer before that, and each refusal counts a round.
  When that first commit is already pushed, the task escalates at once. The
  epic pull request body links the plan. A project on the standard profile is
  not affected by either.
- The guards of one validation pass judge one base and one branch head. A
  forge that does not answer an issue read is asked up to three times before
  the job fails, and a lint step that cannot prepare its tree says so on the
  job's record (#2368).
