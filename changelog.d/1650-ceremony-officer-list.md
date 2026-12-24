- ceremony: the officer list (`GET /api/v1/init/officers`, gRPC
  `CeremonyListOfficers`, MCP `quicbaas_ceremony_list_officers`) returns the
  enrolled officers. It always answered an empty list with success (#1650).
- security: the ceremony officer list is no longer reachable without
  authentication while the node is sealed. It needs an authenticated caller with
  `ceremony:status` on every transport (#1650).
