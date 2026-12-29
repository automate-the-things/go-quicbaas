### Added

- The OpenTofu `node` module renders a member of a cluster: the node's number, the one member list, whether it joins, the members' identities and the paths of its Raft certificate, key and CA become `server.mode: cluster` and the `raft` block, and every member gets the same list (#3522).
