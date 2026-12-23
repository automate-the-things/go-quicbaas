// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
)

// staticConfigResolver delivers fixed values and records what it was asked
// and how many times the TPM had been extended when it was asked.
type staticConfigResolver struct {
	env     map[string]string
	mounts  []ContainerMount
	err     error
	tpm     *fakeHostTPM
	extends []int
	asked   [][]ContainerConfigRef
}

func (r *staticConfigResolver) ResolveConfig(_ context.Context, refs []ContainerConfigRef) (*ResolvedConfig, error) {
	if r.tpm != nil {
		r.extends = append(r.extends, r.tpm.extendCalls)
	}
	r.asked = append(r.asked, refs)
	if r.err != nil {
		return nil, r.err
	}
	return &ResolvedConfig{Env: r.env, Mounts: r.mounts}, nil
}

// configRefsTestMount is the mount a resolver delivers for the volume
// reference of configRefsTestSpec.
func configRefsTestMount() ContainerMount {
	return ContainerMount{Source: "/var/lib/conf/web", Target: "/etc/web", ReadOnly: true, Type: MountTypeBind}
}

func configRefsTestSpec(label string, resolver ConfigResolver) *ContainerSpec {
	spec := measuredTestSpec(label)
	spec.ConfigRefs = []ContainerConfigRef{
		{Source: ConfigSourceParameter, Path: "/web/db-url", Env: "DB_URL"},
		{Source: ConfigSourceParameter, Path: "/web/conf", MountPath: "/etc/web"},
	}
	spec.ConfigResolver = resolver
	return spec
}

// The launch measures the references, never a value: two resolvers that
// would deliver different values measure the same, and a changed reference
// measures differently.
func TestContainerConfigDigest_ConfigRefsNotValues(t *testing.T) {
	digest := func(spec *ContainerSpec) string {
		t.Helper()
		d, err := ContainerConfigDigest(spec)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	one := configRefsTestSpec("refs", &staticConfigResolver{
		env:    map[string]string{"DB_URL": "postgres://one"},
		mounts: []ContainerMount{configRefsTestMount()},
	})
	two := configRefsTestSpec("refs", &staticConfigResolver{env: map[string]string{"DB_URL": "postgres://two"}})
	if digest(one) != digest(two) {
		t.Fatal("the digest changed with the values a resolver delivers")
	}

	without := measuredTestSpec("refs")
	if digest(one) == digest(without) {
		t.Fatal("the references are not measured")
	}
	for name, mutate := range map[string]func(*ContainerConfigRef){
		"source":     func(r *ContainerConfigRef) { r.Source = ConfigSourceSecret },
		"path":       func(r *ContainerConfigRef) { r.Path = "/web/other" },
		"version":    func(r *ContainerConfigRef) { r.Version = 3 },
		"env":        func(r *ContainerConfigRef) { r.Env = "OTHER" },
		"mount path": func(r *ContainerConfigRef) { r.Env, r.MountPath = "", "/etc/other" },
	} {
		changed := configRefsTestSpec("refs", nil)
		mutate(&changed.ConfigRefs[0])
		if digest(changed) == digest(one) {
			t.Fatalf("changing the reference's %s left the digest unchanged", name)
		}
	}

	// The resolved spec carries the value; the spec that was measured, with
	// its references, does not change when it is resolved.
	before := digest(one)
	resolved, err := ResolveContainerConfig(t.Context(), one)
	if err != nil {
		t.Fatal(err)
	}
	if digest(one) != before || len(one.ConfigRefs) != 2 || one.Env["DB_URL"] != "" {
		t.Fatal("resolving changed the measured spec")
	}
	if resolved.Env["DB_URL"] != "postgres://one" || resolved.ConfigRefs != nil || resolved.ConfigResolver != nil {
		t.Fatalf("resolved spec = env %v refs %v", resolved.Env, resolved.ConfigRefs)
	}
}

// The measured launch extends the register with the references, then
// resolves the values, then starts the container with them; a reference that
// does not resolve starts nothing.
func TestMeasuredLaunch_ResolvesAfterMeasure(t *testing.T) {
	zero := make([]byte, sha256.Size)
	runtimeFor := func(t *testing.T, spec *ContainerSpec) (*TPMAttestingRuntime, *recordingRuntime, *fakeHostTPM) {
		t.Helper()
		measurement, err := LaunchMeasurement(spec)
		if err != nil {
			t.Fatal(err)
		}
		tpm := newFakeHostTPM()
		rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{
			7:                             zero,
			uint32(MeasurementPCRDefault): expectedExtend(zero, measurement),
		})
		return rt, base, tpm
	}

	t.Run("Resolved", func(t *testing.T) {
		resolver := &staticConfigResolver{
			env:    map[string]string{"DB_URL": "postgres://db"},
			mounts: []ContainerMount{{Source: "/var/lib/conf/web", Target: "/etc/web", ReadOnly: true, Type: MountTypeBind}},
		}
		spec := configRefsTestSpec("resolve", resolver)
		measured, err := ContainerConfigDigest(spec)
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
		resolvedDigest, err := ContainerConfigDigest(run)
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
		if _, err := rt.Run(t.Context(), spec); !errors.Is(err, ErrConfigUnresolved) {
			t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
		}
		if n := base.launchCount(); n != 0 {
			t.Fatalf("base runtime launched %d containers", n)
		}
	})

	t.Run("NoResolverMeasuresNothing", func(t *testing.T) {
		spec := configRefsTestSpec("no-resolver", nil)
		rt, base, tpm := runtimeFor(t, spec)
		if _, err := rt.Run(t.Context(), spec); !errors.Is(err, ErrConfigUnresolved) {
			t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
		}
		if tpm.extendCalls != 0 || base.launchCount() != 0 {
			t.Fatalf("extends = %d, runs = %d; want none", tpm.extendCalls, base.launchCount())
		}
	})
}

