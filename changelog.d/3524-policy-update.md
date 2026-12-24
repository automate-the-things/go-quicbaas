### Fixed

- A policy read on the embedded transport now returns the whole stored policy in `SpecYAML`, each rule's `when` and `unless` conditions included, so a conditional policy no longer reads back as an unconditional one (#3524)
- `quicbaas iam policy update` now checks `--output` before it calls the server, so a bad output format can no longer fail a command that has already changed the policy (#3524)
- An SDK-format policy update on REST and MCP now keeps the description, labels, priority and created time it does not send, instead of resetting them (#3524)
- A gRPC policy update whose `spec_yaml` parses and names the policy now repairs a policy flagged with a load error (#3524)
- A policy or rule priority outside the int32 range is now refused with an invalid-input error before the SDK's gRPC transport makes the call, instead of reaching the server as a different number (#3524)
- A policy update can now clear the description, the priority or the labels: a present empty or zero value replaces the stored one, and an omitted value stays as stored (#3524)
- A policy create or update on the embedded transport now refuses a rule description, a negated action or resource matcher, and a resource matcher's type or attributes, naming the field, instead of dropping them; a dropped negation had turned "every action except X" into "X" (#3524)
