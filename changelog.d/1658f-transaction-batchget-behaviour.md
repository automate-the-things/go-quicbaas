### Changed

- **Transaction value compares with Greater and Less now evaluate** (#1658).
  Before, they always failed, so the transaction always took its failure
  branch.
- **BatchGet fails the call on a read error or permission refusal** (#1658).
  It no longer reports the key as not found; only an absent key reads as
  `Found: false`.
