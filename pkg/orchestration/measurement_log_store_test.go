package orchestration

import (
	"bytes"
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

// memoryLogStore is a MeasurementLogStore that keeps the log as JSON, as a
// real store would, and can fail its saves.
type memoryLogStore struct {
	mu      sync.Mutex
	record  []byte
	saveErr error
	saves   int

	bindings []byte
	bindErr  error
}

func (s *memoryLogStore) LoadMeasurementLog(context.Context) ([]MeasurementLogEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.record == nil {
		return nil, nil
	}
	var entries []MeasurementLogEntry
	return entries, json.Unmarshal(s.record, &entries)
}

func (s *memoryLogStore) SaveMeasurementLog(_ context.Context, entries []MeasurementLogEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saves++
	record, err := json.Marshal(entries)
	s.record = record
	return err
}

func (s *memoryLogStore) LoadLaunchBindings(context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindings == nil {
		return nil, nil
	}
	var bindings map[string]string
	return bindings, json.Unmarshal(s.bindings, &bindings)
}

func (s *memoryLogStore) SaveLaunchBindings(_ context.Context, bindings map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindErr != nil {
		return s.bindErr
	}
	record, err := json.Marshal(bindings)
	s.bindings = record
	return err
}

func (s *memoryLogStore) stored(t *testing.T) []MeasurementLogEntry {
	t.Helper()
	entries, err := s.LoadMeasurementLog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// verifyingAppraiser verifies every host: these tests are about the stored
// log, and a measured launch now starts only after a verified host
// appraisal. The appraisal itself is tested with the real Verifier
// elsewhere.
type verifyingAppraiser struct{}

func (verifyingAppraiser) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return []uint32{7}, nil
}

func (verifyingAppraiser) AppraiseHost(context.Context, *HostEvidence) (*HostAppraisal, error) {
	return &HostAppraisal{Verified: true}, nil
}

func newStoredLogRuntime(t *testing.T, tpm *fakeHostTPM, store MeasurementLogStore) (*TPMAttestingRuntime, *recordingRuntime) {
	t.Helper()
	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	tpm.ak = ak
	base := &recordingRuntime{}
	rt, err := NewTPMAttestingRuntime(base, newBoundHostTPM(t, tpm), verifyingAppraiser{}, newContainerTestLogger(t),
		WithImageVerifier(acceptingImageVerifier{}), WithProvenanceVerifier(acceptingProvenanceVerifier{}),
		WithClusterManifest(listingManifest{}), WithMeasurementLogStore(store))
	if err != nil {
		t.Fatal(err)
	}
	return rt, base
}

// replaysTPM fails the test unless entries replay to the PCR tpm holds.
func replaysTPM(t *testing.T, entries []MeasurementLogEntry, tpm *fakeHostTPM) {
	t.Helper()
	got, err := ReplayMeasurementLog(entries, MeasurementPCRDefault, DefaultMeasurementBank)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if want := tpm.pcr(uint32(MeasurementPCRDefault)); !bytes.Equal(got, want) {
		t.Fatalf("the log replays to %x, the TPM holds %x", got, want)
	}
}

func TestMeasurementLogStore_RestartKeepsTheLog(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	for _, label := range []string{"a", "b"} {
		if _, err := rt.Run(ctx, measuredTestSpec(label)); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	if stored := store.stored(t); len(stored) != 3 {
		t.Fatalf("the store holds %d entries, want the anchor and two launches", len(stored))
	}

	// A restarted agent on the same boot continues the stored log.
	restarted, _ := newStoredLogRuntime(t, tpm, store)
	if _, err := restarted.Run(ctx, measuredTestSpec("c")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := restarted.log.Entries()
	if len(entries) != 4 || entries[3].Sequence != 3 || entries[3].TrustLabel != "c" {
		t.Fatalf("the restarted log = %+v", entries)
	}
	replaysTPM(t, entries, tpm)
	replaysTPM(t, store.stored(t), tpm)
}

func TestMeasurementLogStore_TransientReadRetriesRestore(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	id, err := rt.Run(ctx, configuredTestSpec("configured"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	stored := len(store.stored(t))

	restarted, _ := newStoredLogRuntime(t, tpm, store)
	tpm.mu.Lock()
	tpm.readErr = errors.New("transient TPM read failure")
	tpm.mu.Unlock()
	if err := restarted.restoreMeasurementLog(ctx); err == nil {
		t.Fatal("a restore that cannot read the TPM must return the error")
	}
	if restarted.logLoaded {
		t.Fatal("a failed read must leave the restore to be retried")
	}
	tpm.mu.Lock()
	tpm.readErr = nil
	tpm.mu.Unlock()
	if err := restarted.restoreMeasurementLog(ctx); err != nil {
		t.Fatalf("retried restore: %v", err)
	}
	if got := len(restarted.log.Entries()); got != stored {
		t.Fatalf("the restored log holds %d entries, want the stored %d", got, stored)
	}
	if _, ok := restarted.launchedConfig(id); !ok {
		t.Fatal("the retried restore must adopt the stored launch bindings")
	}
}

func TestMeasurementLogStore_AttestRestoresBeforeAnyLaunch(t *testing.T) {
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	if _, err := rt.Run(context.Background(), measuredTestSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	restarted, _ := newStoredLogRuntime(t, tpm, store)
	if err := restarted.restoreMeasurementLog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(restarted.log.Entries()); n != 2 {
		t.Fatalf("restored %d entries, want 2", n)
	}
}

func TestMeasurementLogStore_RebootDropsTheLog(t *testing.T) {
	ctx := context.Background()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, newFakeHostTPM(), store)
	if _, err := rt.Run(ctx, measuredTestSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// After a reboot the PCRs are reset: the stored log is from another boot.
	rebooted := newFakeHostTPM()
	rt, _ = newStoredLogRuntime(t, rebooted, store)
	if _, err := rt.Run(ctx, measuredTestSpec("b")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := rt.log.Entries()
	if len(entries) != 2 || entries[0].Kind != MeasurementLogAnchor || entries[1].TrustLabel != "b" {
		t.Fatalf("a log from an earlier boot must be dropped: %+v", entries)
	}
	replaysTPM(t, store.stored(t), rebooted)
}

func TestMeasurementLogStore_FailedSaveRefusesTheLaunch(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, base := newStoredLogRuntime(t, tpm, store)
	if _, err := rt.Run(ctx, measuredTestSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	store.saveErr = errors.New("qrdb unavailable")
	if _, err := rt.Run(ctx, measuredTestSpec("b")); err == nil {
		t.Fatal("a launch whose log entry was not stored must be refused")
	}
	if n := len(base.runSpecs); n != 1 {
		t.Fatalf("%d containers started, want only the first", n)
	}
	// The in-memory log still matches the PCR, so evidence replays.
	replaysTPM(t, rt.log.Entries(), tpm)

	// The stored log is behind the PCR; a restart drops it, and the register
	// is not at reset, so the next launch is refused until the next boot.
	store.saveErr = nil
	restarted, restartedBase := newStoredLogRuntime(t, tpm, store)
	_, err := restarted.Run(ctx, measuredTestSpec("c"))
	if !errors.Is(err, ErrMeasurementRegisterNotReset) {
		t.Fatalf("Run = %v, want ErrMeasurementRegisterNotReset", err)
	}
	if n := len(restarted.log.Entries()); n != 0 {
		t.Fatalf("a refused launch left %d log entries", n)
	}
	if n := len(restartedBase.runSpecs); n != 0 {
		t.Fatalf("%d containers started after the refused launch, want 0", n)
	}
	// The first runtime's log still matches the unchanged PCR.
	replaysTPM(t, rt.log.Entries(), tpm)
}

// TestMeasuredLaunch_AmbiguousEntryExtendsNothing: an entry the replay would
// refuse is refused before the extend, which cannot be undone: the register,
// the log and the stored log stay as they were, no container starts, and the
// next launch is measured.
func TestMeasuredLaunch_AmbiguousEntryExtendsNothing(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, base := newStoredLogRuntime(t, tpm, store)

	refused := func(label string, sequence uint64) {
		t.Helper()
		extends, saves, entries, runs := tpm.extendCalls, store.saves, len(rt.log.Entries()), len(base.runSpecs)
		_, err := rt.Run(ctx, measuredTestSpec(label))
		var logErr *MeasurementLogError
		if !errors.As(err, &logErr) {
			t.Fatalf("Run with label %q: expected *MeasurementLogError, got %v", label, err)
		}
		if logErr.Sequence != sequence || !strings.Contains(logErr.Reason, "trust_label") {
			t.Fatalf("refusal %q of entry %d must name trust_label of entry %d", logErr.Reason, logErr.Sequence, sequence)
		}
		if tpm.extendCalls != extends || store.saves != saves || len(rt.log.Entries()) != entries || len(base.runSpecs) != runs {
			t.Fatalf("a refused entry must extend, log, store and start nothing")
		}
	}

	refused("app\x00other", 1)
	if _, err := rt.Run(ctx, measuredTestSpec("app")); err != nil {
		t.Fatalf("Run after a refused entry: %v", err)
	}
	refused("app\nother", 2)
	replaysTPM(t, store.stored(t), tpm)
}

func TestMeasurementLogStore_TamperedLogIsDropped(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	if _, err := rt.Run(ctx, measuredTestSpec("a")); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := store.stored(t)
	entries[1].TrustLabel = "forged"
	store.record, _ = json.Marshal(entries)

	restarted, _ := newStoredLogRuntime(t, tpm, store)
	if err := restarted.restoreMeasurementLog(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(restarted.log.Entries()); n != 0 {
		t.Fatalf("a stored log whose chain does not verify must be dropped, restored %d entries", n)
	}
}

// configuredTestSpec is a measured launch with a command and environment,
// which an attest request does not carry.
func configuredTestSpec(label string) *ContainerSpec {
	spec := measuredTestSpec(label)
	spec.Env = map[string]string{"MODE": "prod"}
	spec.Command = []string{"/app", "serve"}
	return spec
}

// bareTestSpec is spec as an attest request carries it: the image and trust
// metadata, without the launch configuration.
func bareTestSpec(spec *ContainerSpec) *ContainerSpec {
	bare := *spec
	bare.Env = nil
	bare.Command = nil
	return &bare
}

// TestMeasurementLogStore_RestartAttestsTheLaunchedConfiguration checks that
// a container launched with a configuration before a same-boot restart is
// attested, after the restart and without a relaunch, with the
// configuration it was launched with.
func TestMeasurementLogStore_RestartAttestsTheLaunchedConfiguration(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	spec := configuredTestSpec("configured")
	id, err := rt.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want, err := ContainerConfigDigest(spec)
	if err != nil {
		t.Fatal(err)
	}

	restarted, base := newStoredLogRuntime(t, tpm, store)
	evidence, err := restarted.Attest(ctx, bareTestSpec(spec), id)
	if err != nil {
		t.Fatalf("Attest after a restart: the launched configuration must be restored: %v", err)
	}
	if evidence.ConfigDigest != want {
		t.Fatalf("ConfigDigest = %q, want the launched configuration's %q", evidence.ConfigDigest, want)
	}
	if !evidence.Measured || len(evidence.LaunchMeasurement) == 0 {
		t.Fatalf("the restored launch must be attested as measured: %+v", evidence)
	}
	if n := len(base.runSpecs); n != 0 {
		t.Fatalf("the restarted runtime launched %d containers, want none", n)
	}
}

// TestMeasurementLogStore_RebootDropsTheLaunchBindings checks that bindings
// stored on an earlier boot are not adopted with a dropped log.
func TestMeasurementLogStore_RebootDropsTheLaunchBindings(t *testing.T) {
	ctx := context.Background()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, newFakeHostTPM(), store)
	id, err := rt.Run(ctx, configuredTestSpec("configured"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rebooted, _ := newStoredLogRuntime(t, newFakeHostTPM(), store)
	if err := rebooted.restoreMeasurementLog(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := rebooted.launchedConfig(id); ok {
		t.Fatal("a launch binding from an earlier boot must be dropped with its log")
	}
}

// TestMeasurementLogStore_RemoveForgetsTheStoredBinding checks that removing
// a container launched before a restart forgets its stored binding, and
// keeps the others.
func TestMeasurementLogStore_RemoveForgetsTheStoredBinding(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	id, err := rt.Run(ctx, configuredTestSpec("configured"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	const other = "other-container"
	rt.rememberLaunch(ctx, other, &MeasurementLogEntry{Chain: "other-chain"})

	restarted, _ := newStoredLogRuntime(t, tpm, store)
	if err := restarted.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	again, _ := newStoredLogRuntime(t, tpm, store)
	if err := again.restoreMeasurementLog(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.launchedConfig(id); ok {
		t.Fatal("a removed container's binding must not be restored")
	}
	if _, ok := again.launchedConfig(other); !ok {
		t.Fatal("removing one container must keep the other's stored binding")
	}
}

// TestMeasurementLogStore_FailedBindingSaveKeepsTheLaunch checks that a
// failed binding write does not refuse a launch that already started: the
// binding stays in memory, and only a restart loses it.
func TestMeasurementLogStore_FailedBindingSaveKeepsTheLaunch(t *testing.T) {
	ctx := context.Background()
	store := &memoryLogStore{bindErr: errors.New("qrdb unavailable")}
	rt, _ := newStoredLogRuntime(t, newFakeHostTPM(), store)
	id, err := rt.Run(ctx, configuredTestSpec("configured"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, ok := rt.launchedConfig(id); !ok {
		t.Fatal("the binding must be kept in memory when its write fails")
	}
}

// TestMeasurementLogStore_BindingLoadErrorIsRetried checks that a failed
// binding load leaves the restore to the next call.
func TestMeasurementLogStore_BindingLoadErrorIsRetried(t *testing.T) {
	ctx := context.Background()
	tpm := newFakeHostTPM()
	store := &memoryLogStore{}
	rt, _ := newStoredLogRuntime(t, tpm, store)
	id, err := rt.Run(ctx, configuredTestSpec("configured"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	good := store.bindings
	store.bindings = []byte("{not json")
	restarted, _ := newStoredLogRuntime(t, tpm, store)
	if err := restarted.restoreMeasurementLog(ctx); err == nil {
		t.Fatal("a binding record that does not decode must fail the restore")
	}
	store.bindings = good
	if err := restarted.restoreMeasurementLog(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := restarted.launchedConfig(id); !ok {
		t.Fatal("the retried restore must adopt the stored binding")
	}
}
