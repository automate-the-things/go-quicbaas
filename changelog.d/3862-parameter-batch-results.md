### Changed

- A parameter batch set that stores some parameters before one fails now answers with the result of each path, and no error, on REST (`200 OK`), gRPC and MCP (#3862). Before, it was an error answer, and the parameters stored before the failure were not reported. A caller must now read `success` of each result: a stored parameter has `success: true`, the one that failed has `success: false` and its reason, and each later one has `success: false` and says it was not tried. A batch whose first parameter fails stores nothing and still answers an error with the same status code as before.

### Fixed

- The reason in a batch-set result names the path as the caller sent it, and a server failure gives the same stable sentence a single set answers (#3862).
- `created` is false for a parameter of a batch set that was not stored, and the parameter store metrics count only the parameters and bytes a batch stored (#3862).
