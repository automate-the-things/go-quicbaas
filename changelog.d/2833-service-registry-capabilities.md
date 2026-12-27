### Fixed

- The service registry no longer refuses every user without `admin:capabilities`. The node asks for its own capabilities as itself; each lease, read and watch call is still decided for the user who makes it (#2833).
