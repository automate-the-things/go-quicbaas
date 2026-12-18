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

package sealedwindow

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The routes go-qrdb v0.58.7 removed from its sealed-window table (owner's
// ruling A, issue #2833). While the node is sealed each one is refused on
// every transport: it is absent from the deny gate's list (ScopeAll) and the
// authentication bypass never exempts it, in either ceremony state.

var removedRESTRoutes = []string{
	"/health",
	"/v1/health",
	"/api/v1/health",
	"/api/v1/health/live",
	"/api/v1/health/ready",
	"/status",
	"/v1/barrier/shamir/unseal-share",
	"/api/v1/barrier/shamir/unseal-share",
	"/v1/barrier/shamir/unseal-shares",
	"/api/v1/barrier/shamir/unseal-shares",
	"/v1/barrier/recovery/recover",
	"/api/v1/barrier/recovery/recover",
	"/v1/barrier/root-token",
	"/api/v1/barrier/root-token",
	"/v1/ceremony/officers",
	"/api/v1/init/officers",
	"/v1/barrier/officers/claim-status",
	"/v1/ceremony/status",
	"/api/v1/init/status",
	"/v1/ceremony/claim-cert/begin",
	"/api/v1/init/claim-cert/begin",
	"/v1/ceremony/claim-cert/complete",
	"/api/v1/init/claim-cert/complete",
	"/v1/ceremony/officer-share/begin",
	"/api/v1/init/officer-share/begin",
	"/v1/ceremony/officer-share/complete",
	"/api/v1/init/officer-share/complete",
	"/v1/ceremony/claim-share/begin",
	"/v1/ceremony/claim-share/complete",
	"/v1/barrier/unseal-share",
}

var removedGRPCMethods = []string{
	"/qrdb.v1.QRDBService/BarrierShamirUnsealShare",
	"/qrdb.v1.QRDBService/BarrierShamirUnsealShares",
	"/qrdb.v1.QRDBService/BarrierRecoveryRecover",
	"/qrdb.v1.QRDBService/BarrierRootToken",
	"/qrdb.v1.QRDBService/CeremonySubmitUnsealShare",
	"/qrdb.v1.QRDBService/CeremonyStatus",
	"/qrdb.v1.QRDBService/CeremonyClaimCertBegin",
	"/qrdb.v1.QRDBService/CeremonyClaimCertComplete",
	"/qrdb.v1.QRDBService/CeremonyBeginClaimShare",
	"/qrdb.v1.QRDBService/CeremonyCompleteClaimShare",
	"/qrdb.v1.QRDBService/CeremonyClaimShareBegin",
	"/qrdb.v1.QRDBService/CeremonyClaimShareComplete",
	"/quicbaas.ceremony.v1.Ceremony/CeremonyStatus",
	"/quicbaas.ceremony.v1.Ceremony/CeremonyClaimCertBegin",
	"/quicbaas.ceremony.v1.Ceremony/CeremonyListOfficers",
	"/quicbaas.v1.QuicBaaS/Health",
}

var removedNativeQUICOps = []QUICOp{
	{Opcode: opHealth},
	{Opcode: opBarrier, SubOp: subBarrierShamirUnsealShare},
	{Opcode: opBarrier, SubOp: subBarrierShamirUnsealShares},
	{Opcode: opBarrier, SubOp: subBarrierRecoveryRecover},
	{Opcode: opBarrier, SubOp: subBarrierRootToken},
	{Opcode: opCeremony, SubOp: subCeremonyStatus},
	{Opcode: opCeremony, SubOp: subCeremonyListOfficers},
	{Opcode: opCeremony, SubOp: subCeremonyClaimCertBegin},
	{Opcode: opCeremony, SubOp: subCeremonyClaimCertComplete},
	{Opcode: opCeremony, SubOp: subCeremonyBeginClaimShare},
	{Opcode: opCeremony, SubOp: subCeremonyCompleteClaimShare},
}

var removedQRDBQUICMethods = []string{
	"admin.Health",
	"barrier.ShamirUnsealShare",
	"barrier.ShamirUnsealShares",
	"barrier.RecoveryRecover",
	"barrier.RootToken",
	"ceremony.SubmitUnsealShare",
	"ceremony.Status",
	"ceremony.ClaimCertBegin",
	"ceremony.ClaimCertComplete",
	"ceremony.BeginClaimShare",
	"ceremony.CompleteClaimShare",
	"ceremony.ClaimShareBegin",
	"ceremony.ClaimShareComplete",
}

var removedMCPTools = []string{
	"qrdb_barrier_shamir_unseal_share",
	"qrdb_barrier_shamir_unseal_shares",
	"qrdb_barrier_recovery_recover",
	"qrdb_ceremony_submit_unseal_share",
	"qrdb_ceremony_status",
	"qrdb_ceremony_claim_cert_begin",
	"qrdb_ceremony_claim_cert_complete",
	"qrdb_ceremony_begin_claim_share",
	"qrdb_ceremony_complete_claim_share",
	"qrdb_ceremony_claim_share_begin",
	"qrdb_ceremony_claim_share_complete",
	"quicbaas_ceremony_list_officers",
}

// restEntryAdmits reports whether one REST allowlist entry admits path for
// any method: an exact entry, a trailing-"/" prefix entry, or a
// method-qualified pattern whose {name} segments match any one segment.
func restEntryAdmits(entry, path string) bool {
	if i := strings.IndexByte(entry, ' '); i >= 0 {
		entry = entry[i+1:]
	}
	if strings.HasSuffix(entry, "/") {
		return strings.HasPrefix(path, entry)
	}
	if !strings.Contains(entry, "{") {
		return entry == path
	}
	es, ps := strings.Split(entry, "/"), strings.Split(path, "/")
	if len(es) != len(ps) {
		return false
	}
	for i := range es {
		if strings.HasPrefix(es[i], "{") && strings.HasSuffix(es[i], "}") && ps[i] != "" {
			continue
		}
		if es[i] != ps[i] {
			return false
		}
	}
	return true
}

func TestRemovedRoutes_RefusedWhileSealed_REST(t *testing.T) {
	allow := RESTAllowlist()
	for _, path := range removedRESTRoutes {
		for _, entry := range allow {
			assert.False(t, restEntryAdmits(entry, path),
				"removed route %q is still admitted by sealed-window entry %q", path, entry)
		}
		for _, st := range []state{statePreOperational, stateOperational} {
			b, _, _, sink := newBypassFixture(true, st)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				assert.False(t, b.BypassesRESTPath(method, path),
					"removed route %s %q must not bypass authentication (%s)", method, path, st)
			}
			assert.Empty(t, sink.events)
		}
	}
}

