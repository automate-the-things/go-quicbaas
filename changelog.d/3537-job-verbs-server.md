### Added

- A tenant deploys, reads, lists and undeploys its own signed jobs on the service plane over gRPC (`DeployJob`, `UndeployJob`, `GetJob`, `ListJobs`), REST (`/api/v1/services/jobs`) and MCP (`quicbaas_services_deploy_job`, `_undeploy_job`, `_get_job`, `_list_jobs`). Deploy and undeploy take `services:deploy`; get and list take `services:control` (#3537).
