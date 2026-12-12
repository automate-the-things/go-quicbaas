### Added

- First-login pointers to the provider account setup step: `quicbaas auth login` names, on stderr, the tenant's provider accounts still awaiting their first credential and points at `quicbaas account setup`; the web UI shows a "Set up your provider accounts" banner on every page but Accounts, linking to the step, until each has its credential (#2470).
