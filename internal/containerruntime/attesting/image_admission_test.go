// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package attesting

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// testImageSignature is signature material for testDigest. The test
// runtimes verify it with acceptingImageVerifier; the Verifier's real
// go-xkms check is tested in pkg/service.
func testImageSignature() *container.ImageSignature {
	return &container.ImageSignature{
		Digest:         testDigest,
		Signature:      []byte{0x01},
		SignerChainPEM: [][]byte{{0x01}},
	}
}

// acceptingImageVerifier admits every signature over testDigest.
type acceptingImageVerifier struct{}

func (acceptingImageVerifier) VerifyImageSignature(_ context.Context, sig *container.ImageSignature) error {
	if sig == nil || sig.Digest != testDigest {
		return errors.New("signature does not cover the test digest")
	}
	return nil
}

// acceptingProvenanceVerifier admits provenance for testDigest.
type acceptingProvenanceVerifier struct{}

func (acceptingProvenanceVerifier) VerifyImageProvenance(_ context.Context, spec *container.ContainerSpec) error {
	if spec.ResolvedImageDigest() != testDigest {
		return errors.New("no provenance covers the image")
	}
	return nil
}

// rejectingProvenanceVerifier finds no provenance.
type rejectingProvenanceVerifier struct{}

func (rejectingProvenanceVerifier) VerifyImageProvenance(context.Context, *container.ContainerSpec) error {
	return errors.New("no provenance referrer")
}

// listingManifest lists testDigest as a release.
type listingManifest struct{}

func (listingManifest) CheckRelease(_ context.Context, spec *container.ContainerSpec) error {
	if spec.ResolvedImageDigest() != testDigest {
		return errors.New("the release is not listed")
	}
	return nil
}

// emptyManifest lists no release.
type emptyManifest struct{}

func (emptyManifest) CheckRelease(context.Context, *container.ContainerSpec) error {
	return errors.New("the release is not listed")
}

// rejectingImageVerifier refuses every signature.
type rejectingImageVerifier struct{}

func (rejectingImageVerifier) VerifyImageSignature(context.Context, *container.ImageSignature) error {
	return errors.New("signer is not endorsed")
}

