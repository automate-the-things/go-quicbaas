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

package quicbaas

import (
	"context"
	"reflect"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// qrdbAuditSink is a go-qrdb AuditClient: it must satisfy the re-export
// with no adapter, because the re-export is go-qrdb's own interface.
type qrdbAuditSink struct{ emitted []qrdbtransport.AuditEvent }

func (s *qrdbAuditSink) EmitAudit(_ context.Context, ev qrdbtransport.AuditEvent) error {
	s.emitted = append(s.emitted, ev)
	return nil
}

func (s *qrdbAuditSink) QueryAudit(context.Context, qrdbtransport.AuditFilter) (*qrdbtransport.AuditPage, error) {
	return &qrdbtransport.AuditPage{}, nil
}

// TestQRDBAuditClient_IsGoQRDBAuditService pins SPEC row audit-logging
// (#1659): the SDK's audit service is a re-export of go-qrdb's AuditClient,
// so the audit sink behind it is go-qrdb's, not a parallel QuicBaaS type.
func TestQRDBAuditClient_IsGoQRDBAuditService(t *testing.T) {
	pairs := []struct {
		name     string
		reexport reflect.Type
		qrdb     reflect.Type
	}{
		{"AuditClient", reflect.TypeOf((*QRDBAuditClient)(nil)).Elem(), reflect.TypeOf((*qrdbtransport.AuditClient)(nil)).Elem()},
		{"AuditEvent", reflect.TypeOf(QRDBAuditEvent{}), reflect.TypeOf(qrdbtransport.AuditEvent{})},
		{"AuditFilter", reflect.TypeOf(QRDBAuditFilter{}), reflect.TypeOf(qrdbtransport.AuditFilter{})},
		{"AuditPage", reflect.TypeOf(QRDBAuditPage{}), reflect.TypeOf(qrdbtransport.AuditPage{})},
	}
	for _, p := range pairs {
		if p.reexport != p.qrdb {
			t.Errorf("QRDB%s is %v, want go-qrdb's %v", p.name, p.reexport, p.qrdb)
		}
	}

	sink := &qrdbAuditSink{}
	var client QRDBAuditClient = sink
	if err := client.EmitAudit(context.Background(), QRDBAuditEvent{}); err != nil {
		t.Fatalf("EmitAudit: %v", err)
	}
	if len(sink.emitted) != 1 {
		t.Fatalf("go-qrdb sink got %d events, want 1", len(sink.emitted))
	}
}
