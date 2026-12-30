### Fixed

- SDLC supersession never cancels a GitHub merge queue run. A workflow run whose event is `merge_group`, whose head branch starts with `gh-readonly-queue/`, or whose event GitHub does not name is refused before a cancel is sent, and is recorded as an orphaned run instead; cancelling it used to drop its pull request from the queue (#2982).