func TestTPMAttestingRuntime_DefaultDeny(t *testing.T) {
	reference := map[uint32][]byte{7: make([]byte, sha256.Size)}
	unsignedSpec := func(label string) *container.ContainerSpec {
		spec := measuredTestSpec(label)
		spec.ImageSignature = nil
		return spec
	}
	// refused asserts a launch was refused before anything was measured.
	refused := func(t *testing.T, rt *TPMAttestingRuntime, base *recordingRuntime, tpm *fakeHostTPM, before []byte) {
		t.Helper()
		if n := len(rt.MeasurementLog().Entries()); n != 0 {
			t.Fatalf("log has %d entries after a refused launch, want 0", n)
		}
		if base.launchCount() != 0 {
			t.Fatal("a refused image must not be launched")
		}
		if got := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, before) {
			t.Fatal("a refused launch must not extend the measurement PCR")
		}
	}

	t.Run("SignedImageIsVerifiedAndLaunched", func(t *testing.T) {
		tpm := newFakeHostTPM()
		rt, base := newAttestingTestRuntime(t, tpm, measuredReference(t, measuredTestSpec("a")))
		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if base.launchCount() != 1 {
			t.Fatal("a verified image must be launched")
		}
		entries := rt.MeasurementLog().Entries()
		if last := entries[len(entries)-1]; last.AllowUnsigned != "" {
			t.Fatalf("a signed launch must not record a grant, got %q", last.AllowUnsigned)
		}
	})

	t.Run("UnsignedImageIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		_, err := rt.Run(t.Context(), unsignedSpec("a"))
		var unsigned *container.ImageUnsignedError
		if !errors.Is(err, container.ErrImageUnsigned) || !errors.As(err, &unsigned) || unsigned.ImageDigest != testDigest {
			t.Fatalf("error %v is not an ImageUnsignedError for %s", err, testDigest)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("InteractiveUnsignedImageIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		if _, err := rt.RunInteractive(t.Context(), unsignedSpec("a")); !errors.Is(err, container.ErrImageUnsigned) {
			t.Fatalf("error %v does not wrap ErrImageUnsigned", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("RejectedSignatureIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		WithImageVerifier(rejectingImageVerifier{})(rt)
		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, container.ErrImageSignatureRejected) {
			t.Fatalf("error %v does not wrap ErrImageSignatureRejected", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("SignedImageWithoutVerifierIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		rt.images = nil
		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, container.ErrImageSignatureRejected) {
			t.Fatalf("error %v does not wrap ErrImageSignatureRejected", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("SignedImageWithoutProvenanceIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		WithProvenanceVerifier(rejectingProvenanceVerifier{})(rt)
		_, err := rt.Run(t.Context(), measuredTestSpec("a"))
		var provErr *container.ImageProvenanceError
		if !errors.Is(err, container.ErrImageProvenance) || !errors.As(err, &provErr) || provErr.ImageDigest != testDigest {
			t.Fatalf("error %v is not an ImageProvenanceError for %s", err, testDigest)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("SignedImageWithoutProvenanceVerifierIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		rt.provenance = nil
		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, container.ErrImageProvenance) {
			t.Fatalf("error %v does not wrap ErrImageProvenance", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("SignedImageNotInClusterManifestIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		WithClusterManifest(emptyManifest{})(rt)
		_, err := rt.Run(t.Context(), measuredTestSpec("a"))
		var listErr *container.ReleaseNotListedError
		if !errors.Is(err, container.ErrReleaseNotListed) || !errors.As(err, &listErr) || listErr.ImageDigest != testDigest {
			t.Fatalf("error %v is not a ReleaseNotListedError for %s", err, testDigest)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("SignedImageWithoutClusterManifestIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		rt.manifest = nil
		if _, err := rt.Run(t.Context(), measuredTestSpec("a")); !errors.Is(err, container.ErrReleaseNotListed) {
			t.Fatalf("error %v does not wrap ErrReleaseNotListed", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("UngrantedLabelIsRefused", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		WithUnsignedImagePolicy(container.UnsignedImageGrants{"tenant-a/legacy": "tenant-a/legacy-ci"})(rt)
		if _, err := rt.Run(tenantctx.WithTenant(t.Context(), "tenant-a"), unsignedSpec("other")); !errors.Is(err, container.ErrImageUnsigned) {
			t.Fatalf("error %v does not wrap ErrImageUnsigned", err)
		}
		refused(t, rt, base, tpm, before)
	})

	t.Run("AllowUnsignedAdmitsAuditsAndLogs", func(t *testing.T) {
		tpm := newFakeHostTPM()
		before := tpm.pcr(uint32(container.MeasurementPCRDefault))
		const grant = "tenant-a/legacy-ci"
		spec := unsignedSpec("legacy")
		policy, err := container.LaunchPolicyOf(spec)
		if err != nil {
			t.Fatal(err)
		}
		signedDigest := policy.Digest()
		policy.AllowUnsigned = grant
		granted, err := container.LaunchMeasurementUnder(spec, policy)
		if err != nil {
			t.Fatal(err)
		}
		// The Verifier compares equal sets, so the reference values carry
		// the launch register the granted launch produces.
		rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
			7:                                       make([]byte, sha256.Size),
			uint32(container.MeasurementPCRDefault): expectedExtend(before, granted),
		})
		WithUnsignedImagePolicy(container.UnsignedImageGrants{"tenant-a/legacy": grant})(rt)

		if _, err := rt.Run(tenantctx.WithTenant(t.Context(), "tenant-a"), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if base.launchCount() != 1 {
			t.Fatal("a granted unsigned image must be launched")
		}

		entries := rt.MeasurementLog().Entries()
		launch := entries[len(entries)-1]
		if launch.Kind != container.MeasurementLogLaunch || launch.AllowUnsigned != grant {
			t.Fatalf("log must record the grant on the launch, got kind %q grant %q", launch.Kind, launch.AllowUnsigned)
		}

		if launch.PolicyDigest != policy.Digest() || launch.PolicyDigest == signedDigest {
			t.Fatalf("policy digest %s must commit to the grant (signed %s)", launch.PolicyDigest, signedDigest)
		}

		// The PCR commits to the grant: it is the extend of the measurement
		// under the granted policy, not of the spec's signed measurement.
		signed, err := container.LaunchMeasurement(spec)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(granted, signed) {
			t.Fatal("the granted measurement must differ from the signed one")
		}
		if got := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, expectedExtend(before, granted)) {
			t.Fatal("the measurement PCR must hold the extend of the granted measurement")
		}
		if replayed, err := container.ReplayMeasurementLog(entries, container.MeasurementPCRDefault, "sha256"); err != nil ||
			!bytes.Equal(replayed, tpm.pcr(uint32(container.MeasurementPCRDefault))) {
			t.Fatalf("the log must replay to the PCR (err %v)", err)
		}

		// The grant is chained: dropping it from the record breaks the log.
		entries[len(entries)-1].AllowUnsigned = ""
		if err := container.VerifyMeasurementLog(entries); err == nil {
			t.Fatal("erasing the grant from the log must break its chain")
		}
	})

	t.Run("LowerTiersAreNotGated", func(t *testing.T) {
		tpm := newFakeHostTPM()
		rt, base := newAttestingTestRuntime(t, tpm, reference)
		spec := unsignedSpec("a")
		spec.TrustLevel = container.TrustLevelAttested
		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if base.launchCount() != 1 {
			t.Fatal("a launch below the measured tier is not gated by image signatures")
		}
	})
}

// unnamedGrantPolicy is a custom UnsignedImagePolicy that grants every spec
// under a fixed grant name.
type unnamedGrantPolicy struct{ grant string }

func (p unnamedGrantPolicy) AllowUnsigned(context.Context, *container.ContainerSpec) (string, bool) {
	return p.grant, true
}

// TestUnsignedImagePolicy_UnnamedGrantIsRefused: a custom policy that answers
// ok with an empty or blank grant name admits nothing, since such a grant
// cannot be audited in the measurement log.
func TestUnsignedImagePolicy_UnnamedGrantIsRefused(t *testing.T) {
	for name, grant := range map[string]string{"Empty": "", "Blank": "   "} {
		t.Run(name, func(t *testing.T) {
			tpm := newFakeHostTPM()
			before := tpm.pcr(uint32(container.MeasurementPCRDefault))
			rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{7: make([]byte, sha256.Size)})
			WithUnsignedImagePolicy(unnamedGrantPolicy{grant: grant})(rt)
			spec := measuredTestSpec("legacy")
			spec.ImageSignature = nil
			if _, err := rt.Run(tenantctx.WithTenant(t.Context(), "tenant-a"), spec); !errors.Is(err, container.ErrImageUnsigned) {
				t.Fatalf("error %v does not wrap ErrImageUnsigned", err)
			}
			if n := len(rt.MeasurementLog().Entries()); n != 0 {
				t.Fatalf("log has %d entries after a refused launch, want 0", n)
			}
			if base.launchCount() != 0 {
				t.Fatal("an unnamed grant must not launch the image")
			}
			if got := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, before) {
				t.Fatal("an unnamed grant must not extend the measurement PCR")
			}
		})
	}
}

func TestAttest_AllowUnsignedLaunchReportsRecordedMeasurement(t *testing.T) {
	const grant = "tenant-a/legacy-ci"
	spec := measuredTestSpec("legacy")
	spec.ImageSignature = nil
	granted, err := container.LaunchMeasurementUnder(spec, measuredTestPolicy(spec, grant))
	if err != nil {
		t.Fatal(err)
	}
	signed, err := container.LaunchMeasurement(spec)
	if err != nil {
		t.Fatal(err)
	}

	tpm := newFakeHostTPM()
	rt, _ := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
		7:                                       make([]byte, sha256.Size),
		uint32(container.MeasurementPCRDefault): expectedExtend(make([]byte, sha256.Size), granted),
	})
	WithUnsignedImagePolicy(container.UnsignedImageGrants{"tenant-a/legacy": grant})(rt)
	if _, err := rt.Run(tenantctx.WithTenant(t.Context(), "tenant-a"), spec); err != nil {
		t.Fatalf("Run: %v", err)
	}

	evidence, err := rt.Attest(t.Context(), spec, "container-1")
	if err != nil {
		t.Fatalf("Attest: the Verifier must accept the evidence: %v", err)
	}
	entries := rt.MeasurementLog().Entries()
	recorded := entries[len(entries)-1].Measurement
	if !bytes.Equal(evidence.LaunchMeasurement, recorded) {
		t.Fatal("Attest must report the measurement the log recorded")
	}
	if bytes.Equal(evidence.LaunchMeasurement, signed) {
		t.Fatal("an allow-unsigned launch's measurement must differ from the spec's signed one")
	}
}

// TestAttest_UsesTheLaunchedConfiguration checks that attesting a measured
// container finds its launch by the configuration it was launched with, even
// when the attest request carries only the image and trust metadata.
func TestAttest_UsesTheLaunchedConfiguration(t *testing.T) {
	const grant = "tenant-a/legacy-ci"
	spec := measuredTestSpec("legacy")
	spec.ImageSignature = nil
	spec.Env = map[string]string{"MODE": "prod"}
	spec.Command = []string{"/app", "serve"}
	granted, err := container.LaunchMeasurementUnder(spec, measuredTestPolicy(spec, grant))
	if err != nil {
		t.Fatal(err)
	}

	tpm := newFakeHostTPM()
	rt, _ := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
		7:                                       make([]byte, sha256.Size),
		uint32(container.MeasurementPCRDefault): expectedExtend(make([]byte, sha256.Size), granted),
	})
	WithUnsignedImagePolicy(container.UnsignedImageGrants{"tenant-a/legacy": grant})(rt)
	ctx := tenantctx.WithTenant(t.Context(), "tenant-a")
	id, err := rt.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	bare := *spec
	bare.Env = nil
	bare.Command = nil
	evidence, err := rt.Attest(ctx, &bare, id)
	if err != nil {
		t.Fatalf("Attest: the launched configuration must be found: %v", err)
	}
	want, err := container.ContainerConfigDigest(spec)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.ConfigDigest != want {
		t.Fatalf("ConfigDigest = %q, want the launched configuration's %q", evidence.ConfigDigest, want)
	}

	var unavailable *container.AttestationUnavailableError
	if _, err := rt.Attest(ctx, &bare, id+"-never-launched"); !errors.As(err, &unavailable) {
		t.Fatalf("Attest of a container never launched: got %v, want AttestationUnavailableError", err)
	}
}

// TestAttest_UnknownContainerIDWithTheLaunchedSpecIsRefused pins that a
// nonempty container ID with no launch binding is refused even when the
// request carries the exact launched spec: the log holds a matching launch,
// but it belongs to another container. A removed container's ID is refused
// the same way.
func TestAttest_UnknownContainerIDWithTheLaunchedSpecIsRefused(t *testing.T) {
	const grant = "tenant-a/legacy-ci"
	spec := measuredTestSpec("legacy")
	spec.ImageSignature = nil
	spec.Env = map[string]string{"MODE": "prod"}
	spec.Command = []string{"/app", "serve"}
	granted, err := container.LaunchMeasurementUnder(spec, measuredTestPolicy(spec, grant))
	if err != nil {
		t.Fatal(err)
	}

	tpm := newFakeHostTPM()
	rt, _ := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
		7:                                       make([]byte, sha256.Size),
		uint32(container.MeasurementPCRDefault): expectedExtend(make([]byte, sha256.Size), granted),
	})
	WithUnsignedImagePolicy(container.UnsignedImageGrants{"tenant-a/legacy": grant})(rt)
	ctx := tenantctx.WithTenant(t.Context(), "tenant-a")
	id, err := rt.Run(ctx, spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := rt.Attest(ctx, spec, id); err != nil {
		t.Fatalf("Attest of the launched container: %v", err)
	}

	var unavailable *container.AttestationUnavailableError
	if got, err := rt.Attest(ctx, spec, id+"-invented"); !errors.As(err, &unavailable) {
		t.Fatalf("Attest of an invented ID with the launched spec: got (%v, %v), want AttestationUnavailableError", got, err)
	}

	if err := rt.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got, err := rt.Attest(ctx, spec, id); !errors.As(err, &unavailable) {
		t.Fatalf("Attest of a removed container with the launched spec: got (%v, %v), want AttestationUnavailableError", got, err)
	}
}

// TestMeasuredLaunch_UnapprovedConfigurationIsRefusedBeforeExtend pins that
// the Verifier approves a launch measurement before the application PCR is
// extended: a configuration the signed reference values do not list leaves
// the register and the log untouched, so the approved configuration still
// launches and attests afterwards.
func TestMeasuredLaunch_UnapprovedConfigurationIsRefusedBeforeExtend(t *testing.T) {
	approved := measuredTestSpec("legacy")
	approved.Command = []string{"/app", "serve"}
	unapproved := measuredTestSpec("legacy")
	unapproved.Command = []string{"/app", "debug"}
	measurement, err := container.LaunchMeasurement(approved)
	if err != nil {
		t.Fatal(err)
	}

	tpm := newFakeHostTPM()
	rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
		7:                                       make([]byte, sha256.Size),
		uint32(container.MeasurementPCRDefault): expectedExtend(make([]byte, sha256.Size), measurement),
	})
	ctx := t.Context()
	before := bytes.Clone(tpm.pcr(uint32(container.MeasurementPCRDefault)))

	_, err = rt.Run(ctx, unapproved)
	var refused *container.LaunchNotApprovedError
	if !errors.As(err, &refused) {
		t.Fatalf("Run of an unapproved configuration = %v, want a LaunchNotApprovedError", err)
	}
	if refused.PCR != container.MeasurementPCRDefault {
		t.Fatalf("refusal names PCR %d, want %d", refused.PCR, container.MeasurementPCRDefault)
	}
	if got := tpm.pcr(uint32(container.MeasurementPCRDefault)); !bytes.Equal(got, before) {
		t.Fatalf("PCR %d = %x after a refused launch, want it unextended at %x", container.MeasurementPCRDefault, got, before)
	}
	unapprovedDigest, err := container.ContainerConfigDigest(unapproved)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range rt.MeasurementLog().Entries() {
		if e.Kind == container.MeasurementLogLaunch && e.ConfigDigest == unapprovedDigest {
			t.Fatalf("the refused configuration was logged: %+v", e)
		}
	}
	if n := base.launchCount(); n != 0 {
		t.Fatalf("%d containers started after a refused launch, want 0", n)
	}

	id, err := rt.Run(ctx, approved)
	if err != nil {
		t.Fatalf("Run of the approved configuration after a refusal: %v", err)
	}
	if _, err := rt.Attest(ctx, approved, id); err != nil {
		t.Fatalf("Attest of the approved launch: %v", err)
	}
}

func TestAttest_MeasuredSpecNeverRunIsUnavailable(t *testing.T) {
	spec := measuredTestSpec("never-run")
	// The measurement register is untouched and the reference values say
	// so, so the host appraises; only the log lacks a launch of this spec.
	rt, _ := newAttestingTestRuntime(t, newFakeHostTPM(), map[uint32][]byte{
		7:                                       make([]byte, sha256.Size),
		uint32(container.MeasurementPCRDefault): make([]byte, sha256.Size),
	})
	_, err := rt.Attest(t.Context(), spec, "container-1")
	var unavailable *container.AttestationUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("Attest = %v, want *AttestationUnavailableError", err)
	}
}
