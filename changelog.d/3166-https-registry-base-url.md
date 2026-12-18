### Security

- Both registry clients refuse an `http` base URL. The npm registry client
  the worker-image refresh reads the agent CLI versions through accepts only
  an absolute `https` URL, and refuses any other scheme with an
  invalid-configuration error naming `sdlc.worker_image.npm_registry_url`. The
  provenance registry client, which sends the registry credentials with every
  request, accepts only an absolute `https` base URL and refuses any other
  scheme with an error wrapping `provenance.ErrInvalidConfig`. No configuration
  value allows plaintext (#3166).
- Both registry clients refuse a redirect to a URL that is not `https` before
  the redirected request is sent, checking the URL again after the caller's
  own redirect check; the caller's HTTP client is not modified, and no refusal
  names the redirect target or the configured registry URL (#3166).
- Configuration validation refuses an `sdlc.worker_image.npm_registry_url`
  that is not an absolute `https` URL, so the setting is refused at load
  rather than at the first refresh (#3166).
