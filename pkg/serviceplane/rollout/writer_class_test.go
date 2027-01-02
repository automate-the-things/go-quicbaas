package rollout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// webController is the writer record the slots of acme/web carry.
var webController = writerclass.Record{
	Class: writerclass.ClassController,
	Owner: writerclass.OwnerReference{Kind: "service", Name: "web"},
}

// storedWriter decodes the writer stored with the acme/web slot record.
func storedWriter(t *testing.T, c *Controller) (writerclass.Record, []byte) {
	t.Helper()
	_, raw, err := c.load(callertest.APIContext(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	var onDisk struct {
		Writer writerclass.Record `json:"writer"`
	}
	if raw != nil {
		if err := json.Unmarshal(raw, &onDisk); err != nil {
			t.Fatal(err)
		}
	}
	return onDisk.Writer, raw
}

// wantSlotsRefused checks err is the writer-class refusal of op on the
// acme/web slot record held by held.
func wantSlotsRefused(t *testing.T, err error, op writerclass.Op, held writerclass.Record) {
	t.Helper()
	var refused *writerclass.RefusedError
	if !errors.Is(err, writerclass.ErrRefused) || !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a writer-class refusal", err)
	}
	if refused.Op != op || refused.Kind != "rollout-slots" || refused.Name != "acme/web" || refused.Held != held || refused.Writer != webController {
		t.Fatalf("refused = %+v, want %s of rollout-slots acme/web held by %+v", refused, op, held)
	}
}

func TestController_SlotsRecordOwner(t *testing.T) {
	w, rig := newWorld(t), &slotRig{}
	c := w.controller("node-1", rig, true)
	ctx := callertest.APIContext()
	if _, err := c.Roll(ctx, "acme", w.release(t, "acme", "1", serviceplane.ReleaseService)); err != nil {
		t.Fatalf("roll = %v", err)
	}
	// The owner survives the record's JSON, so another node reads it.
	if got, _ := storedWriter(t, c); got != webController {
		t.Fatalf("stored writer = %+v, want %+v", got, webController)
	}
	slots, err := c.Slots(ctx, "acme", "web")
	if err != nil || slots.Writer != webController {
		t.Fatalf("slots = %+v, %v, want writer %+v", slots, err, webController)
	}
	// The next rollout updates the record it owns and keeps the owner.
	if _, err := c.Roll(ctx, "acme", w.release(t, "acme", "2", serviceplane.ReleaseService)); err != nil {
		t.Fatalf("second roll = %v", err)
	}
	if got, _ := storedWriter(t, c); got != webController {
		t.Fatalf("stored writer after the update = %+v, want %+v", got, webController)
	}
	// The owner deletes its record; a record already gone is no error.
	if err := c.DeleteOwned(ctx, "acme", "web"); err != nil {
		t.Fatalf("DeleteOwned = %v", err)
	}
	if _, raw := storedWriter(t, c); raw != nil {
		t.Fatalf("record after DeleteOwned = %s, want none", raw)
	}
	if err := c.DeleteOwned(ctx, "acme", "web"); err != nil {
		t.Fatalf("DeleteOwned of no record = %v", err)
	}
}

func TestController_RefusesOtherClass(t *testing.T) {
	for label, held := range map[string]writerclass.Record{
		"api":           {Class: writerclass.ClassAPI},
		"descriptor":    {Class: writerclass.ClassDescriptor},
		"another-owner": {Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "service", Name: "db"}},
		"another-kind":  {Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "job", Name: "web"}},
		"no-class":      {},
	} {
		t.Run(label, func(t *testing.T) {
			w, rig := newWorld(t), &slotRig{}
			c := w.controller("node-1", rig, true)
			ctx := callertest.APIContext()
			seeded, err := json.Marshal(&Slots{Tenant: "acme", Service: "web", Writer: held})
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := w.guard.Create(ctx, slotsKey("acme", "web"), seeded); err != nil || !ok {
				t.Fatalf("seed = %v, %v", ok, err)
			}
			_, err = c.Roll(ctx, "acme", w.release(t, "acme", "1", serviceplane.ReleaseService))
			wantSlotsRefused(t, err, writerclass.OpUpdate, held)
			wantSlotsRefused(t, c.DeleteOwned(ctx, "acme", "web"), writerclass.OpDelete, held)
			if _, raw := storedWriter(t, c); !bytes.Equal(raw, seeded) {
				t.Fatalf("record changed by a refused writer:\n%s\n%s", seeded, raw)
			}
		})
	}
}

