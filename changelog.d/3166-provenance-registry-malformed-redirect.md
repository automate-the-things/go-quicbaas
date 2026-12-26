### Security

- The provenance registry client refuses a base URL that has a port and no
  host, and its error for a redirect with a malformed `Location` header no
  longer quotes the header, which may carry a signed query string or
  credentials (#3166).
