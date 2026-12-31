package service

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"sync"
	"testing"

	"github.com/google/go-tpm/tpm2"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// extendingTPM is a HostTPM whose sha256 PCRs extend as a TPM's do.
type extendingTPM struct {
	orchestration.HostTPM
	mu   sync.Mutex
	pcrs map[int][]byte
	ak   *attestationtest.AttestationKey
}

func (f *extendingTPM) value(pcr int) []byte {
	if v, ok := f.pcrs[pcr]; ok {
		return v
	}
	return make([]byte, sha256.Size)
}

func (f *extendingTPM) ReadPCRs(list []uint) ([]xkmssdk.PCRBank, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bank := xkmssdk.PCRBank{Algorithm: "sha256"}
	for _, i := range list {
		bank.PCRs = append(bank.PCRs, xkmssdk.PCR{ID: int32(i), Value: append([]byte(nil), f.value(int(i))...)})
	}
	return []xkmssdk.PCRBank{bank}, nil
}

// Quote signs the SHA-256 values of pcrs with the test attestation key, as
// TPM2_Quote does: a measured launch starts only after a verified host
// appraisal, so the fixture host must produce real evidence.
func (f *extendingTPM) Quote(pcrs []uint, nonce []byte) (xkmssdk.Quote, error) {
	f.mu.Lock()
	values := make(map[uint32][]byte, len(pcrs))
	for _, i := range pcrs {
		values[uint32(i)] = append([]byte(nil), f.value(int(i))...)
	}
	f.mu.Unlock()
	quote, err := attestationtest.SignQuote(f.ak, values, nonce)
	if err != nil {
		return xkmssdk.Quote{}, err
	}
	return xkmssdk.Quote{Quoted: quote.Attest, Signature: quote.Signature, Nonce: nonce}, nil
}

func (f *extendingTPM) IAKCertificate() (*x509.Certificate, error) {
	return f.ak.Certificate, nil
}

func (f *extendingTPM) IAKAttributes() (*xkmssdk.KeyAttributes, error) {
	return &xkmssdk.KeyAttributes{TPMAttributes: &xkmssdk.TPMAttributes{HashAlg: tpm2.TPMAlgSHA256}}, nil
}

// trustHost stores the attestation key root and reference values "golden"
// admitting PCR 7 = zero and every value in launches for PCR 16.
func trustHost(t *testing.T, ctx context.Context, store AttestationStore, akRoot *attestationtest.Authority, launches [][]byte) {
	t.Helper()
	svc := NewAttestationService(nil, nil, WithAttestationStore(store))
	rvCA, err := attestationtest.NewAuthority("Reference Value CA")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "ak-ca", Kind: EndorsementAKRoot, CertificatePEM: akRoot.CertificatePEM()}); err != nil {
		t.Fatalf("PutEndorsement ak-root: %v", err)
	}
	if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "rv-ca", Kind: EndorsementReferenceSigner, CertificatePEM: rvCA.CertificatePEM()}); err != nil {
		t.Fatalf("PutEndorsement reference-signer: %v", err)
	}
	digests := []attestationtest.PCRDigest{{Index: 7, Hash: crypto.SHA256, Value: make([]byte, sha256.Size)}}
	for _, value := range launches {
		digests = append(digests, attestationtest.PCRDigest{Index: uint32(orchestration.MeasurementPCRDefault), Hash: crypto.SHA256, Value: value})
	}
	signerCert, signerKey, err := attestationtest.SignerUnder(rvCA)
	if err != nil {
		t.Fatal(err)
	}
	corim, err := attestationtest.SignCoRIMDigests(digests, signerKey, []*x509.Certificate{signerCert})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutReferenceValues(ctx, &PutReferenceValuesRequest{Name: "golden", SignedCoRIM: corim}); err != nil {
		t.Fatalf("PutReferenceValues: %v", err)
	}
}

func (f *extendingTPM) ExtendPCR(pcr int, _ string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	digest := sha256.Sum256(data)
	next := sha256.Sum256(append(append([]byte(nil), f.value(pcr)...), digest[:]...))
	if f.pcrs == nil {
		f.pcrs = map[int][]byte{}
	}
	f.pcrs[pcr] = next[:]
	return nil
}

// startingRuntime is a ContainerRuntime that starts every container.
type startingRuntime struct{ orchestration.ContainerRuntime }

func (startingRuntime) Run(context.Context, *orchestration.ContainerSpec) (string, error) {
	return "c1", nil
}

// IsRunning reports the launched container running: a measured container
// that is not running is not attested.
func (startingRuntime) IsRunning(context.Context, string) (bool, error) {
	return true, nil
}

