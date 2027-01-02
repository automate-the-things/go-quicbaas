package rollout

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// downReader fails every read, as an unreachable go-qrdb does.
type downReader struct{ err error }

func (d downReader) Get(context.Context, string) ([]byte, error) { return nil, d.err }
func (d downReader) Scan(context.Context, string, func(string, []byte) error) error {
	return d.err
}
func (d downReader) Delete(context.Context, string) error { return d.err }

func TestController_AnUnreadableSlotRecordIsAStoreError(t *testing.T) {
	w := newWorld(t)
	ctx := callertest.APIContext()
	if _, err := w.guard.Create(ctx, slotsKey("acme", "web"), []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	c := w.controller("node-1", &slotRig{}, true)
	if _, err := c.Slots(ctx, "acme", "web"); !errors.Is(err, ErrStore) {
		t.Fatalf("slots of a corrupt record = %v, want ErrStore", err)
	}
	got, err := c.ResumeAll(ctx)
	if !errors.Is(err, ErrStore) || len(got) != 0 {
		t.Fatalf("resume all over a corrupt record = %+v, %v, want ErrStore", got, err)
	}
}

func TestController_AFailedReadIsAStoreError(t *testing.T) {
	w := newWorld(t)
	ctx := callertest.APIContext()
	boom := errors.New("raft unavailable")
	c := w.controller("node-1", &slotRig{}, true)
	c.KV = downReader{err: boom}
	if _, err := c.Slots(ctx, "acme", "web"); !errors.Is(err, ErrStore) || !errors.Is(err, boom) {
		t.Fatalf("slots = %v, want ErrStore wrapping the read failure", err)
	}
	if _, err := c.ResumeAll(ctx); !errors.Is(err, ErrStore) || !errors.Is(err, boom) {
		t.Fatalf("resume all = %v, want ErrStore wrapping the read failure", err)
	}
}

func TestController_SlotsRefusesABadNameAndAnEmptyController(t *testing.T) {
	w := newWorld(t)
	ctx := callertest.APIContext()
	c := w.controller("node-1", &slotRig{}, true)
	for _, name := range [][2]string{{"", "web"}, {"acme", ""}, {"ac/me", "web"}, {"acme", "w/eb"}} {
		if _, err := c.Slots(ctx, name[0], name[1]); !errors.Is(err, ErrRelease) {
			t.Fatalf("slots %q = %v, want ErrRelease", name, err)
		}
	}
	empty := &Controller{}
	if _, err := empty.Slots(ctx, "acme", "web"); !errors.Is(err, ErrConfig) {
		t.Fatalf("empty controller slots = %v, want ErrConfig", err)
	}
	if _, err := empty.ResumeAll(ctx); !errors.Is(err, ErrConfig) {
		t.Fatalf("empty controller resume all = %v, want ErrConfig", err)
	}
	// A service never rolled has empty slots.
	slots, err := c.Slots(ctx, "acme", "fresh")
	if err != nil || slots.Active != "" || slots.Current() != nil {
		t.Fatalf("fresh slots = %+v, %v", slots, err)
	}
}

func TestSlots_CurrentIsNilWithoutTheActiveRelease(t *testing.T) {
	s := &Slots{Active: SlotA}
	if s.Current() != nil {
		t.Fatal("an active slot with no release has a current release")
	}
	s.Releases = map[Slot]serviceplane.Release{SlotA: {Version: "7"}}
	if got := s.Current(); got == nil || got.Version != "7" {
		t.Fatalf("current = %+v, want version 7", got)
	}
}

func TestPlaneRoller_ResumeAllRunsTheController(t *testing.T) {
	w := newWorld(t)
	ctx := callertest.APIContext()
	w.strand(t, "web")
	rig := &slotRig{}
	got, err := PlaneRoller{Controller: w.controller("node-1", rig, true)}.ResumeAll(ctx)
	if err != nil || len(got) != 1 || got[0].Rollout.Phase != PhaseDone {
		t.Fatalf("resume all = %+v, %v", got, err)
	}
	wantCalls(t, rig, "fill b 2", "appraise b 2", "switch b")
}
