### Changed

- **The OpenAPI document is generated from the REST route table
  (go-quicbaas#3551).** `api/openapi/quicbaas-v1.yaml` is now written by
  `make openapi` from `Routes()` and lists every route with its auth posture
  and permission; the hand-written document it replaces described routes the
  server no longer serves. CI fails when the file and the route table differ
  (`make check-openapi` runs the guard alone), and `/docs/openapi.yaml` serves
  the document generated from the server's own route table instead of reading
  the file from the working directory.
