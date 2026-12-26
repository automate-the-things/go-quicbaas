### Changed

- Under the `ai-native` profile, an epic's branch is now sent back to the
  worker until its first commit carries the plan, `docs/plans/<epic>.md`
  (#2368). A branch is an epic's when the issue its name carries is labelled
  `epic`. It reaches no reviewer before that, and each refusal counts a round.
  A project on the standard profile is not affected. The epic pull request
  body now links the plan.
