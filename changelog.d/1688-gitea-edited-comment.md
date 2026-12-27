### Fixed

- **An edited comment no longer makes a Gitea issue thread unreadable
  (go-quicbaas#1688).** Gitea filters its `since` cursor on the time a comment
  was last changed, so an older comment that was edited comes back in a later
  page; the forge adapter took that for a server that ignores the cursor and
  refused the whole thread. It now compares the last change with the cursor,
  and still refuses a thread whose end it cannot see.
