// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	qrdbaudit "github.com/jeremyhahn/go-qrdb/pkg/audit"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/qrdbauditconv"
)

// QRDBAuditClient is go-qrdb's audit service over this transport. Requests
// go through doJSONResult, so they carry the transport's bearer.
type QRDBAuditClient struct{ t *Transport }

var _ qrdbtransport.AuditClient = (*QRDBAuditClient)(nil)

// QRDBAudit returns go-qrdb's audit service client over this transport.
func (t *Transport) QRDBAudit() *QRDBAuditClient { return &QRDBAuditClient{t: t} }

// EmitAudit is not served over REST, as in go-qrdb's own REST transport.
func (c *QRDBAuditClient) EmitAudit(context.Context, qrdbtransport.AuditEvent) error {
	return &qrdbtransport.NotImplementedError{Method: "EmitAudit"}
}

// VerifyChain has no QuicBaaS route; it refuses and sends nothing.
func (c *QRDBAuditClient) VerifyChain(context.Context) (*qrdbtransport.AuditVerifyResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyChain"}
}

// VerifyReplicatedChain has no QuicBaaS route; it refuses and sends nothing.
func (c *QRDBAuditClient) VerifyReplicatedChain(context.Context, string) (*qrdbtransport.ChainContinuityResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyReplicatedChain"}
}

// QueryAudit is GET /v1/audit/events with go-qrdb's query parameters.
// From and To are sent as RFC 3339 with fractional seconds, so a sub-second
// range reaches the server unchanged.
func (c *QRDBAuditClient) QueryAudit(ctx context.Context, f qrdbtransport.AuditFilter) (*qrdbtransport.AuditPage, error) {
	q := url.Values{}
	if !f.From.IsZero() {
		q.Set("from", f.From.UTC().Format(time.RFC3339Nano))
	}
	if !f.To.IsZero() {
		q.Set("to", f.To.UTC().Format(time.RFC3339Nano))
	}
	for k, v := range map[string]string{
		"actor":     f.Actor,
		"resource":  f.Resource,
		"action":    f.Action,
		"outcome":   f.Outcome,
		"tenant_id": f.TenantID,
		"cursor":    f.Cursor,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	path := "/v1/audit/events"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	// Decode in two steps: doJSONResult accepts a null body and decodes
	// numbers as float64. A null or empty body is an error, not an empty
	// page ("no answer" must never read as "no audit events"), and
	// UseNumber keeps an attribute above 2^53 exact.
	const component = "rest.QRDBAuditClient"
	var raw json.RawMessage
	if err := doJSONResult(ctx, c.t, component, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New(errors.CodeInternal, component, "the audit query returned no page")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var page qrdbaudit.Page
	if err := dec.Decode(&page); err != nil {
		return nil, errors.Wrap(err, errors.CodeInternal, component, "failed to decode response")
	}
	return qrdbauditconv.PageToTransport(&page), nil
}
