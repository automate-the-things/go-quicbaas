//go:build mcp

// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package mcp

// servicesManifestSchema is the input of deploy and redeploy: the signed
// manifest, its payload and signature base64-encoded as JSON bytes are.
var servicesManifestSchema = InputSchema{
	Type: "object",
	Properties: map[string]Property{
		"manifest": {Type: "object", Description: "Signed service manifest: {payload, key_id, signature}, payload and signature base64-encoded"},
	},
	Required: []string{"manifest"},
}

// servicesReleaseSchema is the input of redeploy: the signed release, its
// payload and signature base64-encoded as JSON bytes are.
var servicesReleaseSchema = InputSchema{
	Type: "object",
	Properties: map[string]Property{
		"release": {Type: "object", Description: "Signed service release: {payload, key_id, signature}, payload and signature base64-encoded"},
	},
	Required: []string{"release"},
}

// servicesNameSchema is the input of the verbs that address a service by name.
var servicesNameSchema = InputSchema{
	Type: "object",
	Properties: map[string]Property{
		"name": {Type: "string", Description: "Name of one of your tenant's services"},
	},
	Required: []string{"name"},
}

// servicesJobSchema is the input of a job deploy: the signed job, its payload
// and signature base64-encoded as JSON bytes are.
var servicesJobSchema = InputSchema{
	Type: "object",
	Properties: map[string]Property{
		"job": {Type: "object", Description: "Signed job: {payload, key_id, signature}, payload and signature base64-encoded"},
	},
	Required: []string{"job"},
}

// servicesJobNameSchema is the input of the verbs that address a job by name.
var servicesJobNameSchema = InputSchema{
	Type: "object",
	Properties: map[string]Property{
		"name": {Type: "string", Description: "Name of one of your tenant's jobs"},
	},
	Required: []string{"name"},
}

// The service plane's tools (#1687): the seven lifecycle verbs and the four
// job verbs.
var (
	ServicesDeployTool   = Tool{Name: "quicbaas_services_deploy", Description: "Deploy a service from a signed manifest: verify it, grant its identity, certificate, name, RBAC and secrets, and launch it", InputSchema: servicesManifestSchema}
	ServicesRedeployTool = Tool{Name: "quicbaas_services_redeploy", Description: "Redeploy a service by rolling a signed release out through the rollout controller: appraisal, A/B slot staging and the rollout leader claim", InputSchema: servicesReleaseSchema}
	ServicesUndeployTool = Tool{Name: "quicbaas_services_undeploy", Description: "Undeploy a settled service: halt it and revoke its grants", InputSchema: servicesNameSchema}
	ServicesStartTool    = Tool{Name: "quicbaas_services_start", Description: "Start a stopped service", InputSchema: servicesNameSchema}
	ServicesStopTool     = Tool{Name: "quicbaas_services_stop", Description: "Stop a running service", InputSchema: servicesNameSchema}
	ServicesResumeTool   = Tool{Name: "quicbaas_services_resume", Description: "Resume a service whose last verb failed", InputSchema: servicesNameSchema}
	ServicesRestartTool  = Tool{Name: "quicbaas_services_restart", Description: "Restart a running or halted service", InputSchema: servicesNameSchema}

	ServicesDeployJobTool   = Tool{Name: "quicbaas_services_deploy_job", Description: "Deploy a job from a signed job manifest: verify it, grant it its identity and store it for its runs", InputSchema: servicesJobSchema}
	ServicesUndeployJobTool = Tool{Name: "quicbaas_services_undeploy_job", Description: "Undeploy a job: remove it and revoke its grants", InputSchema: servicesJobNameSchema}
	ServicesGetJobTool      = Tool{Name: "quicbaas_services_get_job", Description: "Get one of your tenant's jobs", InputSchema: servicesJobNameSchema}
	ServicesListJobsTool    = Tool{Name: "quicbaas_services_list_jobs", Description: "List your tenant's jobs", InputSchema: InputSchema{Type: "object", Properties: map[string]Property{}}}
)

// getAllServicesTools returns the service plane's tools (11 tools).
func getAllServicesTools() []Tool {
	return []Tool{
		ServicesDeployTool, ServicesRedeployTool, ServicesUndeployTool,
		ServicesStartTool, ServicesStopTool, ServicesResumeTool, ServicesRestartTool,
		ServicesDeployJobTool, ServicesUndeployJobTool, ServicesGetJobTool, ServicesListJobsTool,
	}
}
