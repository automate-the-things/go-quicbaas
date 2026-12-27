package service

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// quietLogger is an interfaces.Logger that drops what it is given.
type quietLogger struct{ interfaces.Logger }

func (quietLogger) Debug(string, ...any)                              {}
func (quietLogger) Debugf(string, ...interface{})                     {}
func (quietLogger) Info(string, ...any)                               {}
func (quietLogger) Infof(string, ...interface{})                      {}
func (quietLogger) Warn(string, ...any)                               {}
func (quietLogger) Warnf(string, ...interface{})                      {}
func (quietLogger) Error(string, ...any)                              {}
func (quietLogger) Errorf(string, ...interface{})                     {}
func (l quietLogger) WithField(string, interface{}) interfaces.Logger { return l }
func (l quietLogger) WithFields(map[string]interface{}) interfaces.Logger {
	return l
}
func (l quietLogger) WithError(error) interfaces.Logger { return l }

// untouchedTPM is a HostTPM that fails the test if a refused launch
// reaches it.
type untouchedTPM struct {
	orchestration.HostTPM
	t *testing.T
}

func (u untouchedTPM) ExtendPCR(int, string, []byte) error {
	u.t.Fatal("a refused launch must not extend a PCR")
	return nil
}

// unstartedRuntime is a ContainerRuntime that fails the test if a refused
// launch reaches it.
type unstartedRuntime struct {
	orchestration.ContainerRuntime
	t *testing.T
}

func (u unstartedRuntime) Run(context.Context, *orchestration.ContainerSpec) (string, error) {
	u.t.Fatal("a refused launch must not start a container")
	return "", nil
}

