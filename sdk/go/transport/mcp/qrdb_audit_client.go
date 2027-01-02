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

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	qrdbaudit "github.com/jeremyhahn/go-qrdb/pkg/audit"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/qrdbauditconv"
)

// QRDBAuditClient calls go-qrdb's audit tool over this transport's MCP
// session, so every call carries the platform credentials the transport was
// built with.
type QRDBAuditClient struct{ t *Transport }

var _ qrdbtransport.AuditClient = (*QRDBAuditClient)(nil)

// QRDBAudit returns a go-qrdb audit client bound to this transport.
func (t *Transport) QRDBAudit() *QRDBAuditClient { return &QRDBAuditClient{t: t} }

// EmitAudit is not served over MCP, as in go-qrdb's own MCP transport.
func (c *QRDBAuditClient) EmitAudit(context.Context, qrdbtransport.AuditEvent) error {
	return &qrdbtransport.NotImplementedError{Method: "EmitAudit"}
}

// VerifyChain has no QuicBaaS MCP tool; it refuses and sends nothing.
func (c *QRDBAuditClient) VerifyChain(context.Context) (*qrdbtransport.AuditVerifyResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyChain"}
}

// VerifyReplicatedChain has no QuicBaaS MCP tool; it refuses and sends
// nothing.
func (c *QRDBAuditClient) VerifyReplicatedChain(context.Context, string) (*qrdbtransport.ChainContinuityResult, error) {
	return nil, &qrdbtransport.NotImplementedError{Method: "VerifyReplicatedChain"}
}

// QueryAudit queries audit events with go-qrdb's qrdb_audit_query tool.
// From and To are sent as RFC 3339 with fractional seconds, so a sub-second
// range reaches the server unchanged.
func (c *QRDBAuditClient) QueryAudit(ctx context.Context, f qrdbtransport.AuditFilter) (*qrdbtransport.AuditPage, error) {
	args := map[string]interface{}{}
	if !f.From.IsZero() {
		args["from"] = f.From.UTC().Format(time.RFC3339Nano)
	}
	if !f.To.IsZero() {
		args["to"] = f.To.UTC().Format(time.RFC3339Nano)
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
			args[k] = v
		}
	}
	if f.Limit > 0 {
		args["limit"] = strconv.Itoa(f.Limit)
	}
	page, err := c.queryPage(ctx, args)
	if err != nil {
		return nil, err
	}
	return qrdbauditconv.PageToTransport(page), nil
}

// queryPage calls qrdb_audit_query and decodes its page. It goes through
// callToolExact, not callQRDBTool: the result keeps its integers as
// json.Number, so an attribute above 2^53 is not rounded through float64.
// A nil or null result is an error, not an empty page: "no answer" must
// never read as "no audit events".
func (c *QRDBAuditClient) queryPage(ctx context.Context, args map[string]interface{}) (*qrdbaudit.Page, error) {
	const op = "mcp.QRDBAuditClient.QueryAudit"
	t := c.t
	if t.closed.Load() {
		return nil, errors.NewConnection(op, "transport is closed")
	}
	if err := t.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	if err := t.ensureAuthenticated(ctx); err != nil {
		return nil, err
	}
	result, err := t.callToolExact(ctx, "qrdb_audit_query", args)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.NewInternal(op, "the audit query returned no page")
	}
	var raw []byte
	if s, ok := result.(string); ok {
		raw = []byte(s)
	} else if raw, err = json.Marshal(result); err != nil {
		return nil, fmt.Errorf("%s: encode result: %w", op, err)
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.NewInternal(op, "the audit query returned no page")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var page qrdbaudit.Page
	if err := dec.Decode(&page); err != nil {
		return nil, fmt.Errorf("%s: decode result: %w", op, err)
	}
	return &page, nil
}
