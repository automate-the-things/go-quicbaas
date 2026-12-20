### Security

- `sdlc.worker_image.npm_registry_url` and the worker image's npm registry
  client refuse an https URL with a port but no host name, such as
  `https://:443` (#1660).
- The npm registry client refuses a redirect whose `Location` does not parse,
  and its error no longer quotes that `Location`, which may carry a user name,
  a password or a token (#1660).
