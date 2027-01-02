### Security

- The authorization endpoint ignores only the port of a loopback redirect URI
  (#4324). A client that registered `http://127.0.0.1/cb` or `http://[::1]/cb`
  may still send any port. The other parts are now compared as text: a request
  that differs in escaping, in the case of the scheme, or by an empty fragment
  is refused with `invalid_request`. Before, such a request could match. An
  empty port (`http://127.0.0.1:/cb`) is refused too, unless the client
  registered exactly that URI.
