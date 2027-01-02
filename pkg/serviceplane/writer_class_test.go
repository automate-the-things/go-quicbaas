package serviceplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// writers is one record of every writer class.
var writers = map[string]writerclass.Record{
	"seed":       {Class: writerclass.ClassSeed},
	"api":        {Class: writerclass.ClassAPI},
	"descriptor": {Class: writerclass.ClassDescriptor},
	"controller": {Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "service", Name: "parent"}},
}

func as(w writerclass.Record) context.Context {
	return writerclass.WithWriter(context.Background(), w)
}

// record is a running acme service name with a signed manifest, as the
// store reads it back.
func record(t *testing.T, f *fixture, name string) *Service {
	t.Helper()
	m := validManifest()
	m.Name = name
	return &Service{Tenant: "acme", Name: name, State: StateRunning, Signed: *f.sign(t, m)}
}

// rawRecord reads the stored bytes of the acme service name; nil when
// there is none.
func rawRecord(t *testing.T, f *fixture, name string) []byte {
	t.Helper()
	raw, err := f.guard.kv.Get(context.Background(), serviceKey("acme", name))
	if qberrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return raw
}

// wantRefused checks err is the writer-class refusal of op on the service
// name, held by held, and the conflict the API answers.
func wantRefused(t *testing.T, err error, op writerclass.Op, name string, held, writer writerclass.Record) {
	t.Helper()
	if !errors.Is(err, ErrConflict) || !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("err = %v, want ErrConflict and writerclass.ErrRefused", err)
	}
	var refused *writerclass.RefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a *writerclass.RefusedError", err)
	}
	if refused.Op != op || refused.Kind != writerKind || refused.Name != name || refused.Held != held || refused.Writer != writer {
		t.Fatalf("refused = %+v, want %s of service %s held by %+v, writer %+v", refused, op, name, held, writer)
	}
}

