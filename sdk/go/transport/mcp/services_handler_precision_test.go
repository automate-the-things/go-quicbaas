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
	"context"
	"encoding/json"
	"testing"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// TestServicesMCP_ProbeThresholdAbove2To53IsExact proves the record a verb
// answers keeps its revision and the integers of its manifest exact when they
// exceed 2^53, which a float64 cannot hold.
func TestServicesMCP_ProbeThresholdAbove2To53IsExact(t *testing.T) {
	const (
		token    = "9007199254740993"
		exact    = int64(9007199254740993)
		manifest = `{"containers":[{"name":"web","livenessProbe":{"failureThreshold":` + token + `}}]}`
	)
	cases := []struct {
		verb string
		tool string
		call func(servicesclient.Client) (*servicesclient.Record, error)
	}{
		{"Deploy", derivedToolName(pb.ServicesService_Deploy_FullMethodName),
			func(c servicesclient.Client) (*servicesclient.Record, error) {
				return c.Deploy(context.Background(), &servicesclient.SignedManifest{
					Payload: []byte(manifest), KeyID: "k1", Signature: []byte("sig"),
				})
			}},
		{"Redeploy", derivedToolName(pb.ServicesService_Redeploy_FullMethodName),
			func(c servicesclient.Client) (*servicesclient.Record, error) {
				return c.Redeploy(context.Background(), &servicesclient.SignedRelease{
					Payload: []byte(`{"name":"web"}`), KeyID: "k1", Signature: []byte("sig"),
				})
			}},
		{"Restart", derivedToolName(pb.ServicesService_Restart_FullMethodName),
			func(c servicesclient.Client) (*servicesclient.Record, error) {
				return c.Restart(context.Background(), "web")
			}},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool,
				result: map[string]interface{}{
					"tenant": "t1", "name": "web", "state": "running",
					// protojson: an int64 is a decimal string, bytes are base64.
					"revision":     token,
					"manifestJson": []byte(manifest),
				},
			})
			defer cleanup()
			rec, err := tc.call(servicesclient.NewClient(tr))
			if err != nil {
				t.Fatalf("%s: %v", tc.verb, err)
			}
			if rec.Revision != exact {
				t.Errorf("revision = %d, want %d", rec.Revision, exact)
			}
			var got struct {
				Containers []struct {
					LivenessProbe struct {
						FailureThreshold json.Number `json:"failureThreshold"`
					} `json:"livenessProbe"`
				} `json:"containers"`
			}
			if err := json.Unmarshal(rec.Manifest, &got); err != nil || len(got.Containers) != 1 {
				t.Fatalf("manifest = %s (%v), want one container", rec.Manifest, err)
			}
			if n := got.Containers[0].LivenessProbe.FailureThreshold; n.String() != token {
				t.Errorf("failureThreshold = %s, want %s", n, token)
			}
		})
	}
}