// A runtime that does not resolve references refuses a spec that carries
// them, so nothing starts without its values.
func TestContainerSpecValidate_RefusesUnresolvedConfigRefs(t *testing.T) {
	spec := configRefsTestSpec("plain", &staticConfigResolver{})
	if err := spec.Validate(); !errors.Is(err, ErrConfigUnresolved) {
		t.Fatalf("Validate = %v, want ErrConfigUnresolved", err)
	}
	for name, ref := range map[string]ContainerConfigRef{
		"unknown source": {Source: "configmap", Path: "/a", Env: "A"},
		"empty path":     {Source: ConfigSourceParameter, Env: "A"},
		"both targets":   {Source: ConfigSourceParameter, Path: "/a", Env: "A", MountPath: "/etc/a"},
		"no target":      {Source: ConfigSourceParameter, Path: "/a"},
		"bad env name":   {Source: ConfigSourceParameter, Path: "/a", Env: "A=B"},
	} {
		spec := configRefsTestSpec("bad", &staticConfigResolver{})
		spec.ConfigRefs = []ContainerConfigRef{ref}
		if err := spec.validateMeasured(); err == nil {
			t.Fatalf("%s: a bad reference was accepted", name)
		}
	}
	dup := configRefsTestSpec("dup", &staticConfigResolver{})
	dup.Env = map[string]string{"DB_URL": "literal"}
	if err := dup.validateMeasured(); err == nil {
		t.Fatal("a reference to a variable the spec already sets was accepted")
	}
}

// A reference is resolved only after its launch is measured: at a trust
// level that measures nothing, the attesting runtime refuses it and no value
// is read.
func TestMeasuredLaunch_RefusesRefsItDoesNotMeasure(t *testing.T) {
	for name, level := range map[string]TrustLevel{"Pinned": TrustLevelPinned, "Attested": TrustLevelAttested} {
		t.Run(name, func(t *testing.T) {
			resolver := &staticConfigResolver{
				env:    map[string]string{"DB_URL": "postgres://db"},
				mounts: []ContainerMount{configRefsTestMount()},
			}
			spec := configRefsTestSpec("unmeasured", resolver)
			spec.TrustLevel = level
			tpm := newFakeHostTPM()
			rt, base := newAttestingTestRuntime(t, tpm, map[uint32][]byte{7: make([]byte, sha256.Size)})
			if _, err := rt.Run(t.Context(), spec); !errors.Is(err, ErrConfigUnresolved) {
				t.Fatalf("Run = %v, want ErrConfigUnresolved", err)
			}
			if _, err := rt.RunInteractive(t.Context(), spec); !errors.Is(err, ErrConfigUnresolved) {
				t.Fatalf("RunInteractive = %v, want ErrConfigUnresolved", err)
			}
			if len(resolver.asked) != 0 || tpm.extendCalls != 0 || base.launchCount() != 0 {
				t.Fatalf("resolved %d extended %d started %d, want none", len(resolver.asked), tpm.extendCalls, base.launchCount())
			}
		})
	}
}

// A mount path that would add options to the --mount value, or cover
// another mount, is refused before the launch is measured.
func TestContainerSpec_RefusesUnsafeConfigMountPaths(t *testing.T) {
	for name, target := range map[string]string{
		"injected source": "/etc/web,source=/",
		"quote":           `/etc/"web"`,
		"line break":      "/etc/web\nsource=/",
		"relative":        "etc/web",
		"not clean":       "/etc/web/../shadow",
		"root":            "/",
		"already mounted": "/run/identity",
	} {
		spec := configRefsTestSpec("mount-path", &staticConfigResolver{})
		spec.Mounts = []ContainerMount{{Source: "/srv/identity", Target: "/run/identity", ReadOnly: true, Type: MountTypeBind}}
		if err := spec.validateMeasured(); err != nil {
			t.Fatalf("%s: the valid spec is refused: %v", name, err)
		}
		spec.ConfigRefs[1].MountPath = target
		var invalid *InputValidationError
		if err := spec.validateMeasured(); !errors.As(err, &invalid) || invalid.Field != "config_refs[1].mount_path" {
			t.Fatalf("%s: validateMeasured = %v, want config_refs[1].mount_path refused", name, err)
		}
	}
	twice := configRefsTestSpec("twice", &staticConfigResolver{})
	twice.ConfigRefs = append(twice.ConfigRefs, twice.ConfigRefs[1])
	if err := twice.validateMeasured(); err == nil {
		t.Fatal("two references at one mount path were accepted")
	}
}

