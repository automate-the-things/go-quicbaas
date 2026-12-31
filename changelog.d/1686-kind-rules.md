### Added

- A policy kind can state who writes it. The policy document verbs refuse to write a kind that one component owns and, outside the system tenant, a kind that only the system tenant holds. Both refusals are answered as forbidden on every transport, and documents of such a kind are read as any other. No existing kind has such a rule (#1686).
