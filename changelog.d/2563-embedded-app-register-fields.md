### Fixed

- Registering an application over the embedded transport now stores the requested `ResourcePrefix` instead of dropping it, and the returned application carries the newly issued plaintext `ClientSecret` (once, on registration only; Get, List and Update never return it) (#2563).