// A typed mount whose path would add options to its --mount value is
// refused.
func TestContainerMountValidate_RefusesMountSpecOptions(t *testing.T) {
	for name, m := range map[string]ContainerMount{
		"target":       {Source: "/srv/conf", Target: "/etc/web,source=/", Type: MountTypeBind},
		"source":       {Source: "/srv/conf,source=/", Target: "/etc/web", Type: MountTypeBind},
		"volume":       {Source: "conf", Target: "/etc/web,volume-driver=local", Type: MountTypeVolume},
		"tmpfs target": {Target: "/scratch,tmpfs-mode=1777", Type: MountTypeTmpfs},
	} {
		if err := m.Validate(); err == nil {
			t.Fatalf("%s: %q was accepted", name, m.MountSpec())
		}
	}
}

// The resolver delivers one read-only bind mount for each volume reference
// and nothing else.
func TestResolveContainerConfig_ChecksDeliveredMounts(t *testing.T) {
	good := configRefsTestMount()
	writable, volume, other := good, good, good
	writable.ReadOnly = false
	volume.Type = MountTypeVolume
	other.Target = "/etc/other"
	for name, tc := range map[string]struct {
		mounts     []ContainerMount
		unresolved bool
	}{
		"none delivered":  {nil, true},
		"writable":        {[]ContainerMount{writable}, false},
		"not a bind":      {[]ContainerMount{volume}, false},
		"not referenced":  {[]ContainerMount{good, other}, false},
		"delivered twice": {[]ContainerMount{good, good}, false},
	} {
		spec := configRefsTestSpec("mounts", &staticConfigResolver{env: map[string]string{"DB_URL": "x"}, mounts: tc.mounts})
		out, err := ResolveContainerConfig(t.Context(), spec)
		if err == nil || out != nil {
			t.Fatalf("%s: resolved to %+v, want it refused", name, out)
		}
		if tc.unresolved && !errors.Is(err, ErrConfigUnresolved) {
			t.Fatalf("%s: %v, want ErrConfigUnresolved", name, err)
		}
	}
}

// A launch with references is attested from the same spec, with or without
// its resolver: the evidence carries the digest of the references.
func TestAttest_LaunchWithConfigRefs(t *testing.T) {
	resolver := &staticConfigResolver{
		env:    map[string]string{"DB_URL": "postgres://db"},
		mounts: []ContainerMount{configRefsTestMount()},
	}
	spec := configRefsTestSpec("attest", resolver)
	want, err := ContainerConfigDigest(spec)
	if err != nil {
		t.Fatal(err)
	}
	measurement, err := LaunchMeasurement(spec)
	if err != nil {
		t.Fatal(err)
	}
	zero := make([]byte, sha256.Size)
	rt, _ := newAttestingTestRuntime(t, newFakeHostTPM(), map[uint32][]byte{
		7:                             zero,
		uint32(MeasurementPCRDefault): expectedExtend(zero, measurement),
	})
	id, err := rt.Run(t.Context(), spec)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for name, r := range map[string]ConfigResolver{"with its resolver": resolver, "without a resolver": nil} {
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

// A runtime that wraps a measuring one resolves references; one that wraps
// a plain runtime does not.
func TestResolvesConfig_FollowsWrappers(t *testing.T) {
	measuring, plain := newAttestingTestRuntime(t, newFakeHostTPM(), nil)
	for name, tc := range map[string]struct {
		rt   ContainerRuntime
		want bool
	}{
		"measuring":         {measuring, true},
		"wrapped measuring": {&VolumeRuntime{ContainerRuntime: measuring}, true},
		"plain":             {plain, false},
		"wrapped plain":     {&VolumeRuntime{ContainerRuntime: plain}, false},
	} {
		if got := ResolvesConfig(tc.rt); got != tc.want {
			t.Fatalf("%s: ResolvesConfig = %v, want %v", name, got, tc.want)
		}
	}
}

// statelessConfigResolver is a resolver whose zero value is ready to use.
type statelessConfigResolver struct{}

func (statelessConfigResolver) ResolveConfig(context.Context, []ContainerConfigRef) (*ResolvedConfig, error) {
	return &ResolvedConfig{Env: map[string]string{"DB_URL": "x"}, Mounts: []ContainerMount{configRefsTestMount()}}, nil
}

func TestResolveContainerConfig_ZeroValueResolver(t *testing.T) {
	if _, err := ResolveContainerConfig(t.Context(), configRefsTestSpec("stateless", statelessConfigResolver{})); err != nil {
		t.Fatalf("a stateless resolver was refused: %v", err)
	}
	for name, r := range map[string]ConfigResolver{"nil": nil, "typed nil": (*staticConfigResolver)(nil)} {
		if _, err := ResolveContainerConfig(t.Context(), configRefsTestSpec("none", r)); !errors.Is(err, ErrConfigUnresolved) {
			t.Fatalf("%s: %v, want ErrConfigUnresolved", name, err)
		}
	}
}
