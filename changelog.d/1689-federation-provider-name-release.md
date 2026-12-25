### Fixed

- The name of a federation provider can be registered again after a delete or rename that could not release it. A rename that cannot release the old name now returns an error, although the new name is already in effect (#1689).
