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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// queryRecordingAuditLogger keeps the filter of every Query that reaches it.
type queryRecordingAuditLogger struct {
	captureAuditLogger
	filters []*iam.AuditFilter
}

func (l *queryRecordingAuditLogger) Query(_ context.Context, filter *iam.AuditFilter) ([]*iam.AuditEvent, int, error) {
	l.filters = append(l.filters, filter)
	return nil, 0, nil
}

// listAuditEventsWith sends an audit query with the given parameters as a
// caller of tenant1 and returns the answer with the logger behind it.
func listAuditEventsWith(t *testing.T, params url.Values) (*httptest.ResponseRecorder, *queryRecordingAuditLogger) {
	t.Helper()
	audit := &queryRecordingAuditLogger{}
	svc := &adminAuditService{MockQuicBaaS: testutil.NewMockQuicBaaS(), audit: audit}
	handler := NewIAMHandler(IAMHandlerDependencies{Server: &Server{service: svc}})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/iam/audit?"+params.Encode(), nil)
	req = req.WithContext(ctxWithCallerTenant(req.Context(), "tenant1"))
	w := httptest.NewRecorder()
	handler.ListAuditEvents(w, req)
	return w, audit
}

// TestListAuditEvents_UnreadableTimeRefused proves a start_time or end_time
// that is not RFC 3339 answers 400 naming the parameter, without its value,
// and that the audit logger is not queried.
func TestListAuditEvents_UnreadableTimeRefused(t *testing.T) {
	values := map[string]string{
		"word":         "yesterday",
		"date only":    "2025-01-31",
		"no zone":      "2025-01-31T10:20:30",
		"unix seconds": "1738318830",
		"no such day":  "2025-02-30T10:20:30Z",
		"blank":        " ",
	}
	for _, param := range []string{"start_time", "end_time"} {
		for name, value := range values {
			t.Run(param+" "+name, func(t *testing.T) {
				w, audit := listAuditEventsWith(t, url.Values{param: {value}})
				assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
				assert.Contains(t, w.Body.String(), param+" must be an RFC 3339 timestamp")
				if value != " " {
					assert.NotContains(t, w.Body.String(), value)
				}
				assert.Empty(t, audit.filters, "a refused query reached the audit logger")
			})
		}
	}
}

// TestListAuditEvents_TimeRangeReachesLogger proves a readable time range is
// passed on, and that an absent or empty bound leaves that side open.
func TestListAuditEvents_TimeRangeReachesLogger(t *testing.T) {
	start := time.Date(2025, 1, 31, 8, 20, 30, 0, time.UTC)
	end := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)

	t.Run("both bounds", func(t *testing.T) {
		w, audit := listAuditEventsWith(t, url.Values{
			"start_time": {"2025-01-31T10:20:30+02:00"},
			"end_time":   {"2025-02-01T00:00:00Z"},
		})
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		require.Len(t, audit.filters, 1)
		filter := audit.filters[0]
		assert.Equal(t, "tenant1", filter.TenantID)
		require.NotNil(t, filter.StartTime)
		assert.True(t, start.Equal(*filter.StartTime), "start = %s", filter.StartTime)
		require.NotNil(t, filter.EndTime)
		assert.True(t, end.Equal(*filter.EndTime), "end = %s", filter.EndTime)
	})

	for name, params := range map[string]url.Values{
		"absent": {},
		"empty":  {"start_time": {""}, "end_time": {""}},
	} {
		t.Run(name, func(t *testing.T) {
			w, audit := listAuditEventsWith(t, params)
			require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
			require.Len(t, audit.filters, 1)
			assert.Nil(t, audit.filters[0].StartTime)
			assert.Nil(t, audit.filters[0].EndTime)
		})
	}
}
