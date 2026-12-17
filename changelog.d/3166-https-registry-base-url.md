### Security

- Both registry clients refuse an `http` base URL. The npm registry client
  the worker-image refresh reads the agent CLI versions through accepts only
  an absolute `https` URL, and refuses any other scheme with an
  invalid-configuration error naming `sdlc.worker_image.npm_registry_url`. The
  provenance registry client, which sends the registry credentials with every
  request, accepts only an absolute `https` base URL and refuses any other
  scheme with an error wrapping `provenance.ErrInvalidConfig`. No configuration
  value allows plaintext (#3166).
