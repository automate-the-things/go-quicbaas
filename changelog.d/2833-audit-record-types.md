### Fixed

- Audit records that go-qrdb writes itself carry an event type and a category when they are read, so a query by type or category finds them. Records about a role are role management, about a user, a login factor or a certificate user management, about a tenant a tenant event; every other one is a permission decision (#2833).