// TestMeasuredLaunchRuntime_PersistsTheLog proves the measured-launch
// runtime writes the node measurement log, the audited allow-unsigned grant
// included, to the launch store and restores it on restart.
func TestMeasuredLaunchRuntime_PersistsTheLog(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	store := attestationtest.NewMemoryStore()
	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	tpm := &extendingTPM{ak: ak}
	cfg := MeasuredLaunchConfig{
		TPM:      tpm,
		Runtime:  startingRuntime{},
		Unsigned: orchestration.UnsignedImageGrants{"acme/dev": "TICKET-7"},
		Node:     "node-a",
	}
	spec := &orchestration.ContainerSpec{
		Image:           "registry.example.com/team/app@" + imageTestDigest,
		TrustLevel:      orchestration.TrustLevelMeasured,
		TrustLabel:      "dev",
		ReferenceValues: "golden",
	}
	// The launch register after the first launch and after the restarted
	// one, each the measurement under the granted policy.
	policy, err := orchestration.LaunchPolicyOf(spec)
	if err != nil {
		t.Fatal(err)
	}
	policy.AllowUnsigned = "TICKET-7"
	granted, err := orchestration.LaunchMeasurementUnder(spec, policy)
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
	trustHost(t, ctx, store, akRoot, launches)

	rt, err := NewMeasuredLaunchRuntime(store, newLaunchStore(store), cfg, quietLogger{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Run(ctx, spec); err != nil {
		t.Fatalf("Run: %v", err)
	}

	logs, err := NewMeasurementLogStore(newLaunchStore(store), "node-a")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := logs.LoadMeasurementLog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored[1].AllowUnsigned != "TICKET-7" {
		t.Fatalf("stored log = %+v", stored)
	}
	if err := orchestration.VerifyMeasurementLog(stored); err != nil {
		t.Fatalf("the stored log must verify after the round trip: %v", err)
	}

	restarted, err := NewMeasuredLaunchRuntime(store, newLaunchStore(store), cfg, quietLogger{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Run(ctx, spec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stored, _ = logs.LoadMeasurementLog(ctx); len(stored) != 3 {
		t.Fatalf("a restart on the same boot continues the log; stored %d entries", len(stored))
	}
	other, _ := NewMeasurementLogStore(newLaunchStore(store), "node-b")
	if entries, err := other.LoadMeasurementLog(ctx); err != nil || entries != nil {
		t.Fatalf("each node has its own record: %v, %v", entries, err)
	}
}

// TestRuntimeContainerAttestor_AttestsALaunchWithConfiguration checks that the
// service path attests a measured container launched with a command and
// environment, though the request carries only the image and trust metadata.
func TestRuntimeContainerAttestor_AttestsALaunchWithConfiguration(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	store := attestationtest.NewMemoryStore()
	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	cfg := MeasuredLaunchConfig{
		TPM:      &extendingTPM{ak: ak},
		Runtime:  startingRuntime{},
		Unsigned: orchestration.UnsignedImageGrants{"acme/dev": "TICKET-7"},
		Node:     "node-a",
	}
	spec := &orchestration.ContainerSpec{
		Image:           "registry.example.com/team/app@" + imageTestDigest,
		TrustLevel:      orchestration.TrustLevelMeasured,
		TrustLabel:      "dev",
		ReferenceValues: "golden",
		Env:             map[string]string{"MODE": "prod"},
		Command:         []string{"/app", "serve"},
	}
	policy, err := orchestration.LaunchPolicyOf(spec)
	if err != nil {
		t.Fatal(err)
	}
	policy.AllowUnsigned = "TICKET-7"
	granted, err := orchestration.LaunchMeasurementUnder(spec, policy)
	if err != nil {
		t.Fatal(err)
	}
	scratch := &extendingTPM{}
	if err := scratch.ExtendPCR(orchestration.MeasurementPCRDefault, "sha256", granted); err != nil {
		t.Fatal(err)
	}
	trustHost(t, ctx, store, akRoot, [][]byte{scratch.value(orchestration.MeasurementPCRDefault)})

	rt, err := NewMeasuredLaunchRuntime(store, newLaunchStore(store), cfg, quietLogger{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := rt.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	resp, err := NewRuntimeContainerAttestor(rt).AttestContainer(ctx, &AttestContainerRequest{
		ContainerID:     id,
		Image:           spec.Image,
		TrustLevel:      "measured",
		TrustLabel:      "dev",
		ReferenceValues: "golden",
	})
	if err != nil {
		t.Fatalf("AttestContainer: %v", err)
	}
	want, err := orchestration.ContainerConfigDigest(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Measured || resp.ConfigDigest != want {
		t.Fatalf("Measured = %v, ConfigDigest = %q; want true and the launched configuration's %q", resp.Measured, resp.ConfigDigest, want)
	}
}

func TestNewMeasurementLogStore_Config(t *testing.T) {
	if _, err := NewMeasurementLogStore(nil, "n"); err != ErrMeasurementLogStoreConfig {
		t.Fatalf("nil store: %v", err)
	}
	if _, err := NewMeasurementLogStore(newLaunchStore(attestationtest.NewMemoryStore()), ""); err != ErrMeasurementLogStoreConfig {
		t.Fatalf("no node: %v", err)
	}
}

// TestMeasurementLogStore_LaunchBindingsRoundTrip checks that a node's launch
// bindings are stored next to its log, apart from the log and other nodes.
func TestMeasurementLogStore_LaunchBindingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := attestationtest.NewMemoryStore()
	logs, err := NewMeasurementLogStore(newLaunchStore(store), "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := logs.LoadLaunchBindings(ctx); err != nil || got != nil {
		t.Fatalf("no bindings stored yet: %v, %v", got, err)
	}
	want := map[string]string{"c1": "sha256:aa", "c2": "sha256:bb"}
	if err := logs.SaveLaunchBindings(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := logs.LoadLaunchBindings(ctx)
	if err != nil || len(got) != 2 || got["c1"] != "sha256:aa" || got["c2"] != "sha256:bb" {
		t.Fatalf("LoadLaunchBindings = %v, %v; want %v", got, err, want)
	}
	if entries, err := logs.LoadMeasurementLog(ctx); err != nil || entries != nil {
		t.Fatalf("the bindings must not overwrite the log record: %v, %v", entries, err)
	}
	other, _ := NewMeasurementLogStore(newLaunchStore(store), "node-b")
	if got, err := other.LoadLaunchBindings(ctx); err != nil || got != nil {
		t.Fatalf("each node has its own bindings: %v, %v", got, err)
	}
	if err := store.Put(ctx, logs.key+launchBindingsSuffix, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	if _, err := logs.LoadLaunchBindings(ctx); err == nil {
		t.Fatal("a binding record that does not decode must be an error")
	}
}
