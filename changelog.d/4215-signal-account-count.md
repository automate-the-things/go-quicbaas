### Fixed

- **An account of the Signal service counts once against `maxAccounts`
  (go-quicbaas#4215).** The count included the Phone Number Identity index
  entry that go-signal writes for every account, so a tenant reached its
  account limit at half its value. Only the accounts themselves count now, and
  a limit of N admits N accounts.
