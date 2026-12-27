# Agent Fleet — The profile hooks of the worker image

> The commit and edit hooks the worker image carries. The image itself, its
> refresh and its gate are in
> [engineering.md](engineering.md#the-worker-image-refresh).

## The profile hooks

The image carries four hooks in `/etc/quicbaas/hooks`, owned by root and
read-only. Git's system `core.hooksPath` names that directory, so they run
before every commit. Their sources are in
`deployments/agents/software-factory-worker/hooks/`.

| hook | refuses | runs when it is handed |
|---|---|---|
| `protected-paths` | a change to a path the project protects | `QUICBAAS_HOOK_PROTECTED_PATHS` |
| `credentials` | a change in which gitleaks finds a credential, under the image's own config | `QUICBAAS_HOOK_PROTECTED_PATHS` |
| `format-lint` | a change the format commands would alter, or that a format or lint command fails on | `QUICBAAS_HOOK_FORMAT`, `QUICBAAS_HOOK_LINT` |
| `tests-locked` | a bug fix that edits, deletes or renames a test the base branch holds | `QUICBAAS_HOOK_BUG_FIX`, `QUICBAAS_HOOK_TEST_PATHS` and `QUICBAAS_HOOK_BASE_BRANCH` |

A refusal prints `<hook>: refused: <reason>`. **A hook with no setting does
nothing.** The runner hands the settings only to a task of an `ai-native`
project, so any other project's worker commits as before.

**The daemon's check is the proof, not a hook.** The worker's uid cannot write
the hooks, but a worker has `sudo` in its own container and can commit with
`--no-verify`. The hooks tell a worker early what the daemon would refuse. The
daemon still judges the pushed diff, the locked tests, format and lint itself
([architecture](../sdlc/architecture.md)).

Things to know when a project turns the settings on:

- The hooks judge every repository the worker commits in. A test that commits
  in a temporary repository is judged too, unless it sets its own
  `core.hooksPath` or clears `QUICBAAS_HOOK_*`. The commands `format-lint` runs
  have those variables cleared.
- A merge commit is judged against the branch it is made on, so one that brings
  in the base's change to a protected path is refused.
- The repository's own `pre-commit` still runs, last. Its other hook types do
  not, because the system directory hides them.

**Edit hooks.** Claude Code also runs `protected-paths` and `tests-locked`
before each edit, from its managed settings
(`/etc/claude-code/managed-settings.json`). Codex, the Gemini CLI and OpenCode
have no edit hook in this image: none was confirmed for the pinned versions as
something a root-owned system file can set. The commit hook covers them.

**The label.** `io.quicbaas.worker.hooks` names the hooks an image carries. A
refresh builds a candidate again when the label does not name all four, and
does not promote one without it. The image's
[probes](engineering.md#the-gates-probes) make each hook refuse a planted
fault and accept the same commit without it, and show that the worker's uid
cannot change the hooks. Nothing reads the label when a task starts.