func TestStore_RecordsWriterClass(t *testing.T) {
	for label, w := range writers {
		t.Run(label, func(t *testing.T) {
			f := newFixture(t)
			st := f.plane.store
			ctx := as(w)
			if _, err := st.create(ctx, record(t, f, "web")); err != nil {
				t.Fatalf("create = %v", err)
			}
			// The class survives the stored JSON.
			var onDisk struct {
				Writer writerclass.Record `json:"writer"`
			}
			if err := json.Unmarshal(rawRecord(t, f, "web"), &onDisk); err != nil || onDisk.Writer != w {
				t.Fatalf("stored writer = %+v, %v, want %+v", onDisk.Writer, err, w)
			}
			cur, err := st.load(ctx, "stop", "acme", "web")
			if err != nil || cur.svc.Writer != w {
				t.Fatalf("load = %+v, %v, want writer %+v", cur, err, w)
			}
			next := *cur.svc
			next.State = StateStopped
			next.Writer = writerclass.Record{Class: writerclass.ClassSeed}
			swapped, err := st.swap(ctx, "stop", cur, &next)
			if err != nil {
				t.Fatalf("swap by the holding class = %v", err)
			}
			// No write moves the service to another manager.
			if swapped.svc.Writer != w {
				t.Fatalf("swapped writer = %+v, want %+v kept", swapped.svc.Writer, w)
			}
			if err := st.remove(ctx, "undeploy", swapped); err != nil {
				t.Fatalf("remove by the holding class = %v", err)
			}
			if _, err := st.load(ctx, "get", "acme", "web"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("load after remove = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestStore_RefusesOtherClass(t *testing.T) {
	other := map[string]writerclass.Record{
		"seed":             writers["seed"],
		"api":              writers["api"],
		"descriptor":       writers["descriptor"],
		"controller":       writers["controller"],
		"another-owner":    {Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "service", Name: "other"}},
		"another-kind":     {Class: writerclass.ClassController, Owner: writerclass.OwnerReference{Kind: "job", Name: "parent"}},
		"undeclared-class": {Class: "operator"},
	}
	for heldLabel, held := range writers {
		for writerLabel, w := range other {
			if w == held {
				continue
			}
			t.Run(heldLabel+"/"+writerLabel, func(t *testing.T) {
				f := newFixture(t)
				st := f.plane.store
				if _, err := st.create(as(held), record(t, f, "web")); err != nil {
					t.Fatalf("create = %v", err)
				}
				before := rawRecord(t, f, "web")
				ctx := as(w)
				cur, err := st.load(ctx, "stop", "acme", "web")
				if err != nil {
					t.Fatal(err)
				}
				next := *cur.svc
				next.State = StateStopped
				_, err = st.swap(ctx, "stop", cur, &next)
				wantRefused(t, err, writerclass.OpUpdate, "web", held, w)
				wantRefused(t, st.remove(ctx, "undeploy", cur), writerclass.OpDelete, "web", held, w)
				if after := rawRecord(t, f, "web"); !bytes.Equal(before, after) {
					t.Fatalf("record changed by a refused writer:\n%s\n%s", before, after)
				}
			})
		}
	}
}

func TestStore_RefusesNoClass(t *testing.T) {
	f := newFixture(t)
	st := f.plane.store
	bare := context.Background()

	// A create with no writer stores nothing.
	_, err := st.create(bare, record(t, f, "web"))
	wantRefused(t, err, writerclass.OpCreate, "web", writerclass.Record{}, writerclass.Record{})
	if raw := rawRecord(t, f, "web"); raw != nil {
		t.Fatalf("a refused create stored %s", raw)
	}

	// A write with no writer over a held record is refused.
	api := writers["api"]
	if _, err := st.create(as(api), record(t, f, "web")); err != nil {
		t.Fatal(err)
	}
	before := rawRecord(t, f, "web")
	cur, err := st.load(bare, "stop", "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	next := *cur.svc
	next.State = StateStopped
	_, err = st.swap(bare, "stop", cur, &next)
	wantRefused(t, err, writerclass.OpUpdate, "web", api, writerclass.Record{})
	wantRefused(t, st.remove(bare, "undeploy", cur), writerclass.OpDelete, "web", api, writerclass.Record{})
	// A writer whose record is invalid is no writer.
	bad := writerclass.Record{Class: writerclass.ClassAPI, Owner: writerclass.OwnerReference{Kind: "service", Name: "x"}}
	_, err = st.swap(as(bad), "stop", cur, &next)
	if !errors.Is(err, ErrConflict) || !errors.Is(err, writerclass.ErrRefused) {
		t.Fatalf("swap by an invalid writer = %v, want refused", err)
	}
	if after := rawRecord(t, f, "web"); !bytes.Equal(before, after) {
		t.Fatalf("record changed by a writer with no class:\n%s\n%s", before, after)
	}

	// A record stored before writer classes holds none: every class write
	// to it is refused, and only a platform status write passes.
	legacy, err := json.Marshal(record(t, f, "old"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.guard.Create(bare, serviceKey("acme", "old"), legacy); err != nil || !ok {
		t.Fatalf("seed the legacy record = %v, %v", ok, err)
	}
	old, err := st.load(bare, "stop", "acme", "old")
	if err != nil {
		t.Fatal(err)
	}
	stopped := *old.svc
	stopped.State = StateStopped
	_, err = st.swap(as(api), "stop", old, &stopped)
	wantRefused(t, err, writerclass.OpUpdate, "old", writerclass.Record{}, api)
	wantRefused(t, st.remove(as(api), "undeploy", old), writerclass.OpDelete, "old", writerclass.Record{}, api)
	if after := rawRecord(t, f, "old"); !bytes.Equal(legacy, after) {
		t.Fatalf("legacy record changed by a refused writer:\n%s\n%s", legacy, after)
	}
}

func TestPlane_StatusWriteKeepsClass(t *testing.T) {
	f := newFixture(t)
	descriptor := writers["descriptor"]
	m := validManifest()
	svc, err := f.plane.Deploy(as(descriptor), "acme", f.sign(t, m))
	if err != nil {
		t.Fatalf("deploy as the descriptor class = %v", err)
	}
	if svc.Writer != descriptor {
		t.Fatalf("deployed writer = %+v, want %+v", svc.Writer, descriptor)
	}
	wantWriter := func(step string) *Service {
		t.Helper()
		got, err := f.plane.Get(context.Background(), "acme", "web")
		if err != nil {
			t.Fatalf("%s: get = %v", step, err)
		}
		if got.Writer != descriptor {
			t.Fatalf("%s: writer = %+v, want %+v kept", step, got.Writer, descriptor)
		}
		return got
	}

	// Status writes carry no writer and keep the service's class.
	halted, err := f.plane.MarkHalted(context.Background(), "acme", "web", "the instance exited")
	if err != nil {
		t.Fatalf("MarkHalted = %v", err)
	}
	if halted.State != StateHalted {
		t.Fatalf("MarkHalted state = %s, want halted", halted.State)
	}
	wantWriter("MarkHalted")
	if _, err := f.plane.Recover(context.Background()); err != nil {
		t.Fatalf("Recover = %v", err)
	}
	wantWriter("Recover")

	// A verb of another class is refused and changes nothing.
	before := rawRecord(t, f, "web")
	_, err = f.plane.Resume(callertest.APIContext(), "acme", "web")
	wantRefused(t, err, writerclass.OpUpdate, "web", descriptor, writers["api"])
	wantRefused(t, f.plane.Undeploy(callertest.APIContext(), "acme", "web"), writerclass.OpUpdate, "web", descriptor, writers["api"])
	if after := rawRecord(t, f, "web"); !bytes.Equal(before, after) {
		t.Fatalf("record changed by a refused verb:\n%s\n%s", before, after)
	}

	// The holding class runs its verbs, and the renewal those verbs leave
	// behind keeps the class too.
	if _, err := f.plane.Resume(as(descriptor), "acme", "web"); err != nil {
		t.Fatalf("Resume as the descriptor class = %v", err)
	}
	wantWriter("Resume")
	if _, err := f.plane.RenewNames(context.Background()); err != nil {
		t.Fatalf("RenewNames = %v", err)
	}
	wantWriter("RenewNames")
}
