### Changed

- **The extra review rounds of a task live on its delivery record (go-quicbaas#2694).**
  `allow_another_round` raises `review_round_bonus` on the SDLC delivery, which
  the delivery read over REST and MCP returns; it is no longer a field of the
  engine's task. `AgentService.BumpTaskReviewRoundBudget`,
  `TaskStore.BumpReviewRoundBudget`, `Task.ReviewRoundBonus` and
  `orchestration.MaxReviewRoundBonus` are removed, and the
  `task_review_round_extended` event with them. Rounds granted before this
  version are not carried over: grant them again.

### Fixed

- **A review round that cannot be granted is refused before anything is posted
  (go-quicbaas#2694).** A task already at the maximum, or one that has no
  delivery yet, answered `allow_another_round` with an error after the ruling
  was on the issue.
