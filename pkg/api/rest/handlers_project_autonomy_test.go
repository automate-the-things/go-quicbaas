//go:build rest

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

package rest

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProjectREST_CreateKeepsAutonomyOff pins the non-defect #1041 suspected:
// creating a project with autonomous false, or without the field, stores it
// non-autonomous. Only Bind ever forced autonomy on.
func TestProjectREST_CreateKeepsAutonomyOff(t *testing.T) {
	h := storageRESTRouter()
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"explicit false": {body: `{"tenant_id": "tenant-1", "name": "off", "autonomous": false}`, want: false},
		"omitted":        {body: `{"tenant_id": "tenant-1", "name": "unset"}`, want: false},
		"explicit true":  {body: `{"tenant_id": "tenant-1", "name": "on", "autonomous": true}`, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := doStorageREST(t, h, http.MethodPost, "/projects", tc.body)
			require.Equal(t, http.StatusCreated, code, string(body))
			var id string
			require.NoError(t, json.Unmarshal(flatProject(t, body)["id"], &id))

			code, body = doStorageREST(t, h, http.MethodGet, "/projects/"+id+"?tenant_id=tenant-1", "")
			require.Equal(t, http.StatusOK, code, string(body))
			var read struct {
				Project struct {
					Autonomous bool `json:"autonomous"`
				} `json:"project"`
			}
			require.NoError(t, json.Unmarshal(body, &read))
			assert.Equal(t, tc.want, read.Project.Autonomous)
		})
	}
}
