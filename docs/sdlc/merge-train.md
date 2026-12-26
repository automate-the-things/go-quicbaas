# Epic pull requests and the open-PR cap (the merge train is retired)

> **Status: REFERENCE** · Last verified: 2026-12-13
> Supplement to the [SDLC feature folder](architecture.md): how verified work
> reaches a pull request. The page keeps its old name so links to it hold.

QuicBaaS's own merge train is retired (SF-TR-01, plan #2362). A train branch
used to stack approved changes, run CI on the stack once, and land the stack
through one merge. That role now goes to the **epic pull request**: every
verified lane of an epic pushes its slice to the epic's one branch, and that
branch has one pull request. No `train/` or `queue/` branch, train probe, train
pull request, train ledger or train backstop exists, and an approved head is
completed on its own pull request.

The binding's `merge_train` setting is removed with the train, from the
binding, the protobuf message (field 17 and its name are reserved), the gRPC,
REST and MCP surfaces, the Go and TypeScript SDKs and the CLI view, along with
the `train_ejected` label key. A stored binding or a client that still carries
`merge_train` is read without error, and the field is dropped on the next
write.

## The epic pull request

An epic lands from `issue/<n>-<slug>` (`EpicBranch`, pkg/sdlc/epic_pr.go): the
name a GitHub-flow issue branch gets, never a train branch. `EpicPR`
(pkg/sdlc/epic_pr_open.go) opens the one pull request for that branch from the
spec `EpicPullRequestSpec` builds:

- **Head and base.** The head is the epic branch. The spec is refused unless a
  base is named and a backup ref holds the head.
- **Body** (`RenderEpicPRBody`, SF-TR-05). It has four sections. The first
  holds the Closes lines for the epic and its members, sorted and
  deduplicated. The second links the epic's plan, `docs/plans/<n>.md`, at the
  head commit. The third lists the docs files changed: paths under `docs/`
  or ending `.md`, sorted and deduplicated. The fourth numbers the open
  questions. An empty section reads `None.`, and the same input always
  renders the same bytes.
- **Draft** (`EpicPRIsDraft`). The pull request stays draft until it is
  labelled `task:ready`.
- **Labels** (`EpicPRLabels`). The pull request inherits `code-review` when
  the epic or any member carries it.

A second `EpicPR` call for the same epic rewrites the body of the open pull
request and opens nothing. It never changes that pull request's head, base,
draft flag or labels. On Gitea and GitLab, which mark a draft by a title
prefix and whose edit APIs take no precondition on the title, the refresh
never writes the title: a title write could undo a draft change someone made
after the pull request was read (marking it ready, or draft), and Gitea's
prefixes are the server's `PULL_REQUEST_WORK_IN_PROGRESS_PREFIXES`, so even a
kept marker may not be the one in force. There only the body is brought up to
date; on GitHub, which has a draft field, the title is too. An edit that
changes only the body sends no title. It refuses, without a write, an open pull request from
the epic branch into another base and more than one open pull request from the
epic branch.

A **member pull request** found beside its epic pull request is folded into
the epic in one pass (`FoldMemberPR`, pkg/sdlc/epic_fold.go):

1. The member is read from the forge. One that is already closed or merged is
   left alone, so a second pass does nothing.
