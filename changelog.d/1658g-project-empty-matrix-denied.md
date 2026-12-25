### Security

- A project with no agent roles now refuses every agent instead of admitting
  each one as lead; grant an agent a role with `agent_roles` at create time or
  with `GrantFleetNodeRole` (#1658).
