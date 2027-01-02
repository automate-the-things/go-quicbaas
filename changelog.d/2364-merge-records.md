### Added

- The software factory's store keeps a record of each merge it armed: the pull request, the head it was armed on, its branch and whether the arming still stands. The record is written under a version guard in the tenant's own store. Undoing an arming keeps the record, so the steps after the merge can still read it, and never undoes an arming made on a newer head. No pass writes the records yet (#2364).
