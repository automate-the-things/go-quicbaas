### Changed

- The storage interfaces of the identity package offer no way to read an
  authorization code or a login state without consuming it: `TakeAuthCode`
  and `TakeState` are the only reads. A custom store no longer implements
  `GetAuthCode`, `DeleteAuthCode`, `GetState` and `DeleteState` (#1665).