func TestRemovedRoutes_RefusedWhileSealed_GRPC(t *testing.T) {
	allow := make(map[string]struct{})
	for _, m := range GRPCFullMethodAllowlist() {
		allow[m] = struct{}{}
	}
	for _, m := range removedGRPCMethods {
		_, ok := allow[m]
		assert.False(t, ok, "removed method %q is still in the sealed-window allowlist", m)
		for _, st := range []state{statePreOperational, stateOperational} {
			b, _, _, sink := newBypassFixture(true, st)
			assert.False(t, b.BypassesGRPC(m), "removed method %q must not bypass authentication (%s)", m, st)
			assert.Empty(t, sink.events)
		}
	}
}

func TestRemovedRoutes_RefusedWhileSealed_NativeQUIC(t *testing.T) {
	allow := QUICAllowlist()
	for _, op := range removedNativeQUICOps {
		_, ok := allow[op]
		assert.False(t, ok, "removed op %+v is still in the sealed-window allowlist", op)
		var payload []byte
		if op.SubOp != 0 {
			payload = []byte{op.SubOp}
		}
		for _, st := range []state{statePreOperational, stateOperational} {
			b, _, _, sink := newBypassFixture(true, st)
			assert.False(t, b.BypassesNativeQUIC(op.Opcode, payload),
				"removed op %+v must not bypass authentication (%s)", op, st)
			assert.Empty(t, sink.events)
		}
	}
}

func TestRemovedRoutes_RefusedWhileSealed_QRDBQUIC(t *testing.T) {
	allow := QRDBQUICAllowlist()
	for _, m := range removedQRDBQUICMethods {
		_, ok := allow[m]
		assert.False(t, ok, "removed method %q is still in the sealed-window allowlist", m)
		for _, st := range []state{statePreOperational, stateOperational} {
			b, _, _, sink := newBypassFixture(true, st)
			assert.False(t, b.BypassesQRDBQUIC(m), "removed method %q must not bypass authentication (%s)", m, st)
			assert.Empty(t, sink.events)
		}
	}
}

func TestRemovedRoutes_RefusedWhileSealed_MCP(t *testing.T) {
	allow := MCPAllowlist()
	for _, tool := range removedMCPTools {
		_, ok := allow[tool]
		assert.False(t, ok, "removed tool %q is still in the sealed-window allowlist", tool)
		for _, st := range []state{statePreOperational, stateOperational} {
			b, _, _, sink := newBypassFixture(true, st)
			assert.False(t, b.BypassesMCPTool(tool), "removed tool %q must not bypass authentication (%s)", tool, st)
			assert.Empty(t, sink.events)
		}
	}
}
