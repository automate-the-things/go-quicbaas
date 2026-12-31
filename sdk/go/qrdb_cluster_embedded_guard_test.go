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
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// embeddedGuardFixture builds an embedded client whose Lease, Watch, MVCC and
// Admin servicers count what reaches them.
func embeddedGuardFixture(t *testing.T) (QRDBMembershipClient, *stubLeaseService, *stubWatchService, *stubMVCCService, *recordingAdminService) {
	t.Helper()
	lease, watch, mvcc := &stubLeaseService{}, &stubWatchService{}, &stubMVCCService{}
	admin := &recordingAdminService{}
	c := buildEmbeddedQRDBClient(t, QRDBEmbeddedServicers{
		KV: stubKVService{}, Admin: admin,
		Lease: lease, Watch: watch, MVCC: mvcc,
	})
	mc, err := c.QRDBMembership()
	if err != nil {
		t.Fatalf("QRDBMembership: %v", err)
	}
	return mc, lease, watch, mvcc, admin
}

func assertNoServicerReached(t *testing.T, lease *stubLeaseService, watch *stubWatchService, mvcc *stubMVCCService) {
	t.Helper()
	if g, w, p := lease.grants.Load(), watch.watches.Load(), mvcc.puts.Load(); g != 0 || w != 0 || p != 0 {
		t.Fatalf("tenant-bound call reached the servicers: grants=%d watches=%d puts=%d", g, w, p)
	}
}

func TestQRDBMembershipEmbeddedManagerRefusesTenantBoundStart(t *testing.T) {
	mc, lease, watch, mvcc, _ := embeddedGuardFixture(t)
	mgr, err := mc.NewMembershipManager(QRDBRaftMember{NodeID: 1, Address: "node1:7000"}, 1,
		QRDBMembershipConfig{LeaseTTL: time.Minute, KeepAliveInterval: time.Second})
	if err != nil {
		t.Fatalf("NewMembershipManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	ctxTenant := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	if err := mgr.Start(ctxTenant); !sdkerrors.IsForbidden(err) {
		t.Fatalf("tenant-bound manager Start err = %v, want Forbidden", err)
	}
	assertNoServicerReached(t, lease, watch, mvcc)
}

func TestQRDBMembershipEmbeddedAdvertiserRefusesTenantBoundStart(t *testing.T) {
	mc, lease, watch, mvcc, _ := embeddedGuardFixture(t)
	adv, err := mc.NewNodeAdvertiser(QRDBRaftMember{NodeID: 1, Address: "node1:7000"},
		QRDBAdvertiseConfig{LeaseTTL: time.Minute, KeepAliveInterval: time.Second})
	if err != nil {
		t.Fatalf("NewNodeAdvertiser: %v", err)
	}
	t.Cleanup(func() { _ = adv.Close() })

	ctxTenant := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	if err := adv.Start(ctxTenant); !sdkerrors.IsForbidden(err) {
		t.Fatalf("tenant-bound advertiser Start err = %v, want Forbidden", err)
	}
	assertNoServicerReached(t, lease, watch, mvcc)
}

func TestQRDBMembershipEmbeddedReconfigurerRefusesTenantBoundCall(t *testing.T) {
	mc, _, _, _, admin := embeddedGuardFixture(t)
	r := mc.NewMembershipReconfigurer()

	ctxTenant := qrdbsdk.ContextWithTenant(context.Background(), "tenant-a")
	if err := r.AddMember(ctxTenant, 1, 2, "node2:7000"); !sdkerrors.IsForbidden(err) {
		t.Fatalf("tenant-bound AddMember err = %v, want Forbidden", err)
	}
	if err := r.RemoveMember(ctxTenant, 1, 2); !sdkerrors.IsForbidden(err) {
		t.Fatalf("tenant-bound RemoveMember err = %v, want Forbidden", err)
	}
	if len(admin.added) != 0 {
		t.Fatalf("tenant-bound AddMember reached the Admin servicer: %v", admin.added)
	}

	ctxSys := qrdbsdk.ContextWithTenant(context.Background(), qrdbsdk.SystemTenantID)
	if err := r.AddMember(ctxSys, 1, 2, "node2:7000"); err != nil {
		t.Fatalf("system-bound AddMember: %v", err)
	}
	if len(admin.added) != 1 {
		t.Fatalf("system-bound AddMember did not reach the Admin servicer: %v", admin.added)
	}
}
