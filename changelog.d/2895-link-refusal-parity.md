### Fixed

- `quicbaas iam identity link` over REST now sends the authorization code as the access token, and the REST link endpoint accepts a request that carries the token without an external ID, so a refused link answers 403 with the same reason gRPC gives (PermissionDenied) instead of a 400 (#2895).
