### Changed

- A tenant create that sets a description, metadata or a status is now refused on every transport with the invalid-input error a tenant update gives, naming the field; before, the field was dropped and the create reported success (#3524)
