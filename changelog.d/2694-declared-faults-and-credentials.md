### Changed

- **The SDLC declares its forge fault and its forge token to the engine (go-quicbaas#2694).**
  `workspace.json` names the credential files a container holds in
  `credential_files` (`name`, `path`, `https`), which replaces
  `forge_token_file`; the forge token's path does not change. A container
  image that reads `forge_token_file` itself must read the entry called
  `forge-token`. In Go, `orchestration.RegisterFaultClass` declares a fault
  class; `FaultForgeUnreachable` and `WorkspaceForgeCredentialFile` move to
  `pkg/sdlc`, `sdlc.ErrForgeUnanswered` takes the place of
  `orchestration.ErrForgeUnreachable`, and `NewWorkspaceSpecFiles` takes the
  declared files. An `orchestration.ForgeCredentialSource` is asked for a
  credential by the name of its file (`ForgeCredentialRequest.Name`) and says
  which names it answers (`Serves`): a resume whose credential file the
  configured source does not answer is refused before anything is launched. The `forge_unreachable` class on tasks and jobs does not
  change. A session spawned with a forge token before the upgrade cannot be
  resumed after its node restarted; start a new one.
  `RegisterFaultClass` refuses the names of the engine's own job failure classes
  as it does those of its fault classes.
