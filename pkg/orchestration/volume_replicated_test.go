package orchestration

import (
	"context"
	"errors"
	"testing"

	bscommon "github.com/jeremyhahn/go-blockstore/pkg/common"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// roleProvider is a replicated fake that tracks each volume's local role:
// Promote makes it primary, Demote secondary, and ReplicationState reports it.
type roleProvider struct {
	*fakeVolumeProvider
	role map[string]bscommon.ReplRole
}

func newRoleProvider() *roleProvider {
	return &roleProvider{fakeVolumeProvider: newFakeVolumeProvider(), role: map[string]bscommon.ReplRole{}}
}

func (p *roleProvider) Promote(_ context.Context, id string) error {
	if err := p.record("promote", id); err != nil {
		return err
	}
	p.role[id] = bscommon.ReplRolePrimary
	return nil
}

func (p *roleProvider) Demote(_ context.Context, id string) error {
	if err := p.record("demote", id); err != nil {
		return err
	}
	p.role[id] = bscommon.ReplRoleSecondary
	return nil
}

func (p *roleProvider) ReplicationState(_ context.Context, id string) (bscommon.ReplState, error) {
	if err := p.record("state", id); err != nil {
		return bscommon.ReplState{}, err
	}
	role, ok := p.role[id]
	if !ok {
		role = bscommon.ReplRoleSecondary
	}
	return bscommon.ReplState{Role: role}, nil
}

// assertOrder fails unless each call appears in calls, in the given order.
func assertOrder(t *testing.T, calls []string, order ...string) {
	t.Helper()
	last := -1
	for _, c := range order {
		i := callIndex(calls, c)
		if i < 0 || i <= last {
			t.Fatalf("calls = %v, want %v in this order", calls, order)
		}
		last = i
	}
}

// newReplicatedVolumeRuntime is newTestVolumeRuntime over a roleProvider.
func newReplicatedVolumeRuntime(t *testing.T) (*VolumeRuntime, *launchRecorder, *roleProvider, string) {
	t.Helper()
	inner := &launchRecorder{}
	prov := newRoleProvider()
	staging := t.TempDir()
	att, err := NewVolumeAttacher(prov, "node-1", staging)
	if err != nil {
		t.Fatalf("NewVolumeAttacher: %v", err)
	}
	vr, err := NewVolumeRuntime(inner, att)
	if err != nil {
		t.Fatalf("NewVolumeRuntime: %v", err)
	}
	t.Cleanup(func() { _ = vr.Close() })
	return vr, inner, prov, staging
}

var dataClaim = container.VolumeClaim{Name: "data", SizeBytes: 100, FSType: "xfs", Target: "/d"}

func TestReplicatedVolumeAttachPromotesBeforeMount(t *testing.T) {
	p := newRoleProvider()
	a := newTestAttacher(t, p)
	vols, err := a.Attach(context.Background(), []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	assertOrder(t, p.calls, "attach data", "promote data", "mount data")
	if len(vols) != 1 || !vols[0].Promoted {
		t.Fatalf("vols = %+v, want one promoted volume", vols)
	}
}

func TestReplicatedVolumeReleaseDemotesBeforeDetach(t *testing.T) {
	ctx := context.Background()
	p := newRoleProvider()
	a := newTestAttacher(t, p)
	vols, err := a.Attach(ctx, []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	p.calls = nil
	if err := a.Release(ctx, vols); err != nil {
		t.Fatalf("Release: %v", err)
	}
	assertOrder(t, p.calls, "unmount data", "demote data", "detach data")
	if p.role["data"] != bscommon.ReplRoleSecondary {
		t.Fatalf("role = %q, want secondary", p.role["data"])
	}
}

func TestReplicatedVolumeRawClaimIsPromoted(t *testing.T) {
	ctx := context.Background()
	p := newRoleProvider()
	a := newTestAttacher(t, p)
	raw := container.VolumeClaim{Name: "dev", SizeBytes: 100, Target: "/dev/xvdb"}
	vols, err := a.Attach(ctx, []container.VolumeClaim{raw})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if len(vols) != 1 || !vols[0].Promoted || vols[0].HostPath != "" {
		t.Fatalf("vols = %+v, want one promoted raw volume", vols)
	}
	if err := a.Release(ctx, vols); err != nil {
		t.Fatalf("Release: %v", err)
	}
	assertOrder(t, p.calls, "attach dev", "promote dev", "demote dev", "detach dev")
	if callIndex(p.calls, "mount dev") >= 0 || callIndex(p.calls, "unmount dev") >= 0 {
		t.Fatalf("calls = %v, want no mount for a raw claim", p.calls)
	}
}

func TestReplicatedVolumePromoteFailureRollsBack(t *testing.T) {
	p := newRoleProvider()
	p.failOn["promote data"] = errors.New("peer is primary")
	a := newTestAttacher(t, p)
	vols, held, err := a.attach(context.Background(), []container.VolumeClaim{dataClaim}, nil)
	if err == nil {
		t.Fatalf("attach succeeded with %+v, want the promote error", vols)
	}
	if len(vols) != 0 || len(held) != 0 {
		t.Fatalf("vols = %+v, held = %+v, want nothing", vols, held)
	}
	assertOrder(t, p.calls, "attach data", "promote data", "demote data", "detach data")
	if callIndex(p.calls, "mount data") >= 0 {
		t.Fatalf("calls = %v, want no mount after a failed promote", p.calls)
	}
}

func TestReplicatedVolumeDemoteFailureKeepsItHeld(t *testing.T) {
	ctx := context.Background()
	p := newRoleProvider()
	a := newTestAttacher(t, p)
	vols, err := a.Attach(ctx, []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	p.calls = nil
	p.failOn["demote data"] = errors.New("device busy")
	held, err := a.release(ctx, vols)
	if err == nil {
		t.Fatal("release succeeded, want the demote error")
	}
	if len(held) != 1 || !held[0].Promoted || held[0].HostPath != "" {
		t.Fatalf("held = %+v, want one promoted, unmounted volume", held)
	}
	if callIndex(p.calls, "detach data") >= 0 {
		t.Fatalf("calls = %v, want no detach of a primary", p.calls)
	}
	delete(p.failOn, "demote data")
	p.calls = nil
	held, err = a.release(ctx, held)
	if err != nil || len(held) != 0 {
		t.Fatalf("retry release = %+v, %v, want nothing held", held, err)
	}
	assertOrder(t, p.calls, "demote data", "detach data")
	if callIndex(p.calls, "unmount data") >= 0 {
		t.Fatalf("calls = %v, want no second unmount", p.calls)
	}
}

func TestReplicatedVolumeDemoteFailureOnASecondaryCountsAsDemoted(t *testing.T) {
	ctx := context.Background()
	p := newRoleProvider()
	a := newTestAttacher(t, p)
	vols, err := a.Attach(ctx, []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	p.role["data"] = bscommon.ReplRoleSecondary
	p.failOn["demote data"] = errors.New("not primary")
	p.calls = nil
	held, err := a.release(ctx, vols)
	if err != nil || len(held) != 0 {
		t.Fatalf("release = %+v, %v, want nothing held", held, err)
	}
	assertOrder(t, p.calls, "demote data", "state data", "detach data")
}

func TestReplicatedVolumeGrowRunsAfterPromote(t *testing.T) {
	p := newRoleProvider()
	p.sizes["data"] = 50
	a := newTestAttacher(t, p)
	if _, err := a.Attach(context.Background(), []container.VolumeClaim{dataClaim}); err != nil {
		t.Fatalf("Attach: %v", err)
	}
	promote := callIndex(p.calls, "promote data")
	last := -1
	for i, c := range p.calls {
		if c == "resize data" {
			last = i
		}
	}
	if promote < 0 || last < promote {
		t.Fatalf("calls = %v, want the attached resize after promote", p.calls)
	}
}

// errMappingStale stands in for go-blockstore drbd's ErrMappingStale, which
// lives behind the drbd build tag.
var errMappingStale = errors.New("drbd: plaintext mapping is older than the device")

// encryptedDRBDProvider models the pinned encrypted drbd provider: it refuses
// a detached Resize, Promote opens the plaintext mapping at the device's size
// then, and a Resize on the Primary that outgrows the mapping is refused.
type encryptedDRBDProvider struct {
	*detachedResizeRefuser
	mapping map[string]int64 // open mappings' sizes, by volume
}

func newEncryptedDRBDProvider() *encryptedDRBDProvider {
	return &encryptedDRBDProvider{detachedResizeRefuser: newDetachedResizeRefuser(), mapping: map[string]int64{}}
}

func (p *encryptedDRBDProvider) Promote(_ context.Context, id string) error {
	if err := p.record("promote", id); err != nil {
		return err
	}
	p.mapping[id] = p.sizes[id]
	return nil
}

func (p *encryptedDRBDProvider) Demote(_ context.Context, id string) error {
	if err := p.record("demote", id); err != nil {
		return err
	}
	delete(p.mapping, id)
	return nil
}

func (p *encryptedDRBDProvider) ReplicationState(context.Context, string) (bscommon.ReplState, error) {
	return bscommon.ReplState{}, nil
}

func (p *encryptedDRBDProvider) Resize(ctx context.Context, id string, n int64) error {
	if m, open := p.mapping[id]; open && n > m {
		_ = p.record("resize-stale", id)
		return errMappingStale
	}
	return p.detachedResizeRefuser.Resize(ctx, id, n)
}

// An encrypted drbd volume grows only attached, and its plaintext mapping
// keeps the size it had at Promote: a larger claim grows it on the
// Secondary, before Promote, so the mapping opens at the new size.
func TestEncryptedReplicatedVolumeGrowsBeforePromote(t *testing.T) {
	ctx := context.Background()
	p := newEncryptedDRBDProvider()
	p.sizes["data"] = 50
	a := newTestAttacher(t, p)
	a.SetEncrypted(true)
	vols, err := a.Attach(ctx, []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach = %v, want the larger claim served (calls %v)", err, p.calls)
	}
	if p.sizes["data"] != dataClaim.SizeBytes || p.mapping["data"] != dataClaim.SizeBytes {
		t.Fatalf("size = %d, mapping = %d, want both %d", p.sizes["data"], p.mapping["data"], dataClaim.SizeBytes)
	}
	assertOrder(t, p.calls, "resize-refused data", "attach data", "resize data", "promote data", "mount data")
	if callIndex(p.calls, "resize-stale data") >= 0 || countCalls(p.calls, "resize data") != 2 {
		t.Fatalf("calls = %v, want the grow and the filesystem finish, none past the open mapping", p.calls)
	}
	if err := a.Release(ctx, vols); err != nil {
		t.Fatalf("Release: %v", err)
	}

	// Unencrypted, the grow still runs on the Primary.
	p = newEncryptedDRBDProvider()
	p.sizes["data"] = 50
	p.mapping = map[string]int64{} // no mapping guard without encryption
	plain := &plainDRBDProvider{p}
	a = newTestAttacher(t, plain)
	if _, err := a.Attach(ctx, []container.VolumeClaim{dataClaim}); err != nil {
		t.Fatalf("unencrypted Attach: %v", err)
	}
	assertOrder(t, p.calls, "attach data", "promote data", "resize data", "mount data")
}

// plainDRBDProvider is the drbd model without encryption: no mapping, so no
// size guard on a Primary's Resize.
type plainDRBDProvider struct{ *encryptedDRBDProvider }

func (p *plainDRBDProvider) Promote(_ context.Context, id string) error {
	return p.record("promote", id)
}

func TestVolumeAttacherAttachNeverPromotesANonReplicatedVolume(t *testing.T) {
	ctx := context.Background()
	p := newFakeVolumeProvider()
	a := newTestAttacher(t, p)
	vols, err := a.Attach(ctx, []container.VolumeClaim{dataClaim})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if len(vols) != 1 || vols[0].Promoted {
		t.Fatalf("vols = %+v, want one volume not promoted", vols)
	}
	if err := a.Release(ctx, vols); err != nil {
		t.Fatalf("Release: %v", err)
	}
	for _, c := range p.calls {
		if c == "promote data" || c == "demote data" {
			t.Fatalf("calls = %v, want no promote or demote", p.calls)
		}
	}
}
