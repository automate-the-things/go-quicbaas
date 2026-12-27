package service

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The keys of the launch store, written out: a node that starts a new version
// must find the records the version before it wrote, so none may change.
const (
	storedLogKey      = "__sys:attest/measurement-log/node-a"
	storedBindingsKey = "__sys:attest/measurement-log/node-a/launch-bindings"
	storedManifestKey = "__sys:attest-t/acme/manifest/current"
)

// launchHost is a host with a TPM whose measured launches the Verifier's
// records in verifier admit, up to two launches of spec.
type launchHost struct {
	verifier *attestationtest.MemoryStore
	cfg      MeasuredLaunchConfig
	spec     *orchestration.ContainerSpec
}

func newLaunchHost(t *testing.T, ctx context.Context) *launchHost {
	t.Helper()
	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	h := &launchHost{
		verifier: attestationtest.NewMemoryStore(),
		cfg: MeasuredLaunchConfig{
			TPM:      &extendingTPM{ak: ak},
			Runtime:  startingRuntime{},
			Unsigned: orchestration.UnsignedImageGrants{"acme/dev": "TICKET-7"},
			Node:     "node-a",
		},
		spec: &orchestration.ContainerSpec{
			Image:           "registry.example.com/team/app@" + imageTestDigest,
			TrustLevel:      orchestration.TrustLevelMeasured,
			TrustLabel:      "dev",
			ReferenceValues: "golden",
			Command:         []string{"/app", "serve"},
		},
	}
	policy, err := orchestration.LaunchPolicyOf(h.spec)
	if err != nil {
		t.Fatal(err)
	}
	policy.AllowUnsigned = "TICKET-7"
	granted, err := orchestration.LaunchMeasurementUnder(h.spec, policy)
	if err != nil {
		t.Fatal(err)
	}
	scratch := &extendingTPM{}
	var launches [][]byte
	for range 2 {
		if err := scratch.ExtendPCR(orchestration.MeasurementPCRDefault, "sha256", granted); err != nil {
			t.Fatal(err)
		}
		launches = append(launches, scratch.value(orchestration.MeasurementPCRDefault))
	}
	trustHost(t, ctx, h.verifier, akRoot, launches)
	return h
}

// start returns the measured-launch runtime of a node agent that starts on
// the host with launches as its launch store.
func (h *launchHost) start(t *testing.T, launches *LaunchStore) *orchestration.TPMAttestingRuntime {
	t.Helper()
	rt, err := NewMeasuredLaunchRuntime(h.verifier, launches, h.cfg, quietLogger{})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

// putManifest endorses a manifest signer in the Verifier's store and stores
// version 1 of the tenant's manifest in launches.
func (h *launchHost) putManifest(t *testing.T, ctx context.Context, launches *LaunchStore) {
	t.Helper()
	ca, err := attestationtest.NewAuthority("Cluster Manifest CA")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewAttestationService(nil, nil, WithAttestationStore(h.verifier))
	if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "manifests", Kind: EndorsementManifestSigner, CertificatePEM: ca.CertificatePEM()}); err != nil {
		t.Fatalf("PutEndorsement: %v", err)
	}
	manifests, err := NewClusterManifests(h.verifier, launches)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifests.Put(ctx, signManifest(t, ca, 1, Release{Service: "app", Image: "registry.example.com/team/app", Digest: imageTestDigest})); err != nil {
		t.Fatalf("Put manifest: %v", err)
	}
}