2. Its branch is merged into the epic branch by `branchMerger` (see
   [Building](#building)): signed and no-fast-forward, at the head the forge
   reported. The member is never cherry-picked or rebased, so its commits keep
   their signatures and history (plan #2362 Q3 (b)).
3. The epic branch is pushed with a plain push.
4. A comment on the member pull request points to the epic pull request, and
   the member pull request is closed.

A merge that is refused (a moved head, an unsigned commit, an attribution
trailer, a conflict) pushes, comments on and closes nothing. A conflict sets
`NeedsFixLane`, and the per-tick pass wakes a fix lane on the epic branch
(SF-TR-04). The fold refuses without a write a member from a fork or from the
epic branch itself, an epic pull request that is not open, and a merger that
is not checked out on the epic branch.

`FoldEpicMembers` (pkg/sdlc/epic_fold.go) is the fold's one pass. It lists the
repository's open pull requests and takes as members those in the same
repository, not the epic's own and not from a fork, whose head is
`issue/<n>` or `issue/<n>-<slug>` of a member issue or whose body closes a
member issue. It folds them in pull request number order through
`FoldMemberPR`. A member whose merge is refused keeps its result and the pass
goes on to the next; a forge or merger error stops the pass and returns the
results so far.

## The open-PR cap

A repository allows at most its own cap of non-draft open pull requests
(SF-TR-01, pkg/sdlc/pr_cap.go):

- `CountOpenNonDraftPRs` counts the open, non-draft, unmerged pull requests.
  Drafts never count.
- `HoldDraftAtOpenPRCap` answers whether a pull request about to be opened or
  marked ready must stay draft. The pull request is not counted against
  itself. While the count is at the cap, verified work waits in its branch.
- The cap is the binding's `open_pr_cap` setting (`ProjectBinding.OpenPRCap`,
  read as `OpenPRCapPolicy()`), and it has no built-in default. A bind without
  a positive `open_pr_cap` is refused on `open_pr_cap`, on every transport. A
  binding stored before the field existed decodes with a cap of zero and is
  refused on its next write, so its owner sets the cap then. If a cap of zero
  or less ever reaches the check, the answer is to hold: the gate fails
  closed.

```json
"open_pr_cap": 3
```

| SF ID | Test |
|---|---|
| SF-TR-01 | pkg/sdlc/pr_cap_test.go (the count, drafts never count, the binding's cap, the stored key); pkg/sdlc/binding_test.go (a missing, zero or negative cap is refused); each transport's rebind test keeps the cap |

The lane launch gate (#2360) calls this check and has no cap of its own.

## Building

When one branch has to be merged into another (folding a member branch into
the epic branch, say), the merge is signed and no-fast-forward, and it is
never a rewrite. `branchMerger` (pkg/sdlc/branch_merge.go) is the train
builder's merge, moved:

1. Fetch the source branch, and refuse it if its head is not the head that was
   approved (`head_moved`).
2. Verify every commit the source brings: it must be signed by a key the
   project trusts for it (`unsigned`), and no commit may carry an AI
   attribution trailer (`attribution`).
3. Merge signed with `--no-ff`. A conflict aborts the merge and refuses the
   source (`conflict`). A fix lane resolves it (SF-TR-04).
4. Push the target with a plain push, never a force-push. A push the
   admission guard refuses pushes nothing.

## Landing

The epic pull request lands through the forge. #2364 arms auto-merge and the
merge queue on it, and the factory never merges it itself (SF-TR-02, SF-TR-06). The
target's branch protection (required checks, approvals, signing) is enforced
on the commit that lands.

## Restart

Nothing on this path keeps a ledger. Each step reads its state from the forge
and git each time it runs, so a step interrupted half way runs again to the
same end:

- `EpicPR` finds the open pull request for the epic branch and rewrites its
  body. It opens no second one.
- A behind or conflicting branch takes main by a merge, never a rebase
  (`PlanBranchUpdate`, SF-TR-07). It is a `StepBackMerge` step that merges
  main into the pull request's head branch, so the branch keeps its reviewed
  commits. The factory updates only branches in its own repository.
  `UpdateBehindBranch` (pkg/sdlc/branch_update.go) executes that step: main at
  the head it read is merged through `branchMerger`, signed and `--no-ff`, and
  the branch is pushed with a plain push. An up to date branch is not written.
  A refused merge pushes nothing, and a conflict sets `NeedsFixLane` so a fix
  lane resolves it (SF-TR-04).
- `FoldMemberPR` reads the member again. A fold whose push landed but whose
  close failed merges nothing new on the next pass (the member is already in
  the epic branch), then comments and closes. When only the close failed, the
  member gets a second pointer comment.

## Testing

| Requirement | Test |
|---|---|
| SF-TR-01 | `pkg/sdlc/epic_pr_test.go` and `epic_pr_open_test.go`: one pull request per epic branch; the branch is never a train branch. `pkg/sdlc/profile_test.go`: a binding stored with the retired `merge_train` setting decodes, validates and drops it. `pkg/api/grpc/server_sdlc_policies_test.go`: field 17 is reserved. |
| SF-TR-01 (the open-PR cap) | `pkg/sdlc/pr_cap_test.go`: at, below and above the cap; drafts never count; a cap of zero or less holds. |
| SF-TR-03 | `pkg/sdlc/branch_merge_test.go`: signed `--no-ff` merges; a moved head, an unsigned commit, an attribution trailer and a conflict each refuse; the push is a plain push of the target and never names a train branch. |
| SF-TR-03, SF-TR-04 | `pkg/sdlc/epic_fold_test.go`: a member is merged at its head, signed and `--no-ff`, pushed plainly, commented on with a pointer and closed in one call; a second call and an already-merged member are no-ops; a refused merge writes nothing, and only a conflict asks for a fix lane. |
| SF-TR-05 | `pkg/sdlc/epic_pr_test.go`: the golden body; draft until labelled. |
| SF-TR-03, SF-TR-04 | `pkg/sdlc/epic_fold_pass_test.go`: every member beside the epic pull request is folded in one pass, and a second pass is a no-op; a conflicting member closes nothing and the pass goes on; the refusals. |
| SF-TR-07 | `pkg/sdlc/branch_update_test.go`: a behind branch takes main by a merge, never a rebase; an up to date branch is untouched; a conflict pushes nothing and asks for a fix lane; the refusals. |
| SF-TR-01, SF-TR-07 | `pkg/sdlc/epic_branch_integration_test.go` (real git, `make integration-test-merge-result`): two lanes land on the one epic branch by plain pushes, a behind branch takes main by a merge commit, no earlier tip is rewritten, and no `train/` or `queue/` branch exists. A member pull request is folded by a merge commit whose parents are the epic tip and the member tip, and closed; a conflicting member leaves the epic branch where it was. |
