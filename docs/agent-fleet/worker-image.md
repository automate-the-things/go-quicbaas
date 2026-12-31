# Agent Fleet — The profile hooks of the worker image

> The commit and edit hooks the worker image carries. The image itself, its
> refresh and its gate are in
> [engineering.md](engineering.md#the-worker-image-refresh).

## The profile hooks

The image carries four hooks in `/etc/quicbaas/hooks`, owned by root and
read-only. The runner names that directory to git (`core.hooksPath`, in the
worker's environment) only for a task of an `ai-native` project, and `git
commit` then runs them. The image's own git configuration does not name it.
Their sources are in `deployments/agents/software-factory-worker/hooks/`.

| hook | refuses | runs when it is handed |
|---|---|---|
| `protected-paths` | a change to a path the project protects | `QUICBAAS_HOOK_PROTECTED_PATHS` |
| `credentials` | a change in which gitleaks finds a credential, under the image's own config | `QUICBAAS_HOOK_PROTECTED_PATHS` |
| `format-lint` | a change the format commands would alter, or that a format or lint command fails on | `QUICBAAS_HOOK_FORMAT`, `QUICBAAS_HOOK_LINT` |
| `tests-locked` | a bug fix that edits, deletes or renames a test the base branch holds | `QUICBAAS_HOOK_BUG_FIX`, `QUICBAAS_HOOK_TEST_PATHS` and `QUICBAAS_HOOK_BASE_BRANCH` |

A refusal prints `<hook>: refused: <reason>`. **A hook with no setting does
nothing.** The runner hands the settings only to a task of an `ai-native`
project. Any other project's worker commits as before, with its repository's own
hooks and its own `core.hooksPath`.

**The daemon's check is the proof, not a hook.** The worker's uid cannot write
the hooks, but a worker has `sudo` in its own container and can commit with
`--no-verify`. The hooks tell a worker early what the daemon would refuse. The
daemon still judges the pushed diff, the locked tests, format and lint itself
([architecture](../sdlc/architecture.md)).

Things to know when a project turns the settings on:

- The hooks judge every repository the worker commits in. A test that commits
  in a temporary repository is judged too, unless it passes `git -c
  core.hooksPath=...` or clears `QUICBAAS_HOOK_*`. The commands `format-lint`
  runs have those variables cleared.
- Only `git commit` is judged. A merge without conflicts, a cherry-pick, a
  rebase and `git am` make their commits without `pre-commit`, and the daemon's
  guard judges those. A merge that stopped on a conflict is ended by `git
  commit`: it is judged against the branch it is made on, so one that brings in
  the base's change to a protected path is refused.
- The repository's own hooks still run, with their arguments and input: from
  `.git/hooks`, or from the `core.hooksPath` the repository sets, as husky and
  lefthook do. Its `pre-commit` runs last, after the profile hooks pass.
  `push-to-checkout` and `proc-receive` do not run: git acts differently as soon
  as it finds one.
- `format-lint` runs its commands in a worktree in the scratch directory
  (`TMPDIR`). What is beside the checkout is linked beside the worktree, so
  `../name` leads to the same place. One command may run for 10 minutes; one
  that takes longer refuses the commit.
- An `ai-native` worker on an image without this directory runs no hook at all,
  its repository's own included.

**The daemon's own commit runs with every hook off**, the repository's own
included, under every profile. A refusal there would end the attempt and give
the worker no feedback.

**Edit hooks.** Claude Code also runs `protected-paths` and `tests-locked`
before each edit, from its managed settings
(`/etc/claude-code/managed-settings.json`). They watch the edit tools (`Edit`,
`MultiEdit`, `Write` and `NotebookEdit`). A file the Bash tool writes is not
judged until the commit hook runs. Codex, the Gemini CLI and OpenCode
have no edit hook in this image: none was confirmed for the pinned versions as
something a root-owned system file can set. The commit hook covers them.

**The label.** `io.quicbaas.worker.hooks` names the hooks an image carries. A
refresh builds a candidate again when the label does not name all four, and
does not promote one without it. The image's
[probes](engineering.md#the-gates-probes) make each hook refuse a planted
fault and accept the same commit without it, and show that the worker's uid
cannot change the hooks. Nothing reads the label when a task starts.
