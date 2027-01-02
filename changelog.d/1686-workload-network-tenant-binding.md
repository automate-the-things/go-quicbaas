### Security

- A workload-network policy decides only for units and identities of its own
  tenant, and matches the peer identities the platform issues
  (`spiffe://<trust domain>/tenant/<tenant>/svc/<name>.<namespace>`) (#1686).
- A workload-network spec with a null field, an empty ports list, an
  `endPort` of 0 or a repeated member name is refused, and a stored document
  that has one is denied until it is replaced (#1686).
- The MCP policy tools read numbers exactly as sent (#1686).