func TestUndeploy_DeletesOwnedSlots(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	if _, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService)); err != nil {
		t.Fatalf("Redeploy = %v", err)
	}
	if got, _ := storedWriter(t, r.c); got != webController {
		t.Fatalf("slot record writer = %+v, want %+v", got, webController)
	}
	if err := r.plane.Undeploy(ctx, "acme", "web"); err != nil {
		t.Fatalf("Undeploy = %v", err)
	}
	if _, raw := storedWriter(t, r.c); raw != nil {
		t.Fatalf("slot record after undeploy = %s, want it deleted", raw)
	}
	if _, err := r.plane.Get(ctx, "acme", "web"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("service after undeploy = %v, want ErrNotFound", err)
	}
}

func TestUndeploy_ARefusedSlotDeleteKeepsTheServiceHalted(t *testing.T) {
	ctx := callertest.APIContext()
	r := newPlaneRig(t, appraisal{})
	if _, err := r.plane.Redeploy(ctx, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService)); err != nil {
		t.Fatalf("Redeploy = %v", err)
	}
	// Another writer took the slot record over.
	_, owned := storedWriter(t, r.c)
	var slots Slots
	if err := json.Unmarshal(owned, &slots); err != nil {
		t.Fatal(err)
	}
	slots.Writer = writerclass.Record{Class: writerclass.ClassAPI}
	taken, err := json.Marshal(&slots)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.w.guard.Swap(ctx, slotsKey("acme", "web"), owned, taken); err != nil || !ok {
		t.Fatalf("take the record over = %v, %v", ok, err)
	}

	err = r.plane.Undeploy(ctx, "acme", "web")
	if !errors.Is(err, serviceplane.ErrConflict) {
		t.Fatalf("Undeploy = %v, want ErrConflict", err)
	}
	wantSlotsRefused(t, err, writerclass.OpDelete, writerclass.Record{Class: writerclass.ClassAPI})
	if _, raw := storedWriter(t, r.c); !bytes.Equal(raw, taken) {
		t.Fatalf("slot record changed by a refused delete:\n%s\n%s", taken, raw)
	}
	svc, err := r.plane.Get(ctx, "acme", "web")
	if err != nil || svc.State != serviceplane.StateHalted {
		t.Fatalf("service = %+v, %v, want it kept halted for a retry", svc, err)
	}
}

func TestRedeploy_RefusesAnotherClassBeforeTheRollout(t *testing.T) {
	r := newPlaneRig(t, appraisal{})
	descriptor := writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassDescriptor})
	before, err := r.plane.Get(callertest.APIContext(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.plane.Redeploy(descriptor, "acme", r.w.release(t, "acme", "2.0.0", serviceplane.ReleaseService))
	var refused *writerclass.RefusedError
	if !errors.Is(err, serviceplane.ErrConflict) || !errors.As(err, &refused) {
		t.Fatalf("Redeploy by another class = %v, want a writer-class conflict", err)
	}
	if refused.Kind != "service" || refused.Name != "web" || refused.Held.Class != writerclass.ClassAPI {
		t.Fatalf("refused = %+v, want the api-held service web", refused)
	}
	if _, raw := storedWriter(t, r.c); raw != nil {
		t.Fatalf("a refused redeploy stored the rollout %s", raw)
	}
	after, err := r.plane.Get(callertest.APIContext(), "acme", "web")
	if err != nil || after.Revision != before.Revision || len(after.Slots) != 0 {
		t.Fatalf("service = %+v, %v, want it untouched", after, err)
	}
}
