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
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// staticConfigResolver delivers fixed values and records what it was asked
// and how many times the TPM had been extended when it was asked.
type staticConfigResolver struct {
	env     map[string]string
	mounts  []container.ContainerMount
	err     error
	tpm     *fakeHostTPM
	extends []int
	asked   [][]container.ContainerConfigRef
}

func (r *staticConfigResolver) ResolveConfig(_ context.Context, refs []container.ContainerConfigRef) (*container.ResolvedConfig, error) {
	if r.tpm != nil {
		r.extends = append(r.extends, r.tpm.extendCalls)
	}
	r.asked = append(r.asked, refs)
	if r.err != nil {
		return nil, r.err
	}
	return &container.ResolvedConfig{Env: r.env, Mounts: r.mounts}, nil
}

// configRefsTestMount is the mount a resolver delivers for the volume
// reference of configRefsTestSpec.
func configRefsTestMount() container.ContainerMount {
	return container.ContainerMount{Source: "/var/lib/conf/web", Target: "/etc/web", ReadOnly: true, Type: container.MountTypeBind}
}

func configRefsTestSpec(label string, resolver container.ConfigResolver) *container.ContainerSpec {
	spec := measuredTestSpec(label)
	spec.ConfigRefs = []container.ContainerConfigRef{
		{Source: container.ConfigSourceParameter, Path: "/web/db-url", Env: "DB_URL"},
		{Source: container.ConfigSourceParameter, Path: "/web/conf", MountPath: "/etc/web"},
	}
	spec.ConfigResolver = resolver
	return spec
}

// The measured launch extends the register with the references, then
// resolves the values, then starts the container with them; a reference that
// does not resolve starts nothing.
func TestMeasuredLaunch_ResolvesAfterMeasure(t *testing.T) {
	zero := make([]byte, sha256.Size)
	runtimeFor := func(t *testing.T, spec *container.ContainerSpec) (*TPMAttestingRuntime, *recordingRuntime, *fakeHostTPM) {
		t.Helper()
		measurement, err := container.LaunchMeasurement(spec)
		if err != nil {
			t.Fatal(err)
		}
		tpm := newFakeHostTPM()
		rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
			7:                                       zero,
			uint32(container.MeasurementPCRDefault): expectedExtend(zero, measurement),
		})
		return rt, base, tpm
	}

	t.Run("Resolved", func(t *testing.T) {
		resolver := &staticConfigResolver{
			env:    map[string]string{"DB_URL": "postgres://db"},
			mounts: []container.ContainerMount{{Source: "/var/lib/conf/web", Target: "/etc/web", ReadOnly: true, Type: container.MountTypeBind}},
		}
		spec := configRefsTestSpec("resolve", resolver)
		measured, err := container.ContainerConfigDigest(spec)
		if err != nil {
			t.Fatal(err)
		}
		rt, base, tpm := runtimeFor(t, spec)
		resolver.tpm = tpm

		if _, err := rt.Run(t.Context(), spec); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(resolver.extends) != 1 || resolver.extends[0] != 1 {
			t.Fatalf("resolver called at extends %v; want once, after the one extend", resolver.extends)
		}
		if len(base.runSpecs) != 1 {
			t.Fatalf("runs = %d, want 1", len(base.runSpecs))
		}
		run := base.runSpecs[0]
		if run.Env["DB_URL"] != "postgres://db" || run.ConfigRefs != nil {
			t.Fatalf("started with env %v refs %v", run.Env, run.ConfigRefs)
		}
		if len(run.Mounts) != 1 || run.Mounts[0].Target != "/etc/web" || !run.Mounts[0].ReadOnly {
			t.Fatalf("started with mounts %+v", run.Mounts)
		}
		entries := rt.MeasurementLog().Entries()
		if len(entries) == 0 || entries[len(entries)-1].ConfigDigest != measured {
			t.Fatalf("log ends %d entries without the launch measuring the references (%s)", len(entries), measured)
		}
		resolvedDigest, err := container.ContainerConfigDigest(run)
		if err != nil {
			t.Fatal(err)
		}
		if resolvedDigest == measured {
			t.Fatal("the started spec measures as the referencing one")
		}
	})

	t.Run("UnresolvedStartsNothing", func(t *testing.T) {
		resolver := &staticConfigResolver{err: errors.New("parameter not found")}
		spec := configRefsTestSpec("unresolved", resolver)
		rt, base, tpm := runtimeFor(t, spec)
		resolver.tpm = tpm

		if _, err := rt.Run(t.Context(), spec); err == nil {
			t.Fatal("Run started a container whose reference did not resolve")
		}
		if len(resolver.extends) != 1 || resolver.extends[0] != 1 {
			t.Fatalf("resolver called at extends %v; want after the measurement", resolver.extends)
		}
		if n := base.launchCount(); n != 0 {
			t.Fatalf("base runtime launched %d containers", n)
		}
	})

	t.Run("MissingValueStartsNothing", func(t *testing.T) {
		resolver := &staticConfigResolver{env: map[string]string{}}
		spec := configRefsTestSpec("missing", resolver)
		rt, base, _ := runtimeFor(t, spec)
		if _, err := rt.Run(t.Context(), spec); !errors.Is(err, container.ErrConfigUnresolved) {
			t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
		}
		if n := base.launchCount(); n != 0 {
			t.Fatalf("base runtime launched %d containers", n)
		}
	})

	t.Run("NoResolverMeasuresNothing", func(t *testing.T) {
		spec := configRefsTestSpec("no-resolver", nil)
		rt, base, tpm := runtimeFor(t, spec)
		if _, err := rt.Run(t.Context(), spec); !errors.Is(err, container.ErrConfigUnresolved) {
			t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
		}
		if tpm.extendCalls != 0 || base.launchCount() != 0 {
			t.Fatalf("extends = %d, runs = %d; want none", tpm.extendCalls, base.launchCount())
		}
	})
}

