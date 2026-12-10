package fleet

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-tpm/tpm2"
	xkmstpm2 "github.com/jeremyhahn/go-xkms/pkg/tpm2"
	"github.com/jeremyhahn/go-xkms/pkg/types"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
)

// measuredLaunchDigest pins the worker image: a measured launch refuses a
// tag that is not pinned by digest.
var measuredLaunchDigest = "sha256:" + strings.Repeat("ab", sha256.Size)

// measuredLaunchTPM is a HostTPM whose sha256 PCRs extend as a TPM's do and
// whose quotes are signed by a test attestation key, so the host appraisal
// the measured launch runs before its extend gets evidence that parses.
type measuredLaunchTPM struct {
	mu      sync.Mutex
	pcrs    map[int][]byte
	ak      *attestationtest.AttestationKey
	extends int
}

func (f *measuredLaunchTPM) value(pcr int) []byte {
	if v, ok := f.pcrs[pcr]; ok {
		return v
	}
	return make([]byte, sha256.Size)
}

func (f *measuredLaunchTPM) Quote(pcrs []uint, nonce []byte) (xkmstpm2.Quote, error) {
	f.mu.Lock()
	values := make(map[uint32][]byte, len(pcrs))
	for _, i := range pcrs {
		values[uint32(i)] = append([]byte(nil), f.value(int(i))...)
	}
	f.mu.Unlock()
	quote, err := attestationtest.SignQuote(f.ak, values, nonce)
	if err != nil {
		return xkmstpm2.Quote{}, err
	}
	return xkmstpm2.Quote{Quoted: quote.Attest, Signature: quote.Signature, Nonce: nonce}, nil
}

func (f *measuredLaunchTPM) ReadPCRs(list []uint) ([]xkmstpm2.PCRBank, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bank := xkmstpm2.PCRBank{Algorithm: "sha256"}
	for _, i := range list {
		bank.PCRs = append(bank.PCRs, xkmstpm2.PCR{ID: int32(i), Value: append([]byte(nil), f.value(int(i))...)})
	}
	return []xkmstpm2.PCRBank{bank}, nil
}

func (f *measuredLaunchTPM) ExtendPCR(pcr int, _ string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extends++
	digest := sha256.Sum256(data)
	next := sha256.Sum256(append(append([]byte(nil), f.value(pcr)...), digest[:]...))
	if f.pcrs == nil {
		f.pcrs = map[int][]byte{}
	}
	f.pcrs[pcr] = next[:]
	return nil
}

func (f *measuredLaunchTPM) IAKCertificate() (*x509.Certificate, error) {
	return f.ak.Certificate, nil
}

func (f *measuredLaunchTPM) IAKAttributes() (*types.KeyAttributes, error) {
	return &types.KeyAttributes{TPMAttributes: &types.TPMAttributes{HashAlg: tpm2.TPMAlgSHA256}}, nil
}

func (f *measuredLaunchTPM) extendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.extends
}

// verifiedHost appraises every host as verified: the appraisal itself is
// pkg/service's concern; this test checks the fleet spawn reaches it.
type verifiedHost struct{}

func (verifiedHost) ReferencePCRs(context.Context, string, crypto.Hash) ([]uint32, error) {
	return []uint32{7}, nil
}

func (verifiedHost) AppraiseHost(context.Context, *orchestration.HostEvidence) (*orchestration.HostAppraisal, error) {
	return &orchestration.HostAppraisal{Verified: true}, nil
}

type acceptingImages struct{}

func (acceptingImages) VerifyImageSignature(context.Context, *orchestration.ImageSignature) error {
	return nil
}

type acceptingProvenance struct{}

func (acceptingProvenance) VerifyImageProvenance(context.Context, *orchestration.ContainerSpec) error {
	return nil
}

type listingRelease struct{}

func (listingRelease) CheckRelease(context.Context, *orchestration.ContainerSpec) error {
	return nil
}

