### Fixed

- A caller that authenticates with a client certificate is recognised as the
  user account the certificate names, and a certificate that names no account
  is refused as unauthenticated. (#2833)
- The first administrator can log in on a new server, when no other user is
  signed in. (#2833)
- A sealed node reports the state of its barrier and can be initialised.
  (#2833)