// A reference is resolved only after its launch is measured: at a trust
// level that measures nothing, the attesting runtime refuses it and no value
// is read.
func TestMeasuredLaunch_RefusesRefsItDoesNotMeasure(t *testing.T) {
	for name, level := range map[string]container.TrustLevel{"Pinned": container.TrustLevelPinned, "Attested": container.TrustLevelAttested} {
		t.Run(name, func(t *testing.T) {
			resolver := &staticConfigResolver{
				env:    map[string]string{"DB_URL": "postgres://db"},
				mounts: []container.ContainerMount{configRefsTestMount()},
			}
			spec := configRefsTestSpec("unmeasured", resolver)
			spec.TrustLevel = level
			tpm := newFakeHostTPM()
			rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{7: make([]byte, sha256.Size)})
			if _, err := rt.Run(t.Context(), spec); !errors.Is(err, container.ErrConfigUnresolved) {
				t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
			}
			if _, err := rt.RunInteractive(t.Context(), spec); !errors.Is(err, container.ErrConfigUnresolved) {
				t.Fatalf("RunInteractive = %v, want ErrConfigUnresolved", err)
			}
			if len(resolver.asked) != 0 || tpm.extendCalls != 0 || base.launchCount() != 0 {
				t.Fatalf("resolved %d extended %d started %d, want none", len(resolver.asked), tpm.extendCalls, base.launchCount())
			}
		})
	}
}

// A launch with references is attested from the same spec, with or without
// its resolver: the evidence carries the digest of the references.
func TestAttest_LaunchWithConfigRefs(t *testing.T) {
	resolver := &staticConfigResolver{
		env:    map[string]string{"DB_URL": "postgres://db"},
		mounts: []container.ContainerMount{configRefsTestMount()},
	}
	spec := configRefsTestSpec("attest", resolver)
	want, err := container.ContainerConfigDigest(spec)
	if err != nil {
		t.Fatal(err)
	}
	measurement, err := container.LaunchMeasurement(spec)
	if err != nil {
		t.Fatal(err)
	}
	zero := make([]byte, sha256.Size)
	rt, _ := newAttestingTestRuntime(t, newFakeHostTPM(), map[uint32][]byte{
		7:                                       zero,
		uint32(container.MeasurementPCRDefault): expectedExtend(zero, measurement),
	})
	id, err := rt.Run(t.Context(), spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for name, r := range map[string]container.ConfigResolver{"with its resolver": resolver, "without a resolver": nil} {
		request := *spec
		request.ConfigResolver = r
		evidence, err := rt.Attest(t.Context(), &request, id)
		if err != nil {
			t.Fatalf("Attest %s: %v", name, err)
		}
		if evidence.ConfigDigest != want {
			t.Fatalf("Attest %s: config digest %s, want %s", name, evidence.ConfigDigest, want)
		}
	}
	if len(resolver.asked) != 1 {
		t.Fatalf("resolved %d times, want once, at the launch", len(resolver.asked))
	}
}
