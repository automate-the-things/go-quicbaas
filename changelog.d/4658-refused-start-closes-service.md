### Fixed

- A start refused because the store records a profile the server was not composed with now closes the service it had already built, instead of leaving its job scheduler polling the store until the process ends (#4658)