func storedKeys(t *testing.T, store *attestationtest.MemoryStore) []string {
	t.Helper()
	records, err := store.Scan(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(records))
	for key := range records {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// TestLaunchStore_HoldsNoVerifierRecord launches and attests a container and
// stores a manifest: the launch store then holds the node's log, its launch
// bindings and the manifest and nothing else, and the Verifier's store holds
// none of them.
func TestLaunchStore_HoldsNoVerifierRecord(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	host := newLaunchHost(t, ctx)
	records := attestationtest.NewMemoryStore()
	launches := newLaunchStore(records)

	host.putManifest(t, ctx, launches)
	rt := host.start(t, launches)
	id, err := rt.Run(ctx, host.spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := NewRuntimeContainerAttestor(rt).AttestContainer(ctx, &AttestContainerRequest{
		ContainerID: id, Image: host.spec.Image, TrustLevel: "measured", TrustLabel: "dev", ReferenceValues: "golden",
	}); err != nil {
		t.Fatalf("AttestContainer: %v", err)
	}

	want := []string{storedManifestKey, storedLogKey, storedBindingsKey}
	slices.Sort(want)
	if got := storedKeys(t, records); !slices.Equal(got, want) {
		t.Fatalf("the launch store holds %q, want only %q", got, want)
	}
	verifierKeys := storedKeys(t, host.verifier)
	if len(verifierKeys) == 0 {
		t.Fatal("the Verifier's store must hold the endorsements and reference values")
	}
	for _, key := range verifierKeys {
		if strings.Contains(key, measurementLogSegment) || strings.Contains(key, clusterManifestSegment) {
			t.Errorf("the Verifier's store holds the launch record %q", key)
		}
	}
}

// TestLaunchStore_KeepsTheRecordsOfTheVersionBefore starts a node over the
// records a node left under the keys of the version before: it attests the
// container that still runs, continues the log and reads the manifest.
func TestLaunchStore_KeepsTheRecordsOfTheVersionBefore(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	host := newLaunchHost(t, ctx)
	before := attestationtest.NewMemoryStore()
	host.putManifest(t, ctx, newLaunchStore(before))
	id, err := host.start(t, newLaunchStore(before)).Run(ctx, host.spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	after := attestationtest.NewMemoryStore()
	for _, key := range []string{storedLogKey, storedBindingsKey, storedManifestKey} {
		record, found, err := before.Get(ctx, key)
		if err != nil || !found {
			t.Fatalf("no record under %q: %v", key, err)
		}
		if err := after.Put(ctx, key, record); err != nil {
			t.Fatal(err)
		}
	}
	launches := newLaunchStore(after)
	restarted := host.start(t, launches)

	want, err := orchestration.ContainerConfigDigest(host.spec)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewRuntimeContainerAttestor(restarted).AttestContainer(ctx, &AttestContainerRequest{
		ContainerID: id, Image: host.spec.Image, TrustLevel: "measured", TrustLabel: "dev", ReferenceValues: "golden",
	})
	if err != nil {
		t.Fatalf("AttestContainer after the restart: %v", err)
	}
	if !resp.Measured || resp.ConfigDigest != want {
		t.Fatalf("Measured = %v, ConfigDigest = %q; want the launched configuration's %q", resp.Measured, resp.ConfigDigest, want)
	}
	if _, err := restarted.Run(ctx, host.spec); err != nil {
		t.Fatalf("Run after the restart: %v", err)
	}
	logs, err := NewMeasurementLogStore(launches, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := logs.LoadMeasurementLog(ctx); err != nil || len(entries) != 3 {
		t.Fatalf("the restarted node must continue the log (anchor and two launches): %d entries, %v", len(entries), err)
	}
	manifests, err := NewClusterManifests(host.verifier, launches)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := manifests.Current(ctx); err != nil || m.Version != 1 {
		t.Fatalf("Current after the restart: %+v, %v", m, err)
	}
}

// memoryTransport is a qrdb transport over a memory store, without the
// conditional writes.
type memoryTransport struct {
	*svcBoostMockTransport
	records *attestationtest.MemoryStore
}

func (m *memoryTransport) Put(ctx context.Context, key string, value []byte, _ ...qrdbtransport.WriteOption) error {
	return m.records.Put(ctx, key, value)
}

func (m *memoryTransport) Get(ctx context.Context, key string, _ ...qrdbtransport.ReadOption) ([]byte, error) {
	value, found, err := m.records.Get(ctx, key)
	if err == nil && !found {
		return nil, &qrdbtransport.KeyNotFoundError{Key: key}
	}
	return value, err
}

// guardedTransport is memoryTransport with the conditional writes.
type guardedTransport struct{ *memoryTransport }

func (g *guardedTransport) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	return g.records.PutIfAbsent(ctx, key, value)
}

func (g *guardedTransport) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	return g.records.CompareAndSwap(ctx, key, expected, next)
}

func (g *guardedTransport) CompareAndDelete(context.Context, string, []byte) (bool, error) {
	return false, stderrors.New("the launch store deletes nothing")
}

var _ qrdbtransport.GuardedKVClient = (*guardedTransport)(nil)

// TestLaunchStore_QRDB checks the store over a qrdb client.
func TestLaunchStore_QRDB(t *testing.T) {
	ctx := context.Background()
	over := func(t *testing.T, tr qrdbtransport.Transport) *LaunchStore {
		t.Helper()
		client, err := qrdbsdk.NewClient(tr)
		if err != nil {
			t.Fatal(err)
		}
		return NewLaunchStore(func() (*qrdbsdk.Client, error) { return client, nil })
	}
	memory := func() *memoryTransport {
		return &memoryTransport{svcBoostMockTransport: &svcBoostMockTransport{}, records: attestationtest.NewMemoryStore()}
	}

	t.Run("ConditionalWrites", func(t *testing.T) {
		kv := over(t, &guardedTransport{memory()}).kv
		if _, found, err := kv.Get(ctx, "k"); err != nil || found {
			t.Fatalf("a missing record is not an error: found %v, %v", found, err)
		}
		for i, want := range []bool{true, false} {
			if stored, err := kv.PutIfAbsent(ctx, "k", []byte("one")); err != nil || stored != want {
				t.Fatalf("PutIfAbsent %d = %v, %v; want %v", i, stored, err, want)
			}
		}
		if swapped, err := kv.CompareAndSwap(ctx, "k", []byte("other"), []byte("two")); err != nil || swapped {
			t.Fatalf("a swap against another value = %v, %v", swapped, err)
		}
		if swapped, err := kv.CompareAndSwap(ctx, "k", []byte("one"), []byte("two")); err != nil || !swapped {
			t.Fatalf("CompareAndSwap = %v, %v", swapped, err)
		}
		if err := kv.Put(ctx, "k", []byte("three")); err != nil {
			t.Fatal(err)
		}
		if value, found, err := kv.Get(ctx, "k"); err != nil || !found || string(value) != "three" {
			t.Fatalf("Get = %q, %v, %v", value, found, err)
		}
	})

	t.Run("TransportWithoutConditionalWritesIsRefused", func(t *testing.T) {
		plain := memory()
		kv := over(t, plain).kv
		if stored, err := kv.PutIfAbsent(ctx, "k", []byte("one")); err == nil || stored {
			t.Fatalf("PutIfAbsent = %v, %v", stored, err)
		}
		if swapped, err := kv.CompareAndSwap(ctx, "k", nil, []byte("one")); err == nil || swapped {
			t.Fatalf("CompareAndSwap = %v, %v", swapped, err)
		}
		if keys := storedKeys(t, plain.records); len(keys) != 0 {
			t.Fatalf("a refused conditional write stored %q", keys)
		}
	})

	t.Run("ReadErrorIsNotAMissingRecord", func(t *testing.T) {
		tr := memory()
		tr.records.Fail = stderrors.New("store down")
		if _, found, err := over(t, tr).kv.Get(ctx, "k"); err == nil || found {
			t.Fatalf("Get = %v, %v; want the store's error", found, err)
		}
	})

	t.Run("NoClient", func(t *testing.T) {
		down := stderrors.New("no client")
		kv := NewLaunchStore(func() (*qrdbsdk.Client, error) { return nil, down }).kv
		if _, _, err := kv.Get(ctx, "k"); !stderrors.Is(err, down) {
			t.Errorf("Get: %v", err)
		}
		if err := kv.Put(ctx, "k", nil); !stderrors.Is(err, down) {
			t.Errorf("Put: %v", err)
		}
		if _, err := kv.PutIfAbsent(ctx, "k", nil); !stderrors.Is(err, down) {
			t.Errorf("PutIfAbsent: %v", err)
		}
		if _, err := kv.CompareAndSwap(ctx, "k", nil, nil); !stderrors.Is(err, down) {
			t.Errorf("CompareAndSwap: %v", err)
		}
	})
}
