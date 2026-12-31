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

	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
)

// TestServicesJob_ListCrossesTheWire proves a list decodes from the tool's
// JSON array through the transport, its integers exact above 2^53.
func TestServicesJob_ListCrossesTheWire(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool: "quicbaas_services_list_jobs",
		result: []map[string]interface{}{
			{"name": "audit", "runs": 1},
			{"name": "report", "scheduler_job": json.Number("9007199254740993")},
		},
	})
	defer cleanup()
	recs, err := servicesclient.NewClient(tr).ListJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Name != "audit" || recs[0].Runs != 1 || recs[1].Name != "report" || recs[1].SchedulerJob != 9007199254740993 {
		t.Fatalf("list = %+v", recs)
	}
}
