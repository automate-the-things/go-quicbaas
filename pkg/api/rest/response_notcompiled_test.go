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
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/pluginset"
)

// TestRespondNotCompiled_Answers501NamingPluginAndTag proves REST (and QUIC,
// which serves the same handlers over HTTP/3) answers a plugin compiled out
// with 501, code ErrNotImplemented, and the plugin id and tag in the message
// and the details.
func TestRespondNotCompiled_Answers501NamingPluginAndTag(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)

	RespondNotCompiled(rec, req, pluginset.NotCompiled("agents", "plugin_agents"))

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	assertNotCompiledEnvelope(t, body, "agents", "plugin_agents")
}

// TestNewErrorResponse_NotCompiledWinsOverWrappingQBError proves a plugin
// compiled out keeps its code and names when an internal error wraps it.
func TestNewErrorResponse_NotCompiledWinsOverWrappingQBError(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)
	err := &errors.QBError{Code: errors.ErrInternal, Op: "dispatch", Err: pluginset.NotCompiled("agents", "plugin_agents")}

	assertNotCompiledEnvelope(t, newErrorResponse(req, err), "agents", "plugin_agents")
}

func assertNotCompiledEnvelope(t *testing.T, body ErrorResponse, plugin, tag string) {
	t.Helper()
	if body.Code != errors.ErrNotImplemented.String() {
		t.Fatalf("code = %q, want %q", body.Code, errors.ErrNotImplemented.String())
	}
	for _, want := range []string{`"` + plugin + `"`, `"` + tag + `"`} {
		if !strings.Contains(body.Error, want) {
			t.Fatalf("message %q does not name %s", body.Error, want)
		}
	}
	if body.Details["plugin"] != plugin || body.Details["tag"] != tag {
		t.Fatalf("details = %v, want plugin %q and tag %q", body.Details, plugin, tag)
	}
}
