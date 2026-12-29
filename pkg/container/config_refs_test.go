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

package container

import (
	"context"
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
		if err := spec.ValidateMeasured(); err == nil {
			t.Fatalf("%s: a bad reference was accepted", name)
		}
	}
	dup := configRefsTestSpec("dup", &staticConfigResolver{})
	dup.Env = map[string]string{"DB_URL": "literal"}
	if err := dup.ValidateMeasured(); err == nil {
		t.Fatal("a reference to a variable the spec already sets was accepted")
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
		if err := spec.ValidateMeasured(); err != nil {
			t.Fatalf("%s: the valid spec is refused: %v", name, err)
		}
		spec.ConfigRefs[1].MountPath = target
		var invalid *InputValidationError
		if err := spec.ValidateMeasured(); !errors.As(err, &invalid) || invalid.Field != "config_refs[1].mount_path" {
			t.Fatalf("%s: validateMeasured = %v, want config_refs[1].mount_path refused", name, err)
		}
	}
	twice := configRefsTestSpec("twice", &staticConfigResolver{})
	twice.ConfigRefs = append(twice.ConfigRefs, twice.ConfigRefs[1])
	if err := twice.ValidateMeasured(); err == nil {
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