// TestNewMeasuredLaunchRuntime proves the production runtime is default
// deny with the Verifier's image verifier, provenance verifier and cluster
// manifest wired in.
func TestNewMeasuredLaunchRuntime(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	store := attestationtest.NewMemoryStore()
	launches := newLaunchStore(store)
	imageCA, err := attestationtest.NewAuthority("Image Signing CA")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewAttestationService(nil, nil, WithAttestationStore(store))
	if _, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "images", Kind: EndorsementImageSigner, CertificatePEM: imageCA.CertificatePEM()}); err != nil {
		t.Fatalf("PutEndorsement: %v", err)
	}
	cfg := MeasuredLaunchConfig{TPM: untouchedTPM{t: t}, Runtime: unstartedRuntime{t: t}}
	spec := func(signed bool) *orchestration.ContainerSpec {
		s := &orchestration.ContainerSpec{
			Image:           "registry.example.com/team/app@" + imageTestDigest,
			TrustLevel:      orchestration.TrustLevelMeasured,
			TrustLabel:      "prod",
			ReferenceValues: "golden",
		}
		if signed {
			s.ImageSignature = signImage(t, imageCA, imageTestDigest)
		}
		return s
	}

	t.Run("NeedsTPMStoreAndLogger", func(t *testing.T) {
		if _, err := NewMeasuredLaunchRuntime(store, launches, MeasuredLaunchConfig{Runtime: cfg.Runtime}, quietLogger{}); err != ErrMeasuredLaunchConfig {
			t.Fatalf("nil TPM: %v", err)
		}
		if _, err := NewMeasuredLaunchRuntime(nil, launches, cfg, quietLogger{}); err != ErrMeasuredLaunchConfig {
			t.Fatalf("nil attestation store: %v", err)
		}
		if _, err := NewMeasuredLaunchRuntime(store, nil, cfg, quietLogger{}); err != ErrMeasuredLaunchConfig {
			t.Fatalf("nil launch store: %v", err)
		}
		if _, err := NewMeasuredLaunchRuntime(store, launches, cfg, nil); err != ErrMeasuredLaunchConfig {
			t.Fatalf("nil logger: %v", err)
		}
	})

	t.Run("UnsignedIsRefusedByDefault", func(t *testing.T) {
		rt, err := NewMeasuredLaunchRuntime(store, launches, cfg, quietLogger{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rt.Run(ctx, spec(false)); !stderrors.Is(err, orchestration.ErrImageUnsigned) {
			t.Fatalf("an unsigned image must be refused: %v", err)
		}
	})

	t.Run("ImageVerifierIsWired", func(t *testing.T) {
		rt, err := NewMeasuredLaunchRuntime(store, launches, cfg, quietLogger{})
		if err != nil {
			t.Fatal(err)
		}
		forged := spec(true)
		forged.ImageSignature.Signature[0] ^= 0xff
		if _, err := rt.Run(ctx, forged); !stderrors.Is(err, orchestration.ErrImageSignatureRejected) {
			t.Fatalf("a forged signature must be refused: %v", err)
		}
		if _, err := rt.Run(ctx, spec(true)); !stderrors.Is(err, orchestration.ErrImageProvenance) {
			t.Fatalf("a verified signature with no provenance source must be refused for provenance: %v", err)
		}
	})

	t.Run("ClusterManifestIsWired", func(t *testing.T) {
		source := &fakeProvenanceSource{repository: "team/app", referrers: map[string][]*provenance.Signed{
			imageTestDigest: {signProvenance(t, imageCA, imageTestDigest, "https://factory.example.com")},
		}}
		withProv := cfg
		withProv.Provenance = source
		rt, err := NewMeasuredLaunchRuntime(store, launches, withProv, quietLogger{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rt.Run(ctx, spec(true)); !stderrors.Is(err, orchestration.ErrReleaseNotListed) {
			t.Fatalf("a release no signed manifest lists must be refused: %v", err)
		}
	})

	t.Run("RefusesBelowMeasuredTier", func(t *testing.T) {
		rt, err := NewMeasuredLaunchRuntime(store, launches, cfg, quietLogger{})
		if err != nil {
			t.Fatal(err)
		}
		attested := spec(true)
		attested.TrustLevel = orchestration.TrustLevelAttested
		var floor *orchestration.LaunchTrustFloorError
		if _, err := rt.Run(ctx, attested); !stderrors.As(err, &floor) {
			t.Fatalf("a launch below the measured tier must be refused: %v", err)
		}
	})
}

func TestResolveContainerAttestor(t *testing.T) {
	store := attestationtest.NewMemoryStore()
	launches := newLaunchStore(store)
	own := NewRuntimeContainerAttestor(&evidenceRuntime{})

	b := &serviceBuilder{containerAttestor: own}
	if got, rt, err := b.resolveContainerAttestor(store, launches, quietLogger{}); err != nil || got != own || rt != nil {
		t.Fatalf("without measured launch the application's attestor is kept and no runtime is built: %v, %v, %v", got, rt, err)
	}

	cfg := MeasuredLaunchConfig{TPM: untouchedTPM{t: t}, Runtime: unstartedRuntime{t: t}}
	b = &serviceBuilder{containerAttestor: own, measuredLaunch: &cfg}
	if _, _, err := b.resolveContainerAttestor(store, launches, quietLogger{}); !stderrors.Is(err, ErrMeasuredLaunchWithAttestor) {
		t.Fatalf("both set: %v", err)
	}

	b = &serviceBuilder{measuredLaunch: &cfg}
	got, rt, err := b.resolveContainerAttestor(store, launches, quietLogger{})
	if err != nil {
		t.Fatal(err)
	}
	if rt == nil {
		t.Fatal("measured launch must return the runtime it built")
	}
	ra, ok := got.(*runtimeContainerAttestor)
	if !ok {
		t.Fatalf("attestor is %T", got)
	}
	if p, ok := ra.rt.(*orchestration.TPMAttestingRuntime); !ok || p != rt {
		t.Fatalf("the attestor must attest through the returned runtime, got %T", ra.rt)
	}

	b = &serviceBuilder{measuredLaunch: &MeasuredLaunchConfig{Runtime: cfg.Runtime}}
	if _, _, err := b.resolveContainerAttestor(store, launches, quietLogger{}); err != ErrMeasuredLaunchConfig {
		t.Fatalf("no TPM: %v", err)
	}
}

// TestQuicBaaS_MeasuredLaunchRuntime pins the accessor a co-located fleet
// node launches through: nil without WithMeasuredLaunch, and with it the
// one runtime the service's container attestor attests through, so the
// launch bindings the node records are the ones AttestContainer reads.
func TestQuicBaaS_MeasuredLaunchRuntime(t *testing.T) {
	t.Run("NilWithoutMeasuredLaunch", func(t *testing.T) {
		svc := createTestService(t)
		provider, ok := svc.(MeasuredLaunchRuntimeProvider)
		if !ok {
			t.Fatalf("%T does not provide a measured-launch runtime", svc)
		}
		if rt := provider.MeasuredLaunchRuntime(); rt != nil {
			t.Fatalf("without WithMeasuredLaunch the runtime must be nil, got %p", rt)
		}
	})

	t.Run("TheAttestorsRuntimeWithMeasuredLaunch", func(t *testing.T) {
		cfg := MeasuredLaunchConfig{TPM: untouchedTPM{t: t}, Runtime: unstartedRuntime{t: t}}
		svc := createTestService(t, func(b *serviceBuilder) { b.measuredLaunch = &cfg })
		provider, ok := svc.(MeasuredLaunchRuntimeProvider)
		if !ok {
			t.Fatalf("%T does not provide a measured-launch runtime", svc)
		}
		rt := provider.MeasuredLaunchRuntime()
		if rt == nil {
			t.Fatal("with WithMeasuredLaunch the service must expose the runtime it built")
		}
		if again := provider.MeasuredLaunchRuntime(); again != rt {
			t.Fatal("every call must return the same instance, not a fresh wrapper")
		}
		qb, ok := svc.(*quicBaaS)
		if !ok {
			t.Fatalf("service is %T", svc)
		}
		as, ok := qb.attestationService.(*attestationService)
		if !ok {
			t.Fatalf("attestation service is %T", qb.attestationService)
		}
		ra, ok := as.attestor.(*runtimeContainerAttestor)
		if !ok {
			t.Fatalf("container attestor is %T", as.attestor)
		}
		if ra.rt != orchestration.ContainerRuntime(rt) {
			t.Fatal("the container attestor must attest through the exposed runtime")
		}
	})
}

// evidenceRuntime attests with a fixed node measurement log.
type evidenceRuntime struct {
	orchestration.ContainerRuntime
}

func (*evidenceRuntime) TrustCapabilities() orchestration.TrustCapabilities {
	return orchestration.TrustCapabilities{}
}

func (*evidenceRuntime) Attest(_ context.Context, spec *orchestration.ContainerSpec, id string) (*orchestration.ContainerAttestation, error) {
	return &orchestration.ContainerAttestation{
		ContainerID: id,
		Image:       spec.Image,
		TrustLevel:  spec.TrustLevel,
		PCRBank:     "sha256",
		MeasurementLog: []orchestration.MeasurementLogEntry{
			{Sequence: 0, Image: spec.Image},
			{Sequence: 1, Image: spec.Image},
		},
	}, nil
}

// TestRuntimeContainerAttestor_CarriesMeasurementLog proves the node
// measurement log and the quoted bank reach the AttestContainer response.
func TestRuntimeContainerAttestor_CarriesMeasurementLog(t *testing.T) {
	resp, err := NewRuntimeContainerAttestor(&evidenceRuntime{}).AttestContainer(context.Background(),
		&AttestContainerRequest{Image: "alpine@" + imageTestDigest, ContainerID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.PCRBank != "sha256" {
		t.Fatalf("PCRBank = %q", resp.PCRBank)
	}
	if len(resp.MeasurementLog) != 2 || resp.MeasurementLog[1].Sequence != 1 || resp.MeasurementLog[1].Image != "alpine@"+imageTestDigest {
		t.Fatalf("MeasurementLog = %+v", resp.MeasurementLog)
	}
}
