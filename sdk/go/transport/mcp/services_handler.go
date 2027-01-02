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

import (
	"strings"

	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The service plane over MCP: the quicbaas_services_{deploy,redeploy,
// undeploy,start,stop,resume,restart} and
// quicbaas_services_{deploy_job,undeploy_job,get_job,list_jobs} tools of
// pkg/api/mcp/services_tools.go. Deploy's signed manifest crosses as
// {"manifest":{"payload","key_id","signature"}} and Redeploy's signed release
// as {"release":{"payload","key_id","signature"}} and DeployJob's signed
// job as {"job":{"payload","key_id","signature"}}, the byte fields base64 as
// encoding/json writes them on both sides.

// isMCPServicesService reports whether the service name targets the service
// plane.
func isMCPServicesService(service string) bool {
	return strings.HasPrefix(service, servicesclient.ServiceName)
}

// servicesArguments converts a services request into tool arguments.
func servicesArguments(method string, req interface{}) (map[string]interface{}, error) {
	op := "mcp.services." + method
	switch method {
	case "Deploy":
		r, ok := req.(*servicesclient.DeployRequest)
		if !ok || r == nil || r.Manifest == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.DeployRequest with a manifest")
		}
		return map[string]interface{}{"manifest": map[string]interface{}{
			"payload": r.Manifest.Payload, "key_id": r.Manifest.KeyID, "signature": r.Manifest.Signature,
		}}, nil
	case "Redeploy":
		r, ok := req.(*servicesclient.RedeployRequest)
		if !ok || r == nil || r.Release == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.RedeployRequest with a release")
		}
		return map[string]interface{}{"release": map[string]interface{}{
			"payload": r.Release.Payload, "key_id": r.Release.KeyID, "signature": r.Release.Signature,
		}}, nil
	case "DeployJob":
		r, ok := req.(*servicesclient.DeployJobRequest)
		if !ok || r == nil || r.Job == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.DeployJobRequest with a job")
		}
		return map[string]interface{}{"job": map[string]interface{}{
			"payload": r.Job.Payload, "key_id": r.Job.KeyID, "signature": r.Job.Signature,
		}}, nil
	case "ListJobs":
		return map[string]interface{}{}, nil
	case "Undeploy", "Start", "Stop", "Resume", "Restart", "UndeployJob", "GetJob":
		r, ok := req.(*servicesclient.NameRequest)
		if !ok || r == nil {
			return nil, errors.NewInvalidInput(op, "invalid request type, expected *services.NameRequest")
		}
		return map[string]interface{}{"name": r.Name}, nil
	}
	return nil, errors.NewUnimplemented(op, "method not exposed by the services MCP tool set")
}

// servicesResult decodes a tool result into the SDK type: nothing for
// Undeploy and UndeployJob, a job record or a list of them for the other job
// verbs, and a service record for the rest.
func servicesResult(method string, result interface{}) (interface{}, error) {
	op := "mcp.services." + method
	switch method {
	case "Undeploy", "UndeployJob":
		return nil, nil
	case "DeployJob", "GetJob":
		return decodeServicesResult(op, result, &servicesclient.JobRecord{})
	case "ListJobs":
		jobs := []*servicesclient.JobRecord{}
		if _, err := decodeServicesResult(op, result, &jobs); err != nil {
			return nil, err
		}
		return jobs, nil
	default:
		return decodeServicesResult(op, result, &servicesclient.Record{})
	}
}

func decodeServicesResult(op string, result, out interface{}) (interface{}, error) {
	if err := remarshal(result, out); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, op, "failed to decode tool result")
	}
	return out, nil
}
