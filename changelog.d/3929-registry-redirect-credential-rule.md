### Fixed

- The Go SDK's REST transport refuses a registry (`/v2`) request that carries a
  credential and is redirected to plain HTTP, another host or another port with
  `transport.ErrInsecureRedirect`, as every other REST call does. Before, the
  redirect was not followed either, but its response came back without that
  error. A request without a credential behaves as before (#3929).
