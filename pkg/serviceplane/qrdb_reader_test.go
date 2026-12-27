package serviceplane

import (
	"context"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// brokenKV answers every read with err, so the reader's error paths show.
type brokenKV struct {
	mapKV
	err error
}

func (b brokenKV) Get(context.Context, string, ...transport.ReadOption) ([]byte, error) {
	return nil, b.err
}

func (b brokenKV) Scan(context.Context, string, ...transport.ReadOption) (map[string][]byte, error) {
	return nil, b.err
}

func TestQRDBReader_DeleteDropsTheKey(t *testing.T) {
	kv := mapKV{"k": []byte("v")}
	r := qrdbReader{kv: kv}
	if err := r.Delete(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, ok := kv["k"]; ok {
		t.Fatal("the key survived Delete")
	}
	if got, err := r.Get(ctx, "k"); err != nil || got != nil {
		t.Fatalf("a deleted key = %q, %v; want absent", got, err)
	}
}

func TestQRDBReader_AReadFailureIsReturned(t *testing.T) {
	boom := errors.New("raft unavailable")
	r := qrdbReader{kv: brokenKV{mapKV: mapKV{}, err: boom}}
	if _, err := r.Get(ctx, "k"); !errors.Is(err, boom) {
		t.Fatalf("Get = %v, want the read failure, not absent", err)
	}
	if err := r.Scan(ctx, "p/", func(string, []byte) error { return nil }); !errors.Is(err, boom) {
		t.Fatalf("Scan = %v, want the read failure", err)
	}
}

func TestQRDBReader_ScanStopsAtTheVisitorsError(t *testing.T) {
	r := qrdbReader{kv: mapKV{"p/a": nil, "p/b": nil, "p/c": nil}}
	stop := errors.New("stop")
	var seen []string
	err := r.Scan(ctx, "p/", func(k string, _ []byte) error {
		seen = append(seen, k)
		return stop
	})
	if !errors.Is(err, stop) || len(seen) != 1 || seen[0] != "p/a" {
		t.Fatalf("Scan = %v after %v, want it to stop at the first key", err, seen)
	}
}
