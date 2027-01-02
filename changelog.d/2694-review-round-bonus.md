### Changed

- **The extra review rounds of a task live on its delivery record (go-quicbaas#2694).**
  `allow_another_round` raises `review_round_bonus` on the SDLC delivery, which
  the delivery read returns on every transport, in the Go SDK
  (`sdlc.Delivery.ReviewRoundBonus`) and in the CLI's JSON and YAML output; it is no longer a field of the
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
- **One readmission costs a task one extra review round (go-quicbaas#2694).**
  `allow_another_round` reserves the round before it posts the ruling and gives
  it back when the call does not readmit the task. Two calls for a task's last
  round no longer both announce it, and a failed hand-back or a task that was
  closed meanwhile no longer uses a round up.
