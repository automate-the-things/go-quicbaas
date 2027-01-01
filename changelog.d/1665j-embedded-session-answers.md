### Fixed

- **In the Go SDK, a session that cannot be told apart from another login has one error code on every transport.** Ending such a session, or keeping it, is a conflict over REST, HTTP/3, gRPC, the Unix socket and the embedded transport; ending all sessions works (#1665).
- **The embedded `Auth` reads list logins that have no session record.** `GetSession` and `ListSessions` show every login with a live token beside the session records, as the `IAM.Session` reads do. Without an OIDC provider both are refused (#1665).
- **`quicbaas iam session` takes its default account from the claim `uid` of the token.** Without `--user`, `list` and `revoke-all` send the account number the server expects (#1665).
- **An embedded caller that is named by its identity alone can sign out.** Signing out takes the caller from the identity or the subject of the context and refuses two that name different callers (#1665).
- **The embedded session calls answer a failing store with a fixed text.** The text names no store operation, no session or token ID and no backend message. `errors.Is` and `errors.As` still find the cause, and a canceled request and a passed deadline keep their codes (#1665).