// grantingUnsigned admits the unsigned test worker under a named grant: the
// sandbox spawn path carries no image signature of its own.
type grantingUnsigned struct{}

func (grantingUnsigned) AllowUnsigned(context.Context, *orchestration.ContainerSpec) (string, bool) {
	return "tenant-1/fleet-worker", true
}

// TestRuntime_MeasuredLaunch_SandboxedSpawnExtendsTheTPM drives a sandboxed
// fleet spawn at the measured trust level through a TPMAttestingRuntime, as
// the embedded fleet node wires the service's measured-launch runtime: the
// launch extends the TPM once and records one measurement-log entry.
func TestRuntime_MeasuredLaunch_SandboxedSpawnExtendsTheTPM(t *testing.T) {
	t.Parallel()

	akRoot, err := attestationtest.NewAuthority("AK CA")
	if err != nil {
		t.Fatal(err)
	}
	ak, err := attestationtest.IssueAttestationKey(akRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	tpm := &measuredLaunchTPM{ak: ak}

	engine := &streamJSONContainer{containerID: "quicbaas-agent-measured"}
	measured, err := orchestration.NewTPMAttestingRuntime(engine, tpm, verifiedHost{}, &testLogger{t: t},
		orchestration.WithImageVerifier(acceptingImages{}),
		orchestration.WithProvenanceVerifier(acceptingProvenance{}),
		orchestration.WithClusterManifest(listingRelease{}),
		orchestration.WithUnsignedImagePolicy(grantingUnsigned{}))
	if err != nil {
		t.Fatalf("NewTPMAttestingRuntime: %v", err)
	}

	root := t.TempDir()
	workDir := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	backend := orchestration.NewACPBackend(orchestration.ACPBackendConfig{
		Command:      "claude",
		Args:         []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"},
		DefaultModel: "claude-opus-5",
		CLIMode:      true,
	})
	runtime, err := NewRuntime(RuntimeConfig{
		Backends:         map[string]orchestration.AgentBackend{"claude": backend},
		SandboxPolicy:    orchestration.SandboxPolicyRequired,
		ContainerRuntime: measured,
		ImageMap:         map[string]string{"claude": "quicbaas-software-factory-worker@" + measuredLaunchDigest},
		Logger:           &testLogger{t: t},
		MountPolicy:      &orchestration.MountPolicy{AllowedRoots: []string{root}},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	sess, err := runtime.Spawn(t.Context(), "tenant-1", nil, "claude", &orchestration.SpawnRequest{
		ProjectID:       "proj-1",
		WorkDir:         workDir,
		Persistent:      true,
		TrustLevel:      orchestration.TrustLevelMeasured,
		TrustLabel:      "fleet-worker",
		ReferenceValues: "golden",
	})
	if err != nil {
		t.Fatalf("measured sandboxed spawn failed: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background(), "claude", sess.ID) })

	if sess.ContainerID != engine.containerID {
		t.Fatalf("Session.ContainerID = %q, want %q", sess.ContainerID, engine.containerID)
	}
	if specs := engine.launchedSpecs(); len(specs) != 1 {
		t.Fatalf("containers launched = %d, want 1", len(specs))
	}
	if got := tpm.extendCount(); got != 1 {
		t.Fatalf("TPM extends = %d, want 1: the sandboxed launch was not measured", got)
	}
	// The register's first use writes its reset-value anchor; the launch
	// itself is the one launch entry.
	launches := 0
	for _, e := range measured.MeasurementLog().Entries() {
		if e.Kind == orchestration.MeasurementLogLaunch {
			launches++
			if e.Image != "quicbaas-software-factory-worker@"+measuredLaunchDigest {
				t.Errorf("launch entry image = %q, want the mapped worker image", e.Image)
			}
		}
	}
	if launches != 1 {
		t.Fatalf("measurement log launch entries = %d, want 1", launches)
	}
}
